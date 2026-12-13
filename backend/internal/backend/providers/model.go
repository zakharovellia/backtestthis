package providers

import (
	"time"

	"github.com/google/uuid"
)

// Connection is a row of backtestthis.provider_connections with its
// secret states filled for views. A nil UserID marks a platform
// (service) connection.
type Connection struct {
	ID           uuid.UUID
	ProviderCode string
	UserID       *uuid.UUID
	OwnerLogin   string
	Label        string
	Settings     map[string]string
	IsActive     bool
	Secrets      []SecretState
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// IsService reports whether the connection belongs to the platform.
func (c Connection) IsService() bool { return c.UserID == nil }

// OwnedBy reports whether the user id owns the connection.
func (c Connection) OwnedBy(userID uuid.UUID) bool {
	return c.UserID != nil && *c.UserID == userID
}

// SecretState is the non-secret view of one stored secret field.
type SecretState struct {
	FieldKey  string
	HasValue  bool
	UpdatedAt *time.Time
}

// Account is a row of backtestthis.provider_accounts.
type Account struct {
	ID                uuid.UUID
	ConnectionID      uuid.UUID
	ProviderCode      string
	ExternalAccountID string
	OwnerID           *uuid.UUID
	OwnerLogin        string
	Label             string
	Currency          string
	IsActive          bool
	RiskPct           float64
	MaxDailyLossPct   *float64
	MaxPositions      *int
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// IsPlatform reports whether the account rides a platform connection.
func (a Account) IsPlatform() bool { return a.OwnerID == nil }

// DiscoveredAccount is one trading account a probe found at the provider.
type DiscoveredAccount struct {
	ExternalAccountID string
	Label             string
	Currency          string
}

// CheckRecord is the JSON shape stored under provider:last_check:{code}.
type CheckRecord struct {
	OK        bool       `json:"ok"`
	LatencyMS *int       `json:"latency_ms"`
	CheckedAt *time.Time `json:"checked_at"`
	Summary   *string    `json:"summary"`
	Error     *string    `json:"error"`
}

// ProbeResult is the outcome of one live provider probe.
type ProbeResult struct {
	OK       bool
	Latency  time.Duration
	Summary  string
	Accounts []DiscoveredAccount
}

// SyncCounters are the totals SyncProviderInstruments reports.
type SyncCounters struct {
	Created     int `json:"created"`
	Updated     int `json:"updated"`
	Deactivated int `json:"deactivated"`
	Total       int `json:"total"`
}
