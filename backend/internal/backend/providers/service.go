package providers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
)

// Service errors separate the outcomes callers branch on from
// infrastructure failures, which always answer 503.
var (
	ErrForbidden = errors.New("provider action needs a session")
)

// ValidationError carries a Russian 422 detail.
type ValidationError struct{ Detail string }

// Error returns the detail message.
func (e *ValidationError) Error() string { return e.Detail }

// Limits of one label.
const labelMaxRunes = 120

// Service owns the provider connection and account rules between HTTP
// and the store.
type Service struct {
	store       Store
	vault       *vault.Vault
	prober      *Prober
	lastCheck   LastCheckStore
	http        *http.Client
	moexISSBase string
}

// NewService wires the service over its store, the secret vault, the
// live prober, and the Redis last-check store.
func NewService(store Store, v *vault.Vault, prober *Prober, lastCheck LastCheckStore) *Service {
	return &Service{
		store:       store,
		vault:       v,
		prober:      prober,
		lastCheck:   lastCheck,
		http:        &http.Client{Timeout: probeTimeout},
		moexISSBase: moexISSDefaultBase,
	}
}

// viewerOf projects the actor onto what it may see.
func viewerOf(actor auth.Actor) Viewer {
	return Viewer{UserID: actor.User.ID, IncludeService: isAdmin(actor)}
}

// isAdmin reports whether the session actor carries the admin role.
func isAdmin(actor auth.Actor) bool {
	return actor.User != nil && actor.User.Role == "admin"
}

// SettingsView is the JSON shape of GET /api/FetchProviderSettings.
type SettingsView struct {
	Providers   []SpecView       `json:"providers"`
	Connections []ConnectionView `json:"connections"`
}

// Settings answers the provider catalog with live counters and the
// connections the caller may see.
func (s *Service) Settings(ctx context.Context, actor auth.Actor) (SettingsView, error) {
	counts, err := s.store.InstrumentCounts(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	connections, err := s.store.ListConnections(ctx, viewerOf(actor))
	if err != nil {
		return SettingsView{}, err
	}
	secretRows, err := s.store.SecretStatesFor(ctx, connectionIDs(connections))
	if err != nil {
		return SettingsView{}, err
	}

	specViews := []SpecView{}
	for _, spec := range Specs() {
		view := SpecViewOf(spec)
		view.InstrumentsCount = counts[spec.Code]
		if lastCheck := s.lastCheckOf(ctx, spec.Code); lastCheck != nil {
			view.LastCheck = checkRecordViewOf(*lastCheck)
		}
		specViews = append(specViews, view)
	}
	connectionViews := []ConnectionView{}
	for _, c := range connections {
		c.Secrets = modelSecretStates(SpecByCodeOrEmpty(c.ProviderCode), secretRows[c.ID])
		connectionViews = append(connectionViews, ConnectionViewOf(c, SecretViewStatesOf(c)))
	}
	return SettingsView{Providers: specViews, Connections: connectionViews}, nil
}

// connectionIDs lists the ids of a connection slice.
func connectionIDs(connections []Connection) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(connections))
	for _, c := range connections {
		ids = append(ids, c.ID)
	}
	return ids
}

// lastCheckOf reads one provider's last check record, degrading to nil
// when Redis is down or the key is absent.
func (s *Service) lastCheckOf(ctx context.Context, code string) *CheckRecord {
	record, ok, err := s.lastCheck.Get(ctx, code)
	if err != nil {
		slog.Warn("providers: last_check unavailable", "provider", code, "error", err)
		return nil
	}
	if !ok {
		return nil
	}
	return &record
}

// SaveInput is the body of POST /api/SaveProviderConnection.
type SaveInput struct {
	ID        *uuid.UUID        `json:"id" presence:"optional"`
	Provider  string            `json:"provider"`
	Label     string            `json:"label"`
	IsService bool              `json:"is_service"`
	Settings  map[string]string `json:"settings"`
	Secrets   map[string]string `json:"secrets"`
}

// SaveConnection creates or updates one connection with the merge
// semantics of the API contract: an empty value clears the field, a
// missing key keeps the stored one, any other value stores it encrypted.
func (s *Service) SaveConnection(ctx context.Context, actor auth.Actor, in SaveInput) (Connection, error) {
	if actor.User == nil {
		return Connection{}, ErrForbidden
	}
	spec, ok := SpecByCode(in.Provider)
	if !ok {
		return Connection{}, &ValidationError{Detail: "Неизвестный провайдер: " + in.Provider}
	}
	label := strings.TrimSpace(in.Label)
	if label == "" || utf8.RuneCountInString(label) > labelMaxRunes {
		return Connection{}, &ValidationError{Detail: "Название подключения должно быть от 1 до 120 символов"}
	}
	if err := validateDictionaries(spec, in.Settings, in.Secrets); err != nil {
		return Connection{}, err
	}

	if in.ID == nil {
		return s.createConnection(ctx, actor, spec, label, in)
	}
	return s.updateConnection(ctx, actor, spec, label, in, *in.ID)
}

// createConnection inserts a new personal or platform connection.
func (s *Service) createConnection(ctx context.Context, actor auth.Actor, spec Spec, label string, in SaveInput) (Connection, error) {
	if in.IsService {
		if !isAdmin(actor) {
			return Connection{}, ErrForbidden
		}
		has, err := s.store.HasActiveServiceConnection(ctx, spec.Code)
		if err != nil {
			return Connection{}, err
		}
		if has {
			return Connection{}, ErrConflict
		}
	}
	settings := nonEmpty(in.Settings)
	if err := requireFields(spec, settings, keySet(nonEmpty(in.Secrets))); err != nil {
		return Connection{}, err
	}
	// The id exists before the row does: every secret's AAD binds to it.
	c := Connection{
		ID:           uuid.New(),
		ProviderCode: spec.Code,
		Label:        label,
		Settings:     settings,
		IsActive:     true,
	}
	if !in.IsService {
		userID := actor.User.ID
		c.UserID = &userID
		c.OwnerLogin = actor.User.Login
	}
	sealed := s.sealValues(c.ID, in.Secrets)
	created, err := s.store.InsertConnection(ctx, c, sealed)
	if err != nil {
		return Connection{}, err
	}
	return s.readForView(ctx, created.ID)
}

// updateConnection applies the merge rules to one stored connection.
func (s *Service) updateConnection(ctx context.Context, actor auth.Actor, spec Spec, label string, in SaveInput, id uuid.UUID) (Connection, error) {
	stored, sealed, err := s.store.GetConnection(ctx, id)
	if err != nil {
		return Connection{}, err
	}
	if !s.canEdit(actor, stored) {
		return Connection{}, ErrNotFound
	}
	if in.Provider != stored.ProviderCode || in.IsService != stored.IsService() {
		return Connection{}, &ValidationError{Detail: "Провайдер и тип подключения менять нельзя"}
	}

	settings := mergeSettings(stored.Settings, in.Settings)
	set, clear := s.mergeSecrets(id, sealed, in.Secrets)
	// Required fields gate creation and drafts only: edits follow the
	// merge rules unconditionally, so an empty string clears even a
	// required secret and the next probe reports it missing.

	stored.Label = label
	stored.Settings = settings
	updated, err := s.store.UpdateConnection(ctx, stored, set, clear)
	if err != nil {
		return Connection{}, err
	}
	return s.readForView(ctx, updated.ID)
}

// canEdit reports whether the actor may change the connection: the
// owner, or any admin for platform connections.
func (s *Service) canEdit(actor auth.Actor, c Connection) bool {
	if actor.User == nil {
		return false
	}
	if c.OwnedBy(actor.User.ID) {
		return true
	}
	return c.IsService() && isAdmin(actor)
}

// readForView reloads the connection with its secret rows for the view.
func (s *Service) readForView(ctx context.Context, id uuid.UUID) (Connection, error) {
	loaded, sealed, err := s.store.GetConnection(ctx, id)
	if err != nil {
		return Connection{}, err
	}
	loaded.Secrets = modelSecretStates(SpecByCodeOrEmpty(loaded.ProviderCode), sealed)
	return loaded, nil
}

// modelSecretStates projects the sealed rows onto the declared secret
// fields of the spec: every declared key appears, absent ones with
// has_value false.
func modelSecretStates(spec Spec, sealed []SealedSecret) []SecretState {
	stored := map[string]SealedSecret{}
	for _, secret := range sealed {
		stored[secret.FieldKey] = secret
	}
	states := []SecretState{}
	for _, key := range spec.SecretKeys() {
		state := SecretState{FieldKey: key}
		if secret, ok := stored[key]; ok {
			state.HasValue = true
			updatedAt := secret.UpdatedAt
			state.UpdatedAt = &updatedAt
		}
		states = append(states, state)
	}
	return states
}

// mergeSettings applies the incoming settings over the stored ones: an
// empty value clears the key, a missing key keeps the stored value.
func mergeSettings(stored map[string]string, incoming map[string]string) map[string]string {
	merged := map[string]string{}
	for key, value := range stored {
		merged[key] = value
	}
	for key, value := range incoming {
		if strings.TrimSpace(value) == "" {
			delete(merged, key)
			continue
		}
		merged[key] = value
	}
	return merged
}

// mergeSecrets computes the sealed rows to upsert and the field keys to
// clear from the incoming secret values.
func (s *Service) mergeSecrets(connectionID uuid.UUID, sealed []SealedSecret, incoming map[string]string) ([]SealedSecret, []string) {
	set := s.sealValues(connectionID, incoming)
	clear := []string{}
	for key, value := range incoming {
		if strings.TrimSpace(value) == "" {
			clear = append(clear, key)
		}
	}
	return set, clear
}

// sealValues seals every non-empty secret value; empty values are
// handled by the merge rules and never stored.
func (s *Service) sealValues(connectionID uuid.UUID, values map[string]string) []SealedSecret {
	now := time.Now()
	set := []SealedSecret{}
	for _, key := range sortedKeys(values) {
		value := values[key]
		if strings.TrimSpace(value) == "" {
			continue
		}
		nonce, ciphertext, keyVersion := s.vault.Seal(connectionID, key, value)
		set = append(set, SealedSecret{
			FieldKey:   key,
			KeyVersion: keyVersion,
			Nonce:      nonce,
			Ciphertext: ciphertext,
			UpdatedAt:  now,
		})
	}
	return set
}

// validateDictionaries checks the incoming settings and secrets against
// the declared fields: unknown keys are rejected, values must match the
// field kind, and select values must be one of the options.
func validateDictionaries(spec Spec, settings, secrets map[string]string) error {
	for key, value := range settings {
		field, ok := spec.FieldByKey(key)
		if !ok || field.Kind == KindSecret {
			return &ValidationError{Detail: "Неизвестная настройка: " + key}
		}
		if field.Kind == KindSelect && strings.TrimSpace(value) != "" && !optionAllowed(field, value) {
			return &ValidationError{Detail: "Недопустимое значение настройки " + key + ": " + value}
		}
	}
	for key := range secrets {
		field, ok := spec.FieldByKey(key)
		if !ok || field.Kind != KindSecret {
			return &ValidationError{Detail: "Неизвестный секрет: " + key}
		}
	}
	return nil
}

func optionAllowed(field Field, value string) bool {
	for _, option := range field.Options {
		if option.Value == value {
			return true
		}
	}
	return false
}

// requireFields checks that every required field is filled: settings
// carry values, secrets carry presence (their plaintext is not held in
// memory here).
func requireFields(spec Spec, settings map[string]string, secretKeys map[string]bool) error {
	for _, field := range spec.RequiredFields() {
		if field.Kind == KindSecret {
			if !secretKeys[field.Key] {
				return &ValidationError{Detail: "Не заполнено обязательное поле: " + field.LabelKey}
			}
			continue
		}
		if strings.TrimSpace(settings[field.Key]) == "" {
			return &ValidationError{Detail: "Не заполнено обязательное поле: " + field.LabelKey}
		}
	}
	return nil
}

// keySet lists the map keys as a set.
func keySet(values map[string]string) map[string]bool {
	set := make(map[string]bool, len(values))
	for key := range values {
		set[key] = true
	}
	return set
}

func nonEmpty(values map[string]string) map[string]string {
	result := map[string]string{}
	for key, value := range values {
		if strings.TrimSpace(value) != "" {
			result[key] = value
		}
	}
	return result
}

// Accounts lists the trading accounts the caller may see.
func (s *Service) Accounts(ctx context.Context, actor auth.Actor) ([]Account, error) {
	return s.store.ListAccounts(ctx, viewerOf(actor))
}

// PrimaryAccount picks the actor's primary active account: the first
// own active account by creation, else the first platform account for
// an admin.
func (s *Service) PrimaryAccount(ctx context.Context, actor auth.Actor) (Account, bool, error) {
	accounts, err := s.store.ListAccounts(ctx, viewerOf(actor))
	if err != nil {
		return Account{}, false, err
	}
	if actor.User == nil {
		return Account{}, false, nil
	}
	for _, account := range accounts {
		if account.IsActive && account.OwnerID != nil && *account.OwnerID == actor.User.ID {
			return account, true, nil
		}
	}
	if isAdmin(actor) {
		for _, account := range accounts {
			if account.IsActive && account.IsPlatform() {
				return account, true, nil
			}
		}
	}
	return Account{}, false, nil
}

// DeleteConnection removes a connection without bound accounts.
func (s *Service) DeleteConnection(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	stored, _, err := s.store.GetConnection(ctx, id)
	if err != nil {
		return err
	}
	if !s.canEdit(actor, stored) {
		return ErrNotFound
	}
	accounts, err := s.store.ConnectionAccountsCount(ctx, id)
	if err != nil {
		return err
	}
	if accounts > 0 {
		return ErrConflict
	}
	return s.store.DeleteConnection(ctx, id)
}

// TestInput is the body of POST /api/TestProviderConnection.
type TestInput struct {
	ID           *uuid.UUID        `json:"id" presence:"optional"`
	Provider     *string           `json:"provider" presence:"optional"`
	Settings     map[string]string `json:"settings" presence:"optional"`
	Secrets      map[string]string `json:"secrets" presence:"optional"`
	ProviderCode *string           `json:"provider_code" presence:"optional"`
}

// TestResult is the 200 body of POST /api/TestProviderConnection.
type TestResult struct {
	OK        bool
	LatencyMS int
	CheckedAt time.Time
	Summary   string
	Accounts  []DiscoveredAccount
}

// TestConnection probes exactly one target: a saved connection, a
// draft, or the quote source of a provider.
func (s *Service) TestConnection(ctx context.Context, actor auth.Actor, in TestInput) (TestResult, error) {
	targets := 0
	if in.ID != nil {
		targets++
	}
	if in.Provider != nil {
		targets++
	}
	if in.ProviderCode != nil {
		targets++
	}
	if targets == 0 {
		return TestResult{}, &ValidationError{Detail: "Не указана цель проверки"}
	}
	if targets > 1 {
		return TestResult{}, &ValidationError{Detail: "Указана не одна цель проверки"}
	}

	switch {
	case in.ID != nil:
		return s.testSaved(ctx, actor, *in.ID)
	case in.Provider != nil:
		return s.testDraft(ctx, *in.Provider, in.Settings, in.Secrets)
	default:
		return s.testQuoteSource(ctx, actor, *in.ProviderCode, in.Secrets)
	}
}

// testSaved probes a stored connection with its stored settings and
// decrypted secrets.
func (s *Service) testSaved(ctx context.Context, actor auth.Actor, id uuid.UUID) (TestResult, error) {
	stored, sealed, err := s.store.GetConnection(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	if !s.canEdit(actor, stored) {
		return TestResult{}, ErrNotFound
	}
	spec, ok := SpecByCode(stored.ProviderCode)
	if !ok {
		return TestResult{}, ErrNotFound
	}
	settings := map[string]string{}
	for key, value := range stored.Settings {
		settings[key] = value
	}
	secrets := map[string]string{}
	for _, secret := range sealed {
		plaintext, err := s.vault.Open(stored.ID, secret.FieldKey, secret.KeyVersion, secret.Nonce, secret.Ciphertext)
		if err != nil {
			return TestResult{}, err
		}
		secrets[secret.FieldKey] = plaintext
	}
	return s.runTrading(ctx, spec, settings, secrets)
}

// testDraft probes a draft connection without storing anything.
func (s *Service) testDraft(ctx context.Context, code string, settings, secrets map[string]string) (TestResult, error) {
	spec, ok := SpecByCode(code)
	if !ok {
		return TestResult{}, &ValidationError{Detail: "Неизвестный провайдер: " + code}
	}
	if err := validateDictionaries(spec, settings, secrets); err != nil {
		return TestResult{}, err
	}
	if err := requireFields(spec, nonEmpty(settings), keySet(nonEmpty(secrets))); err != nil {
		return TestResult{}, err
	}
	return s.runTrading(ctx, spec, settings, secrets)
}

// runTrading guards the capability and times the probe.
func (s *Service) runTrading(ctx context.Context, spec Spec, settings, secrets map[string]string) (TestResult, error) {
	if !spec.TradingAuth {
		return TestResult{}, &ValidationError{Detail: "Провайдер не поддерживает торговую авторизацию"}
	}
	start := time.Now()
	result, err := s.prober.Trading(ctx, spec, settings, secrets)
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		return TestResult{}, err
	}
	return TestResult{
		OK:        result.OK,
		LatencyMS: latency,
		CheckedAt: time.Now(),
		Summary:   result.Summary,
		Accounts:  result.Accounts,
	}, nil
}

// testQuoteSource probes the quote source of one provider as admin and
// records the result in Redis, success and failure alike.
func (s *Service) testQuoteSource(ctx context.Context, actor auth.Actor, code string, secrets map[string]string) (TestResult, error) {
	if !isAdmin(actor) {
		return TestResult{}, ErrForbidden
	}
	spec, ok := SpecByCode(code)
	if !ok {
		return TestResult{}, &ValidationError{Detail: "Неизвестный провайдер: " + code}
	}
	if err := validateDictionaries(spec, nil, secrets); err != nil {
		return TestResult{}, err
	}
	if !spec.QuoteLoad {
		return TestResult{}, &ValidationError{Detail: "Провайдер не поддерживает загрузку котировок"}
	}

	start := time.Now()
	result, err := s.prober.QuoteSource(ctx, code)
	latency := int(time.Since(start).Milliseconds())
	checked := time.Now()
	if err != nil {
		detail := err.Error()
		record := CheckRecord{CheckedAt: &checked, Error: &detail}
		if saveErr := s.lastCheck.Save(ctx, code, record); saveErr != nil {
			slog.Warn("providers: last_check save failed", "provider", code, "error", saveErr)
		}
		return TestResult{}, err
	}
	summary := result.Summary
	record := CheckRecord{CheckedAt: &checked, OK: true, LatencyMS: &latency, Summary: &summary}
	if err := s.lastCheck.Save(ctx, code, record); err != nil {
		slog.Warn("providers: last_check save failed", "provider", code, "error", err)
	}
	return TestResult{
		OK:        true,
		LatencyMS: latency,
		CheckedAt: checked,
		Summary:   summary,
		Accounts:  []DiscoveredAccount{},
	}, nil
}

// CreateAccountInput is the body of POST /api/CreateProviderAccount.
type CreateAccountInput struct {
	ConnectionID      uuid.UUID `json:"connection_id"`
	ExternalAccountID string    `json:"external_account_id"`
	Label             string    `json:"label"`
	Currency          string    `json:"currency"`
}

// CreateAccount binds one provider account to a connection, idempotent
// by (provider, external account id).
func (s *Service) CreateAccount(ctx context.Context, actor auth.Actor, in CreateAccountInput) (Account, error) {
	if actor.User == nil {
		return Account{}, ErrForbidden
	}
	external := strings.TrimSpace(in.ExternalAccountID)
	label := strings.TrimSpace(in.Label)
	currency := strings.TrimSpace(in.Currency)
	if external == "" {
		return Account{}, &ValidationError{Detail: "Не указан идентификатор счёта у провайдера"}
	}
	if label == "" || utf8.RuneCountInString(label) > labelMaxRunes {
		return Account{}, &ValidationError{Detail: "Название счёта должно быть от 1 до 120 символов"}
	}
	if currency == "" {
		return Account{}, &ValidationError{Detail: "Не указана валюта счёта"}
	}

	connection, _, err := s.store.GetConnection(ctx, in.ConnectionID)
	if err != nil {
		return Account{}, err
	}
	if !s.canEdit(actor, connection) {
		return Account{}, ErrConflict
	}

	existing, found, err := s.store.FindAccountByExternal(ctx, connection.ProviderCode, external)
	if err != nil {
		return Account{}, err
	}
	if found {
		// The unique pair already exists somewhere: return it when its
		// own connection is visible to the caller, conflict otherwise.
		existingConnection, _, err := s.store.GetConnection(ctx, existing.ConnectionID)
		if err != nil {
			return Account{}, err
		}
		if !s.canEdit(actor, existingConnection) {
			return Account{}, ErrConflict
		}
		return existing, nil
	}

	created, err := s.store.InsertAccount(ctx, Account{
		ConnectionID:      connection.ID,
		ProviderCode:      connection.ProviderCode,
		ExternalAccountID: external,
		Label:             label,
		Currency:          currency,
		IsActive:          true,
		RiskPct:           1.0,
	})
	if err != nil {
		return Account{}, err
	}
	created.OwnerLogin = connection.OwnerLogin
	return created, nil
}

// UpdateAccountInput carries the tri-state limit update: a nil raw
// field means the key was absent (leave the limit), an explicit null
// clears it, a number sets it. The handler fills the raw fields from
// the request's top-level keys.
type UpdateAccountInput struct {
	ID              uuid.UUID
	RiskPct         *json.RawMessage
	MaxDailyLossPct *json.RawMessage
	MaxPositions    *json.RawMessage
}

// UpdateAccount applies the tri-state risk-limit update.
func (s *Service) UpdateAccount(ctx context.Context, actor auth.Actor, in UpdateAccountInput) (Account, error) {
	account, err := s.ownedAccount(ctx, actor, in.ID)
	if err != nil {
		return Account{}, err
	}

	limits := LimitsUpdate{RiskPct: account.RiskPct, MaxDailyLossPct: account.MaxDailyLossPct, MaxPositions: account.MaxPositions}
	if in.RiskPct != nil {
		risk, err := decodeLimitNumber(*in.RiskPct)
		if err != nil {
			return Account{}, err
		}
		if rawIsNull(*in.RiskPct) {
			return Account{}, &ValidationError{Detail: "Долю риска нельзя сбросить"}
		}
		if risk <= 0 || risk > 100 {
			return Account{}, &ValidationError{Detail: "Доля риска должна быть в диапазоне (0, 100]"}
		}
		limits.RiskPct = risk
	}
	if in.MaxDailyLossPct != nil {
		if rawIsNull(*in.MaxDailyLossPct) {
			limits.MaxDailyLossPct = nil
		} else {
			loss, err := decodeLimitNumber(*in.MaxDailyLossPct)
			if err != nil {
				return Account{}, err
			}
			if loss <= 0 || loss > 100 {
				return Account{}, &ValidationError{Detail: "Дневной лимит потерь должен быть в диапазоне (0, 100]"}
			}
			limits.MaxDailyLossPct = &loss
		}
	}
	if in.MaxPositions != nil {
		if rawIsNull(*in.MaxPositions) {
			limits.MaxPositions = nil
		} else {
			positions, err := decodeLimitInt(*in.MaxPositions)
			if err != nil {
				return Account{}, err
			}
			if positions < 1 {
				return Account{}, &ValidationError{Detail: "Число позиций должно быть не меньше 1"}
			}
			limits.MaxPositions = &positions
		}
	}

	updated, err := s.store.UpdateAccountLimits(ctx, in.ID, limits)
	if err != nil {
		return Account{}, err
	}
	updated.OwnerLogin = account.OwnerLogin
	return updated, nil
}

// VisibleAccount loads the account when the caller may see it. The
// canEdit predicate doubles as the visibility matrix: own accounts for
// every session role, platform accounts for admins, and a foreign
// account stays indistinguishable from a missing one.
func (s *Service) VisibleAccount(ctx context.Context, actor auth.Actor, id uuid.UUID) (Account, error) {
	return s.ownedAccount(ctx, actor, id)
}

// ownedAccount loads the account when the caller may change it.
func (s *Service) ownedAccount(ctx context.Context, actor auth.Actor, id uuid.UUID) (Account, error) {
	if actor.User == nil {
		return Account{}, ErrForbidden
	}
	account, err := s.store.GetAccount(ctx, id)
	if err != nil {
		return Account{}, err
	}
	connection, _, err := s.store.GetConnection(ctx, account.ConnectionID)
	if err != nil {
		return Account{}, err
	}
	if !s.canEdit(actor, connection) {
		return Account{}, ErrNotFound
	}
	return account, nil
}

func rawIsNull(raw json.RawMessage) bool {
	return string(raw) == "null"
}

// decodeLimitNumber parses a JSON number limit value.
func decodeLimitNumber(raw json.RawMessage) (float64, error) {
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, &ValidationError{Detail: "Ожидается число"}
	}
	return value, nil
}

// decodeLimitInt parses a JSON integer limit value.
func decodeLimitInt(raw json.RawMessage) (int, error) {
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, &ValidationError{Detail: "Ожидается целое число"}
	}
	return value, nil
}

// DeleteAccount removes an account not referenced by execution settings.
func (s *Service) DeleteAccount(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	if _, err := s.ownedAccount(ctx, actor, id); err != nil {
		return err
	}
	guarded, err := s.store.AccountHasExecutionSettings(ctx, id)
	if err != nil {
		return err
	}
	if guarded {
		return ErrConflict
	}
	return s.store.DeleteAccount(ctx, id)
}

// sortedKeys lists the map keys in sorted order for stable sealing.
func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
