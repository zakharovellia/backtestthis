package scheduler

import (
	"encoding/json"
	"sort"
)

// ParamField declares one job parameter. Kind is one of int, string,
// bool, or string_array.
type ParamField struct {
	Key      string `json:"key"`
	Kind     string `json:"type"`
	Required bool   `json:"required"`
}

// JobType describes one registered job type: what it does, which parameters
// it accepts, and the limits every job of the type runs under.
type JobType struct {
	Code                 string
	Title                string
	Description          string
	ParamsSchema         []ParamField
	DefaultParams        json.RawMessage
	MinIntervalSeconds   int
	TimeoutSeconds       int
	MaxAttempts          int
	DefaultMisfirePolicy string
	ValidateParams       func(json.RawMessage) error

	// Maintenance marks a type executed by the maintenance container rather
	// than by any HTTP-side worker. The API still schedules it; only the
	// executor claims its runs.
	Maintenance bool
}

// jobTypes is the registry, sorted by code for stable listings.
var jobTypes = []JobType{
	{
		Code:                 QuoteFinam,
		Title:                "Загрузка котировок с Finam",
		Description:          "Догружает минутные и дневные котировки MOEX с Finam в пределах доступной глубины провайдера.",
		ParamsSchema:         QuoteParamsSchema(),
		DefaultParams:        defaultQuoteParams,
		MinIntervalSeconds:   QuoteMinIntervalSeconds,
		TimeoutSeconds:       QuoteTimeoutSeconds,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireRunOnce,
		ValidateParams:       validateQuoteParams,
		Maintenance:          true,
	},
	{
		Code:                 QuoteBybit,
		Title:                "Загрузка котировок с Bybit",
		Description:          "Догружает минутные и дневные котировки бессрочных контрактов Bybit до максимальной глубины биржи.",
		ParamsSchema:         QuoteParamsSchema(),
		DefaultParams:        defaultQuoteParams,
		MinIntervalSeconds:   QuoteMinIntervalSeconds,
		TimeoutSeconds:       QuoteTimeoutSeconds,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireRunOnce,
		ValidateParams:       validateQuoteParams,
		Maintenance:          true,
	},
	{
		Code:                 QuoteHyperliquid,
		Title:                "Загрузка котировок с Hyperliquid",
		Description:          "Догружает минутные и дневные котировки бессрочных контрактов Hyperliquid до максимальной глубины биржи.",
		ParamsSchema:         QuoteParamsSchema(),
		DefaultParams:        defaultQuoteParams,
		MinIntervalSeconds:   QuoteMinIntervalSeconds,
		TimeoutSeconds:       QuoteTimeoutSeconds,
		MaxAttempts:          3,
		DefaultMisfirePolicy: MisfireRunOnce,
		ValidateParams:       validateQuoteParams,
		Maintenance:          true,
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
