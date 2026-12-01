package core

import (
	"fmt"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/tariff"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

// fogHistory returns n days of ratios and fog indices ending yesterday. Days with an index at or
// above fogLevel have the ratio fogRatio, all others normalRatio.
func fogHistory(n int, fogIndexes map[int]float64, fogRatio, normalRatio float64) (ratios, index map[string]float64) {
	ratios, index = map[string]float64{}, map[string]float64{}
	day := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	for i := range n {
		d := day.AddDate(0, 0, -i).Format(time.DateOnly)
		idx, fog := fogIndexes[i]
		if !fog {
			idx = float64(i%7) * 5 // 0..30, well below the floor
		}
		index[d] = idx
		ratios[d] = normalRatio
		if fog {
			ratios[d] = fogRatio
		}
	}
	return ratios, index
}

func TestLearnFogRegime(t *testing.T) {
	fog := map[int]float64{2: 85, 3: 90, 9: 88, 10: 95, 20: 80}

	t.Run("learns threshold and factor", func(t *testing.T) {
		ratios, index := fogHistory(40, fog, 0.8, 1.6)
		r := learnFogRegime(ratios, index, 1.6)
		assert.InDelta(t, 0.5, r.Factor, 1e-9)
		assert.InDelta(t, 80, r.Threshold, 1e-9) // lowest index separating the fog days
	})

	t.Run("no effect", func(t *testing.T) {
		ratios, index := fogHistory(40, fog, 1.6, 1.6)
		assert.Equal(t, noFog, learnFogRegime(ratios, index, 1.6))
	})

	t.Run("too few fog days", func(t *testing.T) {
		ratios, index := fogHistory(40, map[int]float64{2: 85, 3: 90}, 0.8, 1.6)
		assert.Equal(t, noFog, learnFogRegime(ratios, index, 1.6))
	})

	t.Run("below the floor", func(t *testing.T) {
		low := map[int]float64{2: 45, 3: 50, 9: 48, 10: 55, 20: 52}
		ratios, index := fogHistory(40, low, 0.8, 1.6)
		assert.Equal(t, noFog, learnFogRegime(ratios, index, 1.6))
	})

	t.Run("limits the factor", func(t *testing.T) {
		ratios, index := fogHistory(40, fog, 0.01, 1.6)
		assert.InDelta(t, fogMinFactor, learnFogRegime(ratios, index, 1.6).Factor, 1e-9)
	})

	t.Run("days without index do not count", func(t *testing.T) {
		ratios, index := fogHistory(40, fog, 0.8, 1.6)
		for d := range index {
			if d < "2026-11-20" {
				delete(index, d)
			}
		}
		assert.Equal(t, noFog, learnFogRegime(ratios, index, 1.6)) // 11 days with an index left, too few without fog
	})

	t.Run("invalid base", func(t *testing.T) {
		ratios, index := fogHistory(40, fog, 0.8, 1.6)
		assert.Equal(t, noFog, learnFogRegime(ratios, index, 0))
	})
}

func TestFogIndexByDay(t *testing.T) {
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, time.Local)
	hourly := func(from, to int, f func(h int) float64) (res api.Rates) {
		for h := from; h < to; h++ {
			start := day.Add(time.Duration(h) * time.Hour)
			res = append(res, api.Rate{Start: start, End: start.Add(time.Hour), Value: f(h)})
		}
		return res
	}

	t.Run("mean of the day window", func(t *testing.T) {
		// 9..15 o'clock: 10,20,...,70 -> mean 40, hours outside the window do not count
		rates := hourly(0, 24, func(h int) float64 {
			if h >= fogDayFrom && h < fogDayTo {
				return float64(h-fogDayFrom+1) * 10
			}
			return 1000
		})
		assert.Equal(t, map[string]float64{"2026-11-30": 40}, fogIndexByDay(rates))
	})

	t.Run("incomplete window", func(t *testing.T) {
		assert.Empty(t, fogIndexByDay(hourly(12, 24, func(int) float64 { return 90 })))
	})

	t.Run("quarter hour slots", func(t *testing.T) {
		var rates api.Rates
		for i := range (fogDayTo - fogDayFrom) * 4 {
			start := day.Add(fogDayFrom * time.Hour).Add(time.Duration(i) * 15 * time.Minute)
			rates = append(rates, api.Rate{Start: start, End: start.Add(15 * time.Minute), Value: 80})
		}
		assert.InDelta(t, 80, fogIndexByDay(rates)["2026-11-30"], 1e-9)
	})
}

func TestScaleAndPruneFunc(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rates := api.Rates{
		{Start: start, End: start.Add(time.Hour), Value: 100},
		{Start: start.AddDate(0, 0, 1), End: start.AddDate(0, 0, 1).Add(time.Hour), Value: 100},
		{Start: start.AddDate(0, 0, 2), End: start.AddDate(0, 0, 2).Add(time.Hour), Value: 100},
	}

	second := rates[1].Start
	res := scaleAndPruneFunc(rates, func(r api.Rate) float64 {
		if r.Start.Equal(second) {
			return 0.5
		}
		return 2
	}, 2)

	assert.Equal(t, []float32{200, 50}, res, fmt.Sprint("pruned to maxLen"))
	assert.Equal(t, []float32{300}, scaleAndPrune(rates, 3, 1))
}

func TestSolarSlotScale(t *testing.T) {
	ctrl := gomock.NewController(t)

	// day 1 is a fog day (index 90 between 9 and 16 o'clock), day 2 is clear (index 10)
	day1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	day2 := day1.AddDate(0, 0, 1)

	var fogRates api.Rates
	for _, d := range []struct {
		day   time.Time
		index float64
	}{{day1, 90}, {day2, 10}} {
		for i := range 24 * 4 {
			start := d.day.Add(time.Duration(i) * tariff.SlotDuration)
			fogRates = append(fogRates, api.Rate{Start: start, End: start.Add(tariff.SlotDuration), Value: d.index})
		}
	}

	fog := api.NewMockTariff(ctrl)
	fog.EXPECT().Rates().Return(fogRates, nil).AnyTimes()

	slot := func(day time.Time) api.Rate {
		return api.Rate{Start: day.Add(12 * time.Hour), End: day.Add(12*time.Hour + tariff.SlotDuration)}
	}

	site := func(adjusted bool, regime fogRegime, fogTariff api.Tariff) *Site {
		return &Site{
			log:              util.NewLogger("foo"),
			solarAdjusted:    adjusted,
			tariffs:          &tariff.Tariffs{Fog: fogTariff},
			solarScaleCached: func() (float64, error) { return 2, nil },
			fogRegimeCached:  func() (fogRegime, error) { return regime, nil },
		}
	}

	learned := fogRegime{Threshold: 80, Factor: 0.5}

	t.Run("fog day is reduced", func(t *testing.T) {
		scale := site(true, learned, fog).solarSlotScale()
		assert.InDelta(t, 1, scale(slot(day1)), 1e-9)
		assert.InDelta(t, 2, scale(slot(day2)), 1e-9)
		assert.InDelta(t, 2, scale(slot(day2.AddDate(0, 0, 5))), 1e-9) // no index for that day
	})

	t.Run("adjustment disabled", func(t *testing.T) {
		scale := site(false, learned, fog).solarSlotScale()
		assert.InDelta(t, 1, scale(slot(day1)), 1e-9)
		assert.InDelta(t, 1, scale(slot(day2)), 1e-9)
	})

	t.Run("no regime learned", func(t *testing.T) {
		scale := site(true, noFog, fog).solarSlotScale()
		assert.InDelta(t, 2, scale(slot(day1)), 1e-9)
	})

	t.Run("snow takes precedence", func(t *testing.T) {
		snowRates := func(loss float64) api.Rates {
			return api.Rates{{Start: day1, End: day1.AddDate(0, 0, 1), Value: loss}}
		}

		for _, tc := range []struct {
			loss float64
			want float64
		}{
			{0, 1},    // no snow loss, the fog factor applies
			{0.05, 1}, // below the threshold
			{0.1, 2},  // snow loss from the threshold: the fog factor is skipped
			{0.7, 2},
		} {
			snow := api.NewMockTariff(ctrl)
			snow.EXPECT().Rates().Return(snowRates(tc.loss), nil).AnyTimes()

			s := site(true, learned, fog)
			s.tariffs.Snow = snow

			assert.InDelta(t, tc.want, s.solarSlotScale()(slot(day1)), 1e-9, "snow loss %.2f", tc.loss)
		}
	})

	t.Run("no fog tariff", func(t *testing.T) {
		scale := site(true, learned, nil).solarSlotScale()
		assert.InDelta(t, 2, scale(slot(day1)), 1e-9)
	})
}
