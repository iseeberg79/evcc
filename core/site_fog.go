package core

import (
	"math"
	"slices"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/tariff"
	"github.com/jinzhu/now"
)

const (
	fogIndexFloor    = 60.0 // fog index below which a day is never considered a fog day
	fogMinDays       = 3    // fog days required to learn a factor
	fogMaxShare      = 0.35 // maximum share of the history that may be fog days
	fogMinNormalDays = 10   // days without fog required to compare against
	fogMinFactor     = 0.2  // lower bound of the factor
	fogSnowLoss      = 0.1  // snow loss from which the snow tariff takes precedence over the fog factor
	fogDayFrom       = 9    // local hour the day index starts
	fogDayTo         = 16   // local hour the day index ends (exclusive)
)

// fogRegime is the learned correction of the solar scale on fog days
type fogRegime struct {
	Threshold float64 // fog index from which a day is a fog day
	Factor    float64 // solar scale of a fog day relative to the normal scale
}

// noFog is the regime that changes nothing
var noFog = fogRegime{Factor: 1}

// fogIndexByDay returns the mean fog index between fogDayFrom and fogDayTo per local day.
// Days without full coverage of that window are left out.
func fogIndexByDay(rates api.Rates) map[string]float64 {
	type acc struct {
		sum float64
		dur time.Duration
	}

	days := make(map[string]acc)
	for _, r := range rates {
		if h := r.Start.Local().Hour(); h < fogDayFrom || h >= fogDayTo {
			continue
		}
		d := r.End.Sub(r.Start)
		a := days[r.Start.Local().Format(time.DateOnly)]
		a.sum += r.Value * d.Hours()
		a.dur += d
		days[r.Start.Local().Format(time.DateOnly)] = a
	}

	res := make(map[string]float64, len(days))
	for day, a := range days {
		if a.dur >= (fogDayTo-fogDayFrom)*time.Hour {
			res[day] = a.sum / a.dur.Hours()
		}
	}

	return res
}

// learnFogRegime derives the fog regime from the daily produced/forecasted ratios: the fog
// index threshold that best separates low from normal ratios, and the factor by which the
// median ratio of the days above it is lower. No regime is learned without a clear difference.
func learnFogRegime(ratios, index map[string]float64, base float64) fogRegime {
	if base <= 0 {
		return noFog
	}

	type day struct{ index, z float64 }
	var days []day
	for d, r := range ratios {
		if idx, ok := index[d]; ok {
			days = append(days, day{idx, r / base})
		}
	}

	candidates := make([]float64, 0, len(days))
	for _, d := range days {
		if c := math.Round(d.index); c >= fogIndexFloor {
			candidates = append(candidates, c)
		}
	}
	slices.Sort(candidates)
	candidates = slices.Compact(candidates)

	var (
		best    = noFog
		bestGap float64
	)

	for _, c := range candidates {
		var fog, normal []float64
		for _, d := range days {
			if d.index >= c {
				fog = append(fog, d.z)
			} else {
				normal = append(normal, d.z)
			}
		}

		if len(fog) < fogMinDays || float64(len(fog)) > fogMaxShare*float64(len(days)) || len(normal) < fogMinNormalDays {
			continue
		}

		fogMedian, _ := percentileOf(fog, 0.5, 1)
		normalMedian, _ := percentileOf(normal, 0.5, 1)

		if gap := normalMedian - fogMedian; gap > bestGap {
			bestGap = gap
			best = fogRegime{Threshold: c, Factor: min(max(fogMedian/normalMedian, fogMinFactor), 1)}
		}
	}

	return best
}

// fogRegime returns the learned fog regime, noFog without a fog tariff or a clear effect
func (site *Site) fogRegime() fogRegime {
	if site.GetTariff(api.TariffUsageFog) == nil {
		return noFog
	}

	regime, err := site.fogRegimeCached()
	if err != nil {
		return noFog
	}

	return regime
}

// queryFogRegime does the actual metrics query for fogRegime, given the current beginning-of-day boundary
func (site *Site) queryFogRegime(bod time.Time) (fogRegime, error) {
	index := fogIndexByDay(tariff.Rates(site.GetTariff(api.TariffUsageFog)))
	if len(index) == 0 {
		return noFog, nil
	}

	ratios, err := solarDailyRatios(bod, tariff.FogHistoryDays)
	if err != nil {
		return noFog, err
	}

	// the normal scale is the one of the solar forecast adjustment
	base := site.solarScale()

	regime := learnFogRegime(ratios, index, base)
	if regime.Factor < 1 {
		site.log.DEBUG.Printf("solar fog regime: index >= %.0f, scale x%.2f", regime.Threshold, regime.Factor)
	}

	return regime, nil
}

// solarSlotScale returns the solar forecast scale per slot: the adjusted solar scale,
// reduced on days the fog tariff forecasts as fog days.
func (site *Site) solarSlotScale() func(api.Rate) float64 {
	scale := site.effectiveSolarScale()
	constant := func(api.Rate) float64 { return scale }

	if !site.GetSolarAdjusted() {
		return constant
	}

	regime := site.fogRegime()
	if regime.Factor >= 1 {
		return constant
	}

	index := fogIndexByDay(tariff.Rates(site.GetTariff(api.TariffUsageFog)))
	snow := tariff.Rates(site.GetTariff(api.TariffUsageSnow))

	return func(r api.Rate) float64 {
		if snowLossAt(snow, r.Start) >= fogSnowLoss {
			return scale
		}
		if idx, ok := index[r.Start.Local().Format(time.DateOnly)]; ok && idx >= regime.Threshold {
			return scale * regime.Factor
		}
		return scale
	}
}

// logFogShadow logs the solar forecast of the current day once per local day, so the fog
// regime can be judged against the produced yield without the forecast history.
// solar holds the energy per slot in Wh, scale the scale applied per slot.
func (site *Site) logFogShadow(solar api.Rates, scale func(api.Rate) float64) {
	if site.GetTariff(api.TariffUsageFog) == nil || len(solar) == 0 {
		return
	}

	from := solar[0].Start.Local()
	day := from.Format(time.DateOnly)
	if day == site.fogShadowDay {
		return
	}
	site.fogShadowDay = day

	eod := now.With(from).EndOfDay()
	var raw, applied float64
	for _, r := range solar {
		if r.Start.After(eod) {
			break
		}
		raw += r.Value
		applied += r.Value * scale(r)
	}

	index := math.NaN()
	if v, ok := fogIndexByDay(tariff.Rates(site.GetTariff(api.TariffUsageFog)))[day]; ok {
		index = v
	}

	regime := site.fogRegime()
	site.log.INFO.Printf("solar fog shadow %s from %s: index %.0f, regime >= %.0f x%.2f, forecast %.2f kWh, scaled %.2f kWh, applied %.2f kWh",
		day, from.Format("15:04"), index, regime.Threshold, regime.Factor, raw/1e3, raw*site.effectiveSolarScale()/1e3, applied/1e3)
}
