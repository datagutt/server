package serve

import (
	"context"
	"testing"

	"tronbyt-server/internal/data"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func fixedTrigger(value string) *data.ScheduleTrigger {
	return &data.ScheduleTrigger{Kind: data.TriggerTime, Time: value}
}

func TestLegacyNightQuietHoursCarriesExtras(t *testing.T) {
	quiet, approximated := legacyNightQuietHours(legacyNightRow{
		NightModeEnabled: new(true),
		NightStart:       new("23:15"),
		NightEnd:         new("07:00"),
		NightBrightness:  new(10),
		NightModeMute:    new(true),
		NightModeVolume:  new(30),
		NightColorFilter: new("dimmed"),
	})
	assert.False(t, approximated)
	require.Len(t, quiet.Windows, 1)
	w := quiet.Windows[0]
	assert.True(t, w.Enabled)
	assert.Equal(t, [4]uint8{23, 15, 7, 0}, [4]uint8{w.StartHour, w.StartMin, w.EndHour, w.EndMin})
	assert.Equal(t, uint8(0x7F), w.Days)
	assert.Equal(t, data.QuietModeDim, w.Mode)
	assert.Equal(t, data.Brightness(10), w.Brightness)
	assert.True(t, w.Mute)
	assert.Equal(t, new(30), w.Volume)
	assert.Equal(t, new(data.ColorFilter("dimmed")), w.ColorFilter)
	assert.NoError(t, quiet.Validate())
}

func TestLegacyNightQuietHoursDefaultsAndApp(t *testing.T) {
	quiet, _ := legacyNightQuietHours(legacyNightRow{NightStart: new(""), NightModeApp: new("clock-1"), NightColorFilter: new("none")})
	require.Len(t, quiet.Windows, 1)
	w := quiet.Windows[0]
	assert.False(t, w.Enabled)
	assert.Equal(t, [4]uint8{22, 0, 6, 0}, [4]uint8{w.StartHour, w.StartMin, w.EndHour, w.EndMin})
	assert.Equal(t, data.QuietModeApp, w.Mode)
	assert.Equal(t, "clock-1", w.AppIname)
	assert.Nil(t, w.ColorFilter)
}

func TestLegacyNightQuietHoursWeekendEnd(t *testing.T) {
	// An overnight weekend end covers Friday and Saturday nights.
	quiet, _ := legacyNightQuietHours(legacyNightRow{
		NightModeEnabled: new(true), NightStart: new("22:00"), NightEnd: new("06:00"),
		NightSchedule: data.ModeSchedule{WeekendEnd: fixedTrigger("09:00")},
	})
	require.Len(t, quiet.Windows, 2)
	assert.Equal(t, uint8(0b0011111), quiet.Windows[0].Days, "Sunday to Thursday nights")
	assert.Equal(t, uint8(6), quiet.Windows[0].EndHour)
	assert.Equal(t, uint8(0b1100000), quiet.Windows[1].Days, "Friday and Saturday nights")
	assert.Equal(t, uint8(9), quiet.Windows[1].EndHour)

	// A daytime window ends later on Saturday and Sunday themselves.
	quiet, _ = legacyNightQuietHours(legacyNightRow{
		NightModeEnabled: new(true), NightStart: new("08:00"), NightEnd: new("16:00"),
		NightSchedule: data.ModeSchedule{WeekendEnd: fixedTrigger("18:00")},
	})
	require.Len(t, quiet.Windows, 2)
	assert.Equal(t, uint8(0b0111110), quiet.Windows[0].Days)
	assert.Equal(t, uint8(0b1000001), quiet.Windows[1].Days)
}

func TestLegacyNightQuietHoursSunFallsBack(t *testing.T) {
	quiet, approximated := legacyNightQuietHours(legacyNightRow{
		NightStart: new("21:30"), NightEnd: new("06:45"),
		NightSchedule: data.ModeSchedule{Start: &data.ScheduleTrigger{Kind: data.TriggerSunset}},
	})
	assert.True(t, approximated)
	require.Len(t, quiet.Windows, 1)
	assert.Equal(t, [4]uint8{21, 30, 6, 45}, [4]uint8{quiet.Windows[0].StartHour, quiet.Windows[0].StartMin, quiet.Windows[0].EndHour, quiet.Windows[0].EndMin})
}

func TestLegacyDimSchedule(t *testing.T) {
	sunrise := &data.ScheduleTrigger{Kind: data.TriggerSunrise}
	nightEnd := &data.ScheduleTrigger{Kind: legacyTriggerNightEnd}
	cases := []struct {
		name string
		row  legacyNightRow
		want data.ModeSchedule
	}{
		{"default night end stays the default", legacyNightRow{NightEnd: new("06:00")}, data.ModeSchedule{}},
		{"empty night end is 06:00", legacyNightRow{NightEnd: new("")}, data.ModeSchedule{}},
		{"later night end becomes explicit", legacyNightRow{NightEnd: new("07:30")}, data.ModeSchedule{End: fixedTrigger("07:30")}},
		{"explicit night_end", legacyNightRow{NightEnd: new("07:30"), DimSchedule: data.ModeSchedule{End: nightEnd}}, data.ModeSchedule{End: fixedTrigger("07:30")}},
		{"sun night end", legacyNightRow{NightSchedule: data.ModeSchedule{End: sunrise}}, data.ModeSchedule{End: sunrise}},
		{"night weekend end", legacyNightRow{NightEnd: new("06:00"), NightSchedule: data.ModeSchedule{WeekendEnd: fixedTrigger("09:00")}}, data.ModeSchedule{WeekendEnd: fixedTrigger("09:00")}},
		{"own end ignores night", legacyNightRow{NightEnd: new("07:30"), NightSchedule: data.ModeSchedule{WeekendEnd: fixedTrigger("09:00")}, DimSchedule: data.ModeSchedule{End: fixedTrigger("23:00")}}, data.ModeSchedule{End: fixedTrigger("23:00")}},
		{"weekend night_end", legacyNightRow{NightEnd: new("06:00"), DimSchedule: data.ModeSchedule{End: fixedTrigger("23:00"), WeekendEnd: nightEnd}}, data.ModeSchedule{End: fixedTrigger("23:00"), WeekendEnd: fixedTrigger("06:00")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := legacyDimSchedule(tc.row)
			assert.Equal(t, tc.want, got)
			assert.NoError(t, got.Validate())
		})
	}
}

func TestConvertLegacyNightMode(t *testing.T) {
	ctx := context.Background()
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&data.Device{}))
	// The columns of the last night mode model; night_schedule and the sound
	// columns are left out, as in databases from before they existed.
	for _, column := range []string{
		"night_mode_enabled numeric", "night_mode_app text", "night_start text", "night_end text",
		"night_brightness integer", "night_mode_override numeric", "night_mode_override_until datetime",
		"night_color_filter text",
	} {
		require.NoError(t, db.Exec("ALTER TABLE devices ADD COLUMN "+column).Error)
	}

	legacy := data.Device{ID: "legacy01", APIKey: "key-legacy", DimModeEnabled: true, DimTime: new("20:00")}
	fresh := data.Device{ID: "fresh001", APIKey: "key-fresh"}
	require.NoError(t, db.Create(&legacy).Error)
	require.NoError(t, db.Create(&fresh).Error)
	require.NoError(t, db.Exec(
		"UPDATE devices SET quiet_hours = NULL, night_mode_enabled = 1, night_mode_app = 'None', night_start = '23:00', "+
			"night_end = '07:00', night_brightness = 5, night_color_filter = 'moonlight' WHERE id = ?", legacy.ID).Error)

	convertLegacyNightMode(ctx, db)

	var got data.Device
	require.NoError(t, db.First(&got, "id = ?", legacy.ID).Error)
	require.Len(t, got.QuietHours.Windows, 1)
	w := got.QuietHours.Windows[0]
	assert.True(t, w.Enabled)
	assert.Equal(t, [4]uint8{23, 0, 7, 0}, [4]uint8{w.StartHour, w.StartMin, w.EndHour, w.EndMin})
	assert.Equal(t, data.Brightness(5), w.Brightness)
	assert.Equal(t, new(data.ColorFilter("moonlight")), w.ColorFilter)
	assert.Equal(t, data.ModeSchedule{End: fixedTrigger("07:00")}, got.DimSchedule)

	// A device created on the quiet hours model has NULL night columns.
	var gotFresh data.Device
	require.NoError(t, db.First(&gotFresh, "id = ?", fresh.ID).Error)
	assert.Empty(t, gotFresh.QuietHours.Windows)
	assert.Equal(t, data.ModeSchedule{}, gotFresh.DimSchedule)

	// A second start changes nothing, even after the quiet hours are emptied.
	require.NoError(t, db.Model(&data.Device{ID: legacy.ID}).Updates(map[string]any{
		"dim_schedule": data.ModeSchedule{End: fixedTrigger("23:00")},
		"quiet_hours":  data.QuietHoursConfig{},
	}).Error)
	convertLegacyNightMode(ctx, db)
	var again data.Device
	require.NoError(t, db.First(&again, "id = ?", legacy.ID).Error)
	assert.Equal(t, data.ModeSchedule{End: fixedTrigger("23:00")}, again.DimSchedule)
	assert.Empty(t, again.QuietHours.Windows)
}
