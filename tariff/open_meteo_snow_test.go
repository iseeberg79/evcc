package tariff

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util/jq"
	"github.com/evcc-io/evcc/util/templates"
	"github.com/itchyny/gojq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

// reference data generated with pvlib.snow.coverage_nrel and dc_loss_nrel
type snowReference struct {
	Name     string
	Tilt     int
	Strings  int
	Hourly   json.RawMessage
	Expected []float64
}

func TestOpenMeteoSnow(t *testing.T) {
	data, err := os.ReadFile("testdata/open-meteo-snow.json")
	require.NoError(t, err)

	var refs []snowReference
	require.NoError(t, json.Unmarshal(data, &refs))

	tmpl, err := templates.ByName(templates.Tariff, "open-meteo-snow")
	require.NoError(t, err)

	for _, ref := range refs {
		t.Run(ref.Name, func(t *testing.T) {
			b, _, err := tmpl.RenderResult(templates.Tariff, templates.RenderModeInstance, map[string]any{
				"lat": 50.0, "lon": 10.0, "az": 0, "dec": ref.Tilt, "strings": ref.Strings,
			})
			require.NoError(t, err)

			var cfg struct {
				Forecast struct{ Jq string }
			}
			require.NoError(t, yaml.Unmarshal(b, &cfg))

			query, err := gojq.Parse(cfg.Forecast.Jq)
			require.NoError(t, err)

			input, err := json.Marshal(map[string]json.RawMessage{"hourly": ref.Hourly})
			require.NoError(t, err)

			res, err := jq.Query(query, input)
			require.NoError(t, err)

			var rates api.Rates
			require.NoError(t, json.Unmarshal([]byte(res.(string)), &rates))
			require.Len(t, rates, len(ref.Expected))

			for i, r := range rates {
				assert.InDelta(t, ref.Expected[i], r.Value, 1e-9, "slot %d", i)
			}
			assert.Equal(t, rates[0].Start.Add(3600e9), rates[0].End)
		})
	}
}
