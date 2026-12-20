// Package finamcatalog holds the Finam listing rule shared by the backend
// instrument sync and the maintenance quote loader: which MICs the platform
// catalog maps and which asset types each keeps. The catalog keeps only two
// classes: stocks from the Moscow main market and futures from the Moscow
// derivatives market.
package finamcatalog

// Finam MICs the catalog accepts and the platform exchange they land on.
// Both MICs belong to MOEX; the asset type separates the two classes.
const (
	MICMoscow      = "MISX"
	MICDerivatives = "RTSX"
	ExchangeMOEX   = "MOEX"
)

// marketTypes is the accepted asset class per MIC. The asset types are the
// uppercase strings the Finam listing returns; an asset of any other class
// stays out of the catalog.
var marketTypes = map[string]map[string]bool{
	MICMoscow:      {"EQUITIES": true},
	MICDerivatives: {"FUTURES": true},
}

// Exchange maps a Finam MIC onto the platform exchange code. A MIC the
// catalog does not accept reports false.
func Exchange(mic string) (string, bool) {
	if _, ok := marketTypes[mic]; !ok {
		return "", false
	}
	return ExchangeMOEX, true
}

// Keep reports whether an asset belongs in the catalog and which platform
// exchange it lands on. A nil type, or a MIC and type pair that is not one
// of the kept classes, reports false.
func Keep(mic string, assetType *string) (string, bool) {
	if assetType == nil {
		return "", false
	}
	types, ok := marketTypes[mic]
	if !ok || !types[*assetType] {
		return "", false
	}
	return ExchangeMOEX, true
}
