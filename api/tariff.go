package api

//go:generate go tool enumer -type TariffType -trimprefix TariffType -transform=lower -text
//go:generate go tool enumer -type TariffUsage -trimprefix TariffUsage -transform=lower

type TariffType int

const (
	_ TariffType = iota
	TariffTypePriceStatic
	TariffTypePriceDynamic
	TariffTypePriceForecast
	TariffTypeCo2
	TariffTypeSolar
	TariffTypeTemperature // outdoor temperature forecast in °C
	TariffTypeSnow        // fraction of pv yield lost to snow cover, 0..1
	TariffTypeFog         // fog index of the day, 0..100
)

type TariffUsage int

const (
	_ TariffUsage = iota
	TariffUsageCo2
	TariffUsageFeedIn
	TariffUsageGrid
	TariffUsagePlanner
	TariffUsageSolar
	TariffUsageTemperature // outdoor temperature forecast
	TariffUsageSnow        // pv yield loss from snow cover
	TariffUsageFog         // fog index for the solar forecast scale
)
