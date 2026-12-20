package data

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The functions below are the dim schedule evaluation as it was before
// sun-aware schedules, copied verbatim apart from being turned into plain
// functions and taking the night end as an argument (dim mode used to end
// with night mode; the quiet hours migration turns that night end into the
// dim schedule's end). They pin the guarantee that devices with no sun
// triggers behave exactly as before, including on DST transition days.

func legacyDimBounds(d Device, nightEnd string) (string, string, bool) {
	if d.DimTime == nil || *d.DimTime == "" {
		return "", "", false
	}
	start := *d.DimTime
	end := "06:00"
	if nightEnd != "" {
		end = nightEnd
	}
	return start, end, true
}
func legacyDimActiveAt(d Device, nightEnd string, now time.Time) bool {
	if !d.DimModeEnabled {
		return false
	}
	start, end, ok := legacyDimBounds(d, nightEnd)
	if !ok {
		return false
	}

	currentMinutes := now.Hour()*60 + now.Minute()
	startMinutes, startOK := clockToMinutes(start)
	endMinutes, endOK := clockToMinutes(end)
	if !startOK || !endOK {
		return false
	}

	if startMinutes > endMinutes {
		return currentMinutes >= startMinutes || currentMinutes <= endMinutes
	}
	return currentMinutes >= startMinutes && currentMinutes <= endMinutes
}

// legacyGridTimes returns the HH:MM values to try as schedule boundaries:
// malformed values, every hour, and the half and quarter hours where DST
// transitions happen somewhere.
func legacyGridTimes() []string {
	times := []string{"", "23:59", "24:00", "7:5"}
	for h := range 24 {
		times = append(times, fmt.Sprintf("%02d:00", h))
	}
	return append(times, "22:30", "23:30", "00:30", "01:30", "02:15", "02:30", "02:45")
}

// DST transition days in 2026 where gaps and repeated hours land on common
// dim mode hours: Nuuk and Cairo shift at 23:00/00:00, Santiago at
// midnight, Lord Howe by 30 minutes.
var legacyZoneDays = []struct{ zone, day string }{
	{"UTC", "2026-06-15"},
	{"America/New_York", "2026-03-08"},
	{"America/New_York", "2026-11-01"},
	{"America/Nuuk", "2026-03-28"},
	{"America/Santiago", "2026-09-05"},
	{"Africa/Cairo", "2026-10-29"},
	{"Australia/Lord_Howe", "2026-10-04"},
	{"Pacific/Chatham", "2026-09-27"},
}

// legacyInstants steps through a day and a half of real time around the
// transition, so a repeated hour is visited twice.
func legacyInstants(t *testing.T, zone, day string) []time.Time {
	t.Helper()
	date, err := time.ParseInLocation("2006-01-02", day, mustLoad(t, zone))
	if err != nil {
		t.Fatal(err)
	}
	var instants []time.Time
	for at := date.Add(-6 * time.Hour); at.Before(date.Add(30 * time.Hour)); at = at.Add(30 * time.Minute) {
		instants = append(instants, at, at.Add(59*time.Second))
	}
	return instants
}

type mismatches struct {
	count    int
	examples []string
}

func (m *mismatches) addf(format string, args ...any) {
	m.count++
	if len(m.examples) < 10 {
		m.examples = append(m.examples, fmt.Sprintf(format, args...))
	}
}

func (m *mismatches) check(t *testing.T, what string) {
	t.Helper()
	assert.Zero(t, m.count, "%s diverges from legacy:\n%s", what, strings.Join(m.examples, "\n"))
}

// Devices without the new triggers must behave exactly as before, on DST
// transition days too.
func TestLegacyScheduleIsUnchanged(t *testing.T) {
	t.Parallel()
	times := legacyGridTimes()
	for _, zd := range legacyZoneDays {
		t.Run(zd.zone+"/"+zd.day, func(t *testing.T) {
			t.Parallel()
			instants := legacyInstants(t, zd.zone, zd.day)
			var dimmed mismatches
			for _, a := range times {
				for _, b := range times {
					dimTime := a
					dimDevice := Device{DimModeEnabled: true, DimTime: &dimTime}
					if b != "" {
						dimDevice.DimSchedule.End = &ScheduleTrigger{Kind: TriggerTime, Time: b}
					}
					for _, at := range instants {
						if got, want := dimDevice.GetScheduledDimModeIsActiveAt(at), legacyDimActiveAt(dimDevice, b, at); got != want {
							dimmed.addf("dim %s, night end %s at %s: got %v, legacy %v", a, b, at.Format(time.RFC3339), got, want)
						}
					}
				}
			}
			dimmed.check(t, "dim IsActive")
		})
	}
}
