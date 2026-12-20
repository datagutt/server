package server

import (
	"testing"
	"time"

	"tronbyt-server/internal/data"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetEffectiveFilters_ModeFiltersOverrideApp(t *testing.T) {
	s := newTestServer(t)
	require.NotNil(t, s)
	warm := data.ColorFilterWarm
	dimmed := data.ColorFilterDimmed
	redshift := data.ColorFilterRedshift
	dimActive := true
	dimUntil := time.Now().Add(time.Hour)

	tests := []struct {
		name     string
		device   data.Device
		app      *data.App
		expected []string
	}{
		{
			name: "dim mode filter overrides app filter",
			device: data.Device{
				DimModeEnabled:       true,
				DimTime:              new("22:00"),
				DimColorFilter:       &dimmed,
				DimModeOverride:      &dimActive,
				DimModeOverrideUntil: &dimUntil,
			},
			app: &data.App{
				ColorFilter: &warm,
			},
			expected: []string{"dimmed"},
		},
		{
			name: "quiet window filter overrides app filter",
			device: data.Device{
				QuietHours: quietHoursWithFilter(&redshift),
			},
			app: &data.App{
				ColorFilter: &warm,
			},
			expected: []string{"redshift"},
		},
		{
			name: "quiet window filter takes precedence over dim mode filter",
			device: data.Device{
				QuietHours:     quietHoursWithFilter(&redshift),
				DimModeEnabled: true,
				DimTime:        new("00:00"),
				DimColorFilter: &dimmed,
			},
			app: &data.App{
				ColorFilter: &warm,
			},
			expected: []string{"redshift"},
		},
		{
			name: "app filter used when mode filter not configured",
			device: data.Device{
				DimModeEnabled: true,
				DimTime:        new("00:00"),
			},
			app: &data.App{
				ColorFilter: &warm,
			},
			expected: []string{"warm"},
		},
		{
			name: "mode filter none falls through to app filter",
			device: data.Device{
				DimModeEnabled:       true,
				DimTime:              new("22:00"),
				DimColorFilter:       new(data.ColorFilterNone),
				DimModeOverride:      &dimActive,
				DimModeOverrideUntil: &dimUntil,
			},
			app: &data.App{
				ColorFilter: &warm,
			},
			expected: []string{"warm"},
		},
		{
			name: "app inherit uses device filter outside mode",
			device: data.Device{
				ColorFilter: &redshift,
			},
			app: &data.App{
				ColorFilter: new(data.ColorFilterInherit),
			},
			expected: []string{"redshift"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filters := s.getEffectiveFilters(&tt.device, tt.app)
			assert.Equal(t, tt.expected, filters)
		})
	}
}

func TestGetEffectiveFilters_ModeOverride(t *testing.T) {
	s := newTestServer(t)
	require.NotNil(t, s)
	warm := data.ColorFilterWarm
	dimmed := data.ColorFilterDimmed

	// An override of false suppresses the window, and its filter with it.
	inactive := false
	until := time.Now().Add(time.Hour)
	device := data.Device{
		QuietHours:         quietHoursWithFilter(&dimmed),
		QuietOverride:      &inactive,
		QuietOverrideUntil: &until,
	}
	app := &data.App{ColorFilter: &warm}

	filters := s.getEffectiveFilters(&device, app)
	assert.Equal(t, []string{"warm"}, filters)
}

func quietHoursWithFilter(filter *data.ColorFilter) data.QuietHoursConfig {
	w := activeQuietWindow(data.QuietModeDim)
	w.Brightness = 20
	w.ColorFilter = filter
	return data.QuietHoursConfig{Windows: []data.QuietWindow{w}}
}
