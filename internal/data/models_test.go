package data

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func quietDevice(windows ...QuietWindow) Device {
	return Device{QuietHours: QuietHoursConfig{Windows: windows}}
}

// windowAround builds a quiet window (all days) that is guaranteed active at now,
// used to exercise time.Now-based methods deterministically.
func windowAround(now time.Time, mode QuietMode) QuietWindow {
	start := now.Add(-90 * time.Minute)
	end := now.Add(90 * time.Minute)
	return QuietWindow{
		Enabled:   true,
		StartHour: uint8(start.Hour()),
		StartMin:  uint8(start.Minute()),
		EndHour:   uint8(end.Hour()),
		EndMin:    uint8(end.Minute()),
		Days:      0x7F,
		Mode:      mode,
	}
}

func TestGetActiveQuietWindowOvernightWrap(t *testing.T) {
	now := time.Date(2026, time.April, 24, 23, 30, 0, 0, time.UTC) // Friday
	fri := uint8(1) << uint(now.Weekday())
	d := quietDevice(QuietWindow{Enabled: true, StartHour: 22, EndHour: 6, Days: fri, Mode: QuietModeDim})
	assert.NotNil(t, d.GetActiveQuietWindow(now))

	// Just before the window opens, it is inactive.
	before := time.Date(2026, time.April, 24, 21, 30, 0, 0, time.UTC)
	assert.Nil(t, d.GetActiveQuietWindow(before))
}

func TestGetActiveQuietWindowDayMaskExcludes(t *testing.T) {
	now := time.Date(2026, time.April, 24, 23, 30, 0, 0, time.UTC) // Friday
	sat := uint8(1) << uint((int(now.Weekday())+1)%7)
	d := quietDevice(QuietWindow{Enabled: true, StartHour: 22, EndHour: 6, Days: sat, Mode: QuietModeDim})
	// A Saturday-only window's evening does not cover Friday evening.
	assert.Nil(t, d.GetActiveQuietWindow(now))
}

func TestGetActiveQuietWindowWrappedMorningAttribution(t *testing.T) {
	now := time.Date(2026, time.April, 25, 5, 0, 0, 0, time.UTC) // Saturday 05:00
	friday := uint8(1) << uint((int(now.Weekday())+6)%7)
	// A Friday-only overnight window covers into Saturday morning.
	dFri := quietDevice(QuietWindow{Enabled: true, StartHour: 22, EndHour: 6, Days: friday, Mode: QuietModeDim})
	assert.NotNil(t, dFri.GetActiveQuietWindow(now))

	// A Saturday-only window does NOT cover Saturday morning; that portion
	// belongs to the window that started Friday night.
	saturday := uint8(1) << uint(now.Weekday())
	dSat := quietDevice(QuietWindow{Enabled: true, StartHour: 22, EndHour: 6, Days: saturday, Mode: QuietModeDim})
	assert.Nil(t, dSat.GetActiveQuietWindow(now))
}

func TestGetActiveQuietWindowEndEqualsStartNeverActive(t *testing.T) {
	now := time.Date(2026, time.April, 24, 22, 0, 0, 0, time.UTC)
	d := quietDevice(QuietWindow{Enabled: true, StartHour: 22, EndHour: 22, Days: 0x7F, Mode: QuietModeDim})
	assert.Nil(t, d.GetActiveQuietWindow(now))
}

func TestGetActiveQuietWindowDisabledIgnored(t *testing.T) {
	now := time.Date(2026, time.April, 24, 23, 30, 0, 0, time.UTC)
	d := quietDevice(QuietWindow{Enabled: false, StartHour: 22, EndHour: 6, Days: 0x7F, Mode: QuietModeDim})
	assert.Nil(t, d.GetActiveQuietWindow(now))
}

func TestGetEffectiveBrightnessQuietModes(t *testing.T) {
	now := time.Now().In(time.Local)

	off := Device{Brightness: 80, QuietHours: QuietHoursConfig{Windows: []QuietWindow{windowAround(now, QuietModeOff)}}}
	assert.Equal(t, 0, off.GetEffectiveBrightness())

	dim := Device{Brightness: 80, QuietHours: QuietHoursConfig{Windows: []QuietWindow{windowAround(now, QuietModeDim)}}}
	dim.QuietHours.Windows[0].Brightness = 10
	assert.Equal(t, 10, dim.GetEffectiveBrightness())

	app := Device{Brightness: 80, QuietHours: QuietHoursConfig{Windows: []QuietWindow{windowAround(now, QuietModeApp)}}}
	assert.Equal(t, 80, app.GetEffectiveBrightness())

	none := Device{Brightness: 80}
	assert.Equal(t, 80, none.GetEffectiveBrightness())
}

func TestGetQuietIsActiveManualOverride(t *testing.T) {
	now := time.Now()
	overrideUntil := now.Add(30 * time.Minute)

	// Override forces quiet OFF even though a window would otherwise be active,
	// so delivery falls back to the normal brightness.
	forcedOff := false
	d := Device{
		Brightness:         80,
		QuietHours:         QuietHoursConfig{Windows: []QuietWindow{windowAround(now.In(time.Local), QuietModeOff)}},
		QuietOverride:      &forcedOff,
		QuietOverrideUntil: &overrideUntil,
	}
	assert.False(t, d.GetQuietIsActive())
	assert.Equal(t, 80, d.GetEffectiveBrightness())

	// Override forces quiet ON with no scheduled window active.
	forcedOn := true
	d2 := Device{QuietOverride: &forcedOn, QuietOverrideUntil: &overrideUntil}
	assert.True(t, d2.GetQuietIsActive())
}

func TestGetQuietNextChangeAt(t *testing.T) {
	now := time.Date(2026, time.April, 24, 23, 30, 0, 0, time.UTC) // Friday
	d := quietDevice(QuietWindow{Enabled: true, StartHour: 22, EndHour: 6, Days: 0x7F, Mode: QuietModeDim})
	next := d.GetQuietNextChangeAt(now)
	require.NotNil(t, next)
	assert.Equal(t, time.Date(2026, time.April, 25, 6, 0, 0, 0, time.UTC), *next)

	// After midnight the window that started the evening before ends first.
	next = d.GetQuietNextChangeAt(time.Date(2026, time.April, 25, 2, 50, 0, 0, time.UTC))
	require.NotNil(t, next)
	assert.Equal(t, time.Date(2026, time.April, 25, 6, 0, 0, 0, time.UTC), *next)
}

func TestDeviceGetDimModeIsActiveUsesManualOverride(t *testing.T) {
	override := true
	overrideUntil := time.Now().Add(30 * time.Minute)
	dimTime := "18:00"
	device := Device{
		DimModeEnabled:       true,
		DimTime:              &dimTime,
		DimModeOverride:      &override,
		DimModeOverrideUntil: &overrideUntil,
	}

	assert.True(t, device.GetDimModeIsActive())
}

func TestDeviceHasTimezone(t *testing.T) {
	tz := "America/New_York"

	assert.False(t, (*Device)(nil).HasTimezone())

	assert.False(t, (&Device{}).HasTimezone())

	device := &Device{
		Location: DeviceLocation{Timezone: tz},
	}
	assert.True(t, device.HasTimezone())

	device = &Device{
		Location: DeviceLocation{Description: "Somewhere"},
	}
	assert.False(t, device.HasTimezone())

	device = &Device{
		Timezone: &tz,
	}
	assert.True(t, device.HasTimezone())

	empty := ""
	device = &Device{Timezone: &empty}
	assert.False(t, device.HasTimezone())
}

func TestDeviceGetLocation(t *testing.T) {
	ny, chicago, empty, invalid := "America/New_York", "America/Chicago", "", "Not/AZone"
	tests := []struct {
		name   string
		device Device
		want   string // "" means the server's local timezone
	}{
		{"no timezone", Device{}, ""},
		{"location timezone", Device{Location: DeviceLocation{Timezone: ny}}, ny},
		{"explicit timezone wins over location", Device{Timezone: &ny, Location: DeviceLocation{Timezone: chicago}}, ny},
		{"empty override falls back to location", Device{Timezone: &empty, Location: DeviceLocation{Timezone: ny}}, ny},
		{"empty override without location uses server timezone", Device{Timezone: &empty}, ""},
		{"invalid override uses server timezone", Device{Timezone: &invalid}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.device.GetLocation()
			if tc.want == "" {
				assert.Same(t, time.Local, got) // its name depends on $TZ
				return
			}
			assert.Equal(t, tc.want, got.String())
		})
	}
}

// An empty timezone override used to evaluate quiet hours in UTC (#966).
func TestDeviceQuietHoursEmptyTimezoneOverrideUsesLocation(t *testing.T) {
	empty := ""
	device := Device{
		QuietHours: QuietHoursConfig{Windows: []QuietWindow{
			{Enabled: true, StartHour: 22, EndHour: 6, Days: 0x7F, Mode: QuietModeOff},
		}},
		Timezone: &empty,
		Location: DeviceLocation{Timezone: "America/New_York"},
	}
	// 23:30 UTC is 19:30 in New York: inside the window in UTC, outside it locally.
	at := time.Date(2026, time.April, 24, 23, 30, 0, 0, time.UTC)
	assert.False(t, device.GetQuietIsActiveAt(at))
}

func TestDeviceSupportsHTTPFirmwareCommands(t *testing.T) {
	httpDevice := Device{
		Type: DeviceTidbytGen1,
		Info: DeviceInfo{ProtocolType: ProtocolHTTP},
	}
	wsDevice := Device{
		Type: DeviceTidbytGen1,
		Info: DeviceInfo{ProtocolType: ProtocolWS},
	}
	otherDevice := Device{
		Type: DeviceOther,
		Info: DeviceInfo{ProtocolType: ProtocolHTTP},
	}

	assert.True(t, httpDevice.SupportsHTTPFirmwareCommands())
	assert.False(t, wsDevice.SupportsHTTPFirmwareCommands())
	assert.False(t, otherDevice.SupportsHTTPFirmwareCommands())
}

func TestDeviceSupportsColorOrder(t *testing.T) {
	cases := []struct {
		name    string
		version string
		want    bool
	}{
		{"no version", "", false},
		{"dev", "dev", true},
		{"below minimum", "v1.6.9", false},
		{"exactly minimum", "v1.7.0", true},
		{"above minimum", "v1.7.3", true},
		{"no v prefix", "1.8.0", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Device{Info: DeviceInfo{FirmwareVersion: tc.version}}
			assert.Equal(t, tc.want, d.SupportsColorOrder())
		})
	}
}
func TestDeviceTypeCanvasAndDisplaySize(t *testing.T) {
	tests := []struct {
		name                        string
		deviceType                  DeviceType
		canvasWidth, canvasHeight   int
		displayWidth, displayHeight int
	}{
		{"classic", DeviceRaspberryPi, 64, 32, 64, 32},
		{"tidbyt", DeviceTidbytGen1, 64, 32, 64, 32},
		{"wide renders 2x", DeviceRaspberryPiWide, 64, 32, 128, 64},
		{"square", DeviceRaspberryPiSquare, 64, 64, 64, 64},
		{"square s3", DeviceMatrixPortalSquare, 64, 64, 64, 64},
		{"wide s3 renders 2x", DeviceMatrixPortalWide, 64, 32, 128, 64},
		{"waveshare wide s3 renders 2x", DeviceWaveshareS3Wide, 64, 32, 128, 64},
		{"unknown falls back", DeviceOther, 64, 32, 64, 32},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			width, height := tt.deviceType.CanvasSize()
			assert.Equal(t, tt.canvasWidth, width)
			assert.Equal(t, tt.canvasHeight, height)

			width, height = tt.deviceType.DisplaySize()
			assert.Equal(t, tt.displayWidth, width)
			assert.Equal(t, tt.displayHeight, height)
		})
	}
}

// Niblet is an ESP32-S3 64x32 board with its own pin map; it must not reuse
// the Tronbyt S3 firmware image.
func TestDeviceTypeNibletHasItsOwnFirmware(t *testing.T) {
	assert.True(t, DeviceNiblet.SupportsFirmware())
	assert.True(t, DeviceNiblet.SupportsOTA())
	nibletWidth, nibletHeight := DeviceNiblet.DisplaySize()
	assert.Equal(t, 64, nibletWidth)
	assert.Equal(t, 32, nibletHeight)

	firmware := DeviceNiblet.FirmwareFilename(false)
	merged := DeviceNiblet.MergedFilename(false)
	assert.Equal(t, "niblet.bin", firmware)
	assert.Equal(t, "niblet_merged.bin", merged)
	assert.NotEqual(t, DeviceTronbytS3.FirmwareFilename(false), firmware)
	assert.NotEqual(t, DeviceTronbytS3.MergedFilename(false), merged)
	assert.Equal(t, NibletBrightnessScale, DeviceNiblet.DefaultBrightnessScale())
}

// The square MatrixPortal is a firmware device, so it needs its own binaries
// rather than silently inheriting the 64x32 ones: flashing those would light
// the panel at the wrong geometry.
func TestDeviceTypeSquareMatrixPortalHasItsOwnFirmware(t *testing.T) {
	assert.True(t, DeviceMatrixPortalSquare.SupportsFirmware())
	assert.True(t, DeviceMatrixPortalSquare.SupportsOTA())

	firmware := DeviceMatrixPortalSquare.FirmwareFilename(false)
	merged := DeviceMatrixPortalSquare.MergedFilename(false)
	assert.Equal(t, "matrixportal-s3-square.bin", firmware)
	assert.Equal(t, "matrixportal-s3-square_merged.bin", merged)
	assert.NotEqual(t, DeviceMatrixPortal.FirmwareFilename(false), firmware)
	assert.NotEqual(t, DeviceMatrixPortal.MergedFilename(false), merged)
}

func TestDeviceTypeSquareRoundTripsAsSlug(t *testing.T) {
	assert.Equal(t, "raspberrypi_square", DeviceRaspberryPiSquare.Slug())
	assert.Equal(t, DeviceRaspberryPiSquare, StringToDeviceType["raspberrypi_square"])
	assert.Equal(t, "matrixportal_s3_square", DeviceMatrixPortalSquare.Slug())
	assert.Equal(t, DeviceMatrixPortalSquare, StringToDeviceType["matrixportal_s3_square"])

	// Persistence and the API both go through the slug, so an unrecognised
	// value must not silently become a square panel.
	var scanned DeviceType
	require.NoError(t, scanned.Scan("raspberrypi_square"))
	assert.Equal(t, DeviceRaspberryPiSquare, scanned)
	require.NoError(t, scanned.Scan("nonsense"))
	assert.Equal(t, DeviceOther, scanned)
}

// The wide MatrixPortal drives the same 128x64 panel as the Tronbyt S3 Wide,
// but the boards are not interchangeable: the Tronbyt S3 Wide image enables
// octal PSRAM, which claims GPIO 35/36/37, and on a MatrixPortal S3 those are
// the HUB75 D/B/B2 lines. It has to get its own binaries, never the Tronbyt S3
// Wide ones or the 64x32 MatrixPortal ones.
func TestDeviceTypeWideMatrixPortalHasItsOwnFirmware(t *testing.T) {
	assert.True(t, DeviceMatrixPortalWide.SupportsFirmware())
	assert.True(t, DeviceMatrixPortalWide.SupportsOTA())

	firmware := DeviceMatrixPortalWide.FirmwareFilename(false)
	merged := DeviceMatrixPortalWide.MergedFilename(false)
	assert.Equal(t, "matrixportal-s3-wide.bin", firmware)
	assert.Equal(t, "matrixportal-s3-wide_merged.bin", merged)
	for _, other := range []DeviceType{DeviceTronbytS3Wide, DeviceMatrixPortal} {
		assert.NotEqual(t, other.FirmwareFilename(false), firmware)
		assert.NotEqual(t, other.MergedFilename(false), merged)
	}
}

func TestDeviceTypeWideMatrixPortalRoundTripsAsSlug(t *testing.T) {
	assert.Equal(t, "matrixportal_s3_wide", DeviceMatrixPortalWide.Slug())
	assert.Equal(t, DeviceMatrixPortalWide, StringToDeviceType["matrixportal_s3_wide"])
	assert.Equal(t, "MatrixPortal S3 Wide", DeviceMatrixPortalWide.String())

	var scanned DeviceType
	require.NoError(t, scanned.Scan("matrixportal_s3_wide"))
	assert.Equal(t, DeviceMatrixPortalWide, scanned)
}

func TestDeviceTypeWideWaveshareS3HasItsOwnFirmware(t *testing.T) {
	assert.True(t, DeviceWaveshareS3Wide.SupportsFirmware())
	assert.True(t, DeviceWaveshareS3Wide.SupportsOTA())

	firmware := DeviceWaveshareS3Wide.FirmwareFilename(false)
	merged := DeviceWaveshareS3Wide.MergedFilename(false)
	assert.Equal(t, "waveshare-s3-wide.bin", firmware)
	assert.Equal(t, "waveshare-s3-wide_merged.bin", merged)
	for _, other := range []DeviceType{DeviceTronbytS3Wide, DeviceWaveshareS3, DeviceMatrixPortalWide} {
		assert.NotEqual(t, other.FirmwareFilename(false), firmware)
		assert.NotEqual(t, other.MergedFilename(false), merged)
	}
}

func TestDeviceTypeWideWaveshareS3RoundTripsAsSlug(t *testing.T) {
	assert.Equal(t, "waveshare_s3_wide", DeviceWaveshareS3Wide.Slug())
	assert.Equal(t, DeviceWaveshareS3Wide, StringToDeviceType["waveshare_s3_wide"])
	assert.Equal(t, "Waveshare S3 Wide", DeviceWaveshareS3Wide.String())

	var scanned DeviceType
	require.NoError(t, scanned.Scan("waveshare_s3_wide"))
	assert.Equal(t, DeviceWaveshareS3Wide, scanned)
}

// A device type that offers firmware but names no binary would fail only at
// the point someone tries to flash it, so check the pairing directly. Merged
// images are deliberately not required: Pixoticker ships OTA-only.
func TestEveryFirmwareDeviceTypeNamesABinary(t *testing.T) {
	for deviceType, slug := range DeviceTypeToString {
		if !deviceType.SupportsFirmware() {
			continue
		}
		assert.NotEmptyf(t, deviceType.FirmwareFilename(false),
			"%s claims firmware support but names no binary", slug)
	}
}

// TestRaspberryPiSupportsOTAAndNamesTronberry verifies the expected behavior under test.
func TestRaspberryPiSupportsOTAAndNamesTronberry(t *testing.T) {
	piTypes := []DeviceType{DeviceRaspberryPi, DeviceRaspberryPiWide, DeviceRaspberryPiSquare}
	for _, dt := range piTypes {
		assert.True(t, dt.SupportsOTA(), "%s should support OTA", dt.Slug())
		assert.True(t, dt.IsRaspberryPi(), "%s should be recognized as Raspberry Pi", dt.Slug())
		assert.Equal(t, "tronberry", dt.FirmwareFilename(false))
		assert.Equal(t, "tronberry", dt.FirmwareFilename(true))

		d := &Device{
			Type: dt,
			Info: DeviceInfo{
				FirmwareVersion: "v0.1.0",
			},
		}
		assert.True(t, d.OTACapable(), "%s with version v0.1.0 should be OTA capable", dt.Slug())

		dDev := &Device{
			Type: dt,
			Info: DeviceInfo{
				FirmwareVersion: "dev",
			},
		}
		assert.True(t, dDev.OTACapable(), "%s with version dev should be OTA capable", dt.Slug())

		dNoVer := &Device{
			Type: dt,
			Info: DeviceInfo{
				FirmwareVersion: "",
			},
		}
		assert.False(t, dNoVer.OTACapable(), "%s with empty version should not be OTA capable", dt.Slug())
	}
}

// TestDeviceType_SupportsAudio verifies the expected behavior under test.
func TestDeviceType_SupportsAudio(t *testing.T) {
	assert.False(t, DeviceTidbytGen1.SupportsAudio())
	assert.False(t, DevicePixoticker.SupportsAudio())
	assert.True(t, DeviceTidbytGen2.SupportsAudio())
	assert.True(t, DeviceRaspberryPi.SupportsAudio())
	assert.True(t, DeviceRaspberryPiWide.SupportsAudio())
	assert.True(t, DeviceRaspberryPiSquare.SupportsAudio())
	assert.True(t, DeviceTronbytS3.SupportsAudio())
	assert.True(t, DeviceTronbytS3Wide.SupportsAudio())
	assert.True(t, DeviceNiblet.SupportsAudio())
	assert.True(t, DeviceMatrixPortal.SupportsAudio())
	assert.True(t, DeviceMatrixPortalWS.SupportsAudio())
	assert.True(t, DeviceMatrixPortalSquare.SupportsAudio())
	assert.True(t, DeviceMatrixPortalWide.SupportsAudio())
	assert.True(t, DeviceWaveshareS3.SupportsAudio())
	assert.True(t, DeviceWaveshareS3Wide.SupportsAudio())
	assert.True(t, DeviceOther.SupportsAudio())

	gen1Dev := &Device{
		Type: DeviceTidbytGen1,
	}
	assert.False(t, gen1Dev.SupportsAudio())
	assert.Equal(t, AudioCapNone, gen1Dev.GetAudioCapability())
	assert.False(t, gen1Dev.HasSpeaker())

	gen2Dev := &Device{
		Type: DeviceTidbytGen2,
	}
	assert.True(t, gen2Dev.SupportsAudio())
	assert.Equal(t, AudioCapPiezo, gen2Dev.GetAudioCapability())
	assert.True(t, gen2Dev.HasSpeaker())

	nibletDev := &Device{
		Type: DeviceNiblet,
	}
	assert.True(t, nibletDev.SupportsAudio())
	assert.Equal(t, AudioCapPiezo, nibletDev.GetAudioCapability())
	assert.True(t, nibletDev.HasSpeaker())
}

func TestDevicePreferFirmwareUpdateUI(t *testing.T) {
	t.Parallel()

	neverSeen := &Device{}
	assert.False(t, neverSeen.PreferFirmwareUpdateUI())

	reportedVersion := &Device{Info: DeviceInfo{FirmwareVersion: "v1.2.3"}}
	assert.True(t, reportedVersion.PreferFirmwareUpdateUI())

	lastSeen := time.Now()
	seen := &Device{LastSeen: &lastSeen}
	assert.True(t, seen.PreferFirmwareUpdateUI())
}
