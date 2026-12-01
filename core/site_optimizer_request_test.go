package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/stretchr/testify/assert"
)

func TestSnowLossAt(t *testing.T) {
	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	loss := api.Rates{
		{Start: start, End: start.Add(time.Hour), Value: 0.4},
		{Start: start.Add(time.Hour), End: start.Add(2 * time.Hour), Value: 1.5},
		{Start: start.Add(2 * time.Hour), End: start.Add(3 * time.Hour), Value: -0.2},
	}

	assert.Equal(t, 0.4, snowLossAt(loss, start))
	assert.Equal(t, 1.0, snowLossAt(loss, start.Add(time.Hour)))   // clamped
	assert.Equal(t, 0.0, snowLossAt(loss, start.Add(2*time.Hour))) // clamped
	assert.Equal(t, 0.0, snowLossAt(loss, start.Add(3*time.Hour))) // beyond the rates
	assert.Equal(t, 0.0, snowLossAt(nil, start))                   // no snow tariff
}

func TestApplySnowLoss(t *testing.T) {
	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	slot := func(i int, v float64) api.Rate {
		return api.Rate{Start: start.Add(time.Duration(i) * time.Hour), End: start.Add(time.Duration(i+1) * time.Hour), Value: v}
	}

	solar := api.Rates{slot(0, 100), slot(1, 100), slot(2, 100), slot(3, 100)}
	loss := api.Rates{slot(0, 1), slot(1, 0.25), slot(2, 2)}

	applySnowLoss(solar, loss)

	assert.Equal(t, []float64{0, 75, 0, 100}, []float64{solar[0].Value, solar[1].Value, solar[2].Value, solar[3].Value})
}
