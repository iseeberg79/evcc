package tariff

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util/jq"
	"github.com/evcc-io/evcc/util/templates"
	"github.com/itchyny/gojq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

func TestOpenMeteoFog(t *testing.T) {
	tmpl, err := templates.ByName(templates.Tariff, "open-meteo-fog")
	require.NoError(t, err)

	b, _, err := tmpl.RenderResult(templates.Tariff, templates.RenderModeInstance, map[string]any{"lat": 50.0, "lon": 10.0})
	require.NoError(t, err)

	var cfg struct {
		Forecast struct{ Jq string }
	}
	require.NoError(t, yaml.Unmarshal(b, &cfg))

	query, err := gojq.Parse(cfg.Forecast.Jq)
	require.NoError(t, err)

	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC).Unix()
	input := map[string]any{"hourly": map[string]any{
		"time":                               []int64{start, start + 3600, start + 7200, start + 10800, start + 14400},
		"cloud_cover_low_icon_seamless":      []any{100, 80, 0, nil, nil},
		"relative_humidity_2m_icon_seamless": []any{100, 50, 90, nil, nil},
		"cloud_cover_low_ecmwf_ifs025":       []any{50, nil, 100, 40, nil},
		"relative_humidity_2m_ecmwf_ifs025":  []any{100, nil, 100, 100, nil},
	}}

	data, err := json.Marshal(input)
	require.NoError(t, err)

	res, err := jq.Query(query, data)
	require.NoError(t, err)

	var rates api.Rates
	require.NoError(t, json.Unmarshal([]byte(res.(string)), &rates))

	// mean of both models, a model without data is skipped, an hour without data is dropped,
	// every hour is split into quarter hours so the history of the past days is kept
	require.Len(t, rates, 4*4)

	for hour, want := range []float64{
		75, // (100*100/100 + 50*100/100) / 2
		40, // icon only: 80*50/100
		50, // (0*90/100 + 100*100/100) / 2
		40, // ecmwf only: 40*100/100
	} {
		for q := range 4 {
			r := rates[hour*4+q]
			assert.InDelta(t, want, r.Value, 1e-9, "hour %d slot %d", hour, q)
			assert.Equal(t, time.Unix(start+int64(hour)*3600+int64(q)*900, 0).UTC(), r.Start.UTC())
			assert.Equal(t, SlotDuration, r.End.Sub(r.Start))
		}
	}
}
