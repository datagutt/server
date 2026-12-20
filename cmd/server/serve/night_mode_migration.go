package serve

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"time"

	"tronbyt-server/internal/data"

	"gorm.io/gorm"
)

// legacyTriggerNightEnd is the dim schedule trigger that followed the night
// mode end before quiet hours replaced night mode.
const legacyTriggerNightEnd data.TriggerKind = "night_end"

// Night mode defaults for an empty start or end time.
const (
	legacyNightStart = "22:00"
	legacyNightEnd   = "06:00"
)

// legacyNightRow is a device's night mode settings as stored before quiet
// hours. Every column is nullable: rows created after the change have NULL in
// the orphaned columns, and older databases lack the newer ones.
type legacyNightRow struct {
	ID                     string
	NightModeEnabled       *bool
	NightModeApp           *string
	NightStart             *string
	NightEnd               *string
	NightBrightness        *int
	NightModeOverride      *bool
	NightModeOverrideUntil *time.Time
	NightColorFilter       *string
	NightModeMute          *bool
	NightModeVolume        *int
	NightSchedule          data.ModeSchedule
	DimSchedule            data.ModeSchedule
}

// convertLegacyNightMode performs a one-time, in-place migration of the old
// night mode columns into quiet hours. It runs after AutoMigrate.
//
// The old night_* columns are orphaned (AutoMigrate never drops columns), so
// this reads them via raw SQL, which is safe across SQLite/MySQL/Postgres. It
// only touches rows whose night_start was written by the old model and clears
// night_start in the same transaction, so a row is converted once even if its
// quiet hours are emptied later.
//
// Dim mode used to end with night mode by default, so the night end becomes
// the dim schedule's explicit end where dim mode relied on it.
func convertLegacyNightMode(ctx context.Context, db *gorm.DB) {
	migrator := db.Migrator()
	if !migrator.HasTable(&data.Device{}) || !migrator.HasColumn(&data.Device{}, "night_start") {
		return
	}
	column := func(name string) string {
		if migrator.HasColumn(&data.Device{}, name) {
			return name
		}
		return "NULL AS " + name
	}
	columns := []string{
		"id", "night_mode_enabled", "night_mode_app", "night_start", "night_end", "night_brightness",
		column("night_mode_override"), column("night_mode_override_until"), column("night_color_filter"),
		column("night_mode_mute"), column("night_mode_volume"), column("night_schedule"), "dim_schedule",
	}
	query := fmt.Sprintf("SELECT %s FROM devices WHERE night_start IS NOT NULL AND "+
		"(quiet_hours IS NULL OR quiet_hours = '' OR quiet_hours = '{}' OR quiet_hours = '{\"windows\":null}')",
		strings.Join(columns, ", "))

	var rows []legacyNightRow
	if err := db.WithContext(ctx).Raw(query).Scan(&rows).Error; err != nil {
		slog.Warn("Failed to read legacy night mode columns for conversion", "error", err)
		return
	}

	for _, row := range rows {
		quiet, approximated := legacyNightQuietHours(row)
		if approximated {
			slog.Warn("Night mode used sunrise or sunset, which quiet hours cannot follow; converted with its fixed times instead", "device_id", row.ID)
		}
		updates := map[string]any{
			"quiet_hours":          quiet,
			"quiet_override":       row.NightModeOverride,
			"quiet_override_until": row.NightModeOverrideUntil,
		}
		if dim := legacyDimSchedule(row); !reflect.DeepEqual(dim, row.DimSchedule) {
			updates["dim_schedule"] = dim
		}
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&data.Device{ID: row.ID}).Updates(updates).Error; err != nil {
				return err
			}
			return tx.Exec("UPDATE devices SET night_start = NULL WHERE id = ?", row.ID).Error
		})
		if err != nil {
			slog.Warn("Failed to convert legacy night mode to quiet hours", "device_id", row.ID, "error", err)
			continue
		}
		slog.Info("Converted legacy night mode to quiet hours", "device_id", row.ID)
	}
}

// legacyNightQuietHours maps night mode onto quiet hours windows. A weekend
// end becomes a second window on the days whose night ends on a weekend
// morning. Sunrise and sunset boundaries cannot be expressed, so they fall
// back to the fixed times, and the second return value reports that.
func legacyNightQuietHours(row legacyNightRow) (data.QuietHoursConfig, bool) {
	approximated := row.NightSchedule.UsesSun()
	start := legacyClockOr(row.NightStart, legacyNightStart)
	end := legacyClockOr(row.NightEnd, legacyNightEnd)
	if t := row.NightSchedule.End; t != nil && t.Kind == data.TriggerTime {
		end = legacyClockOr(&t.Time, end)
	}
	weekendEnd := end
	if t := row.NightSchedule.WeekendEnd; t != nil && t.Kind == data.TriggerTime {
		weekendEnd = legacyClockOr(&t.Time, end)
	}

	base := data.QuietWindow{
		Enabled: row.NightModeEnabled != nil && *row.NightModeEnabled,
		Mode:    data.QuietModeDim,
		Mute:    row.NightModeMute != nil && *row.NightModeMute,
	}
	base.StartHour, base.StartMin = splitClock(start)
	if app := deref(row.NightModeApp); app != "" && app != "None" {
		base.Mode = data.QuietModeApp
		base.AppIname = app
	} else if row.NightBrightness != nil {
		base.Brightness = data.Brightness(*row.NightBrightness)
	}
	if v := row.NightModeVolume; v != nil && *v >= 0 && *v <= 100 {
		volume := *v
		base.Volume = &volume
	}
	if f := deref(row.NightColorFilter); f != "" && f != string(data.ColorFilterNone) {
		filter := data.ColorFilter(f)
		base.ColorFilter = &filter
	}

	weekday := base
	weekday.EndHour, weekday.EndMin = splitClock(end)
	weekday.Days = 0x7F
	if weekendEnd == end {
		return data.QuietHoursConfig{Windows: []data.QuietWindow{weekday}}, approximated
	}

	// A weekend end applies to nights ending on Saturday or Sunday morning
	// (starting Friday or Saturday), or to Saturday and Sunday themselves for
	// a window within the day.
	weekend := base
	weekend.EndHour, weekend.EndMin = splitClock(weekendEnd)
	const sunday, friday, saturday = 1 << 0, 1 << 5, 1 << 6
	weekend.Days = saturday | sunday
	if clockMinutes(weekendEnd) <= clockMinutes(start) {
		weekend.Days = friday | saturday
	}
	weekday.Days = 0x7F &^ weekend.Days
	return data.QuietHoursConfig{Windows: []data.QuietWindow{weekday, weekend}}, approximated
}

// legacyDimSchedule replaces the dim schedule's references to the night end,
// explicit or by default, with the night end itself.
func legacyDimSchedule(row legacyNightRow) data.ModeSchedule {
	nightEnd := func(weekend bool) *data.ScheduleTrigger {
		if weekend && row.NightSchedule.WeekendEnd != nil {
			return row.NightSchedule.WeekendEnd
		}
		if row.NightSchedule.End != nil {
			return row.NightSchedule.End
		}
		return &data.ScheduleTrigger{Kind: data.TriggerTime, Time: legacyClockOr(row.NightEnd, legacyNightEnd)}
	}
	followsNight := func(t *data.ScheduleTrigger) bool { return t != nil && t.Kind == legacyTriggerNightEnd }

	dim := row.DimSchedule
	endFollowedNight := dim.End == nil || followsNight(dim.End)
	if endFollowedNight {
		dim.End = nightEnd(false)
	}
	if followsNight(dim.WeekendEnd) || (dim.WeekendEnd == nil && endFollowedNight && row.NightSchedule.WeekendEnd != nil) {
		dim.WeekendEnd = nightEnd(true)
	}
	// 06:00 is also the dim end without one, so keep that unset.
	if t := dim.End; t != nil && t.Kind == data.TriggerTime && t.Time == legacyNightEnd && t.NotBefore == "" && t.NotAfter == "" {
		dim.End = nil
	}
	return dim
}

// legacyClockOr returns value as HH:MM, or fallback when it is empty or not a
// valid time.
func legacyClockOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	hour, minute, ok := parseLegacyClock(*value)
	if !ok {
		return fallback
	}
	return fmt.Sprintf("%02d:%02d", hour, minute)
}

func parseLegacyClock(value string) (int, int, bool) {
	hourPart, minutePart, found := strings.Cut(value, ":")
	if !found {
		return 0, 0, false
	}
	hour, err := strconv.Atoi(hourPart)
	if err != nil || hour < 0 || hour > 23 {
		return 0, 0, false
	}
	minute, err := strconv.Atoi(minutePart)
	if err != nil || minute < 0 || minute > 59 {
		return 0, 0, false
	}
	return hour, minute, true
}

// splitClock splits a time already normalized by legacyClockOr.
func splitClock(value string) (uint8, uint8) {
	hour, minute, _ := parseLegacyClock(value)
	return uint8(hour), uint8(minute)
}

func clockMinutes(value string) int {
	hour, minute, _ := parseLegacyClock(value)
	return hour*60 + minute
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
