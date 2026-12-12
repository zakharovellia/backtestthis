package scheduler

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
)

// JobType describes one registered job type: what it does, which parameters
// it accepts, and the limits every job of the type runs under.
type JobType struct {
	Code                 string
	Title                string
	Description          string
	ParamsSchema         string
	DefaultParams        json.RawMessage
	MinIntervalSeconds   int
	TimeoutSeconds       int
	MaxAttempts          int
	DefaultMisfirePolicy string
	ValidateParams       func(json.RawMessage) error

	systemSchedule ScheduleSpec
}

// ScheduleSpec pins the schedule of the system job seeded for a type.
type ScheduleSpec struct {
	Kind            string
	CronExpr        string
	Timezone        string
	IntervalSeconds int
}

// jobTypes is the registry, sorted by code for stable listings.
var jobTypes = []JobType{
	{
		Code:                 "quotes.freshness.crypto",
		Title:                "Свежесть котировок: крипто",
		Description:          "Проверяет свежесть минутных котировок криптобирж и планирует догрузку отставших символов.",
		ParamsSchema:         `{"type":"object","properties":{},"additionalProperties":false}`,
		DefaultParams:        json.RawMessage(`{}`),
		MinIntervalSeconds:   60,
		TimeoutSeconds:       300,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireSkip,
		ValidateParams:       validateEmptyParams,
		systemSchedule:       ScheduleSpec{Kind: KindInterval, IntervalSeconds: 300},
	},
	{
		Code:                 "quotes.freshness.moex",
		Title:                "Свежесть котировок: MOEX",
		Description:          "Проверяет свежесть минутных котировок MOEX и планирует догрузку отставших символов.",
		ParamsSchema:         `{"type":"object","properties":{},"additionalProperties":false}`,
		DefaultParams:        json.RawMessage(`{}`),
		MinIntervalSeconds:   60,
		TimeoutSeconds:       300,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireSkip,
		ValidateParams:       validateEmptyParams,
		systemSchedule:       ScheduleSpec{Kind: KindInterval, IntervalSeconds: 300},
	},
	{
		Code:                 "quotes.freshness.moex-night",
		Title:                "Свежесть котировок: MOEX (вечерняя сессия)",
		Description:          "Проверяет свежесть котировок вечерней сессии MOEX и планирует догрузку отставших символов.",
		ParamsSchema:         `{"type":"object","properties":{},"additionalProperties":false}`,
		DefaultParams:        json.RawMessage(`{}`),
		MinIntervalSeconds:   60,
		TimeoutSeconds:       300,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireSkip,
		ValidateParams:       validateEmptyParams,
		systemSchedule:       ScheduleSpec{Kind: KindInterval, IntervalSeconds: 300},
	},
	{
		Code:                 "quotes.backfill",
		Title:                "Догрузка истории котировок",
		Description:          "Догружает недостающую историю минутных котировок по расписанию.",
		ParamsSchema:         `{"type":"object","properties":{},"additionalProperties":false}`,
		DefaultParams:        json.RawMessage(`{}`),
		MinIntervalSeconds:   60,
		TimeoutSeconds:       3600,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireRunOnce,
		ValidateParams:       validateEmptyParams,
		systemSchedule:       ScheduleSpec{Kind: KindCron, CronExpr: "0 0 3 * * *", Timezone: "Europe/Moscow"},
	},
	{
		Code:                 "quotes.reconcile",
		Title:                "Сверка котировок",
		Description:          "Сверяет загруженные котировки с источниками и исправляет расхождения.",
		ParamsSchema:         `{"type":"object","properties":{},"additionalProperties":false}`,
		DefaultParams:        json.RawMessage(`{}`),
		MinIntervalSeconds:   60,
		TimeoutSeconds:       1800,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireRunOnce,
		ValidateParams:       validateEmptyParams,
		systemSchedule:       ScheduleSpec{Kind: KindCron, CronExpr: "0 30 3 * * *", Timezone: "Europe/Moscow"},
	},
}

var jobTypeIndex = func() map[string]JobType {
	index := make(map[string]JobType, len(jobTypes))
	for _, t := range jobTypes {
		index[t.Code] = t
	}
	return index
}()

// JobTypeByCode looks one registered type up by code.
func JobTypeByCode(code string) (JobType, bool) {
	t, ok := jobTypeIndex[code]
	return t, ok
}

// JobTypes returns every registered type sorted by code.
func JobTypes() []JobType {
	types := append([]JobType(nil), jobTypes...)
	sort.Slice(types, func(i, j int) bool { return types[i].Code < types[j].Code })
	return types
}

// decodeParams unmarshals raw params into a typed struct, rejecting fields
// the struct does not declare.
func decodeParams[T any](raw json.RawMessage) (T, error) {
	var params T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return params, err
	}
	return params, nil
}

// validateEmptyParams validates params for the types that take none: the
// value must be a JSON object, and the typed struct behind decodeParams
// rejects every field it does not declare.
func validateEmptyParams(raw json.RawMessage) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("params должен быть JSON-объектом")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return errors.New("params должен быть JSON-объектом")
	}
	if _, err := decodeParams[struct{}](raw); err != nil {
		return errors.New("тип задания не принимает параметров")
	}
	return nil
}
