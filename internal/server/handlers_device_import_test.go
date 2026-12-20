package server

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"tronbyt-server/internal/data"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// postJSONFile posts v as the multipart "file" field to handler.
func postJSONFile(t *testing.T, handler http.HandlerFunc, path string, user *data.User, device *data.Device, v any) {
	t.Helper()
	payload, err := json.Marshal(v)
	require.NoError(t, err)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", "config.json")
	require.NoError(t, err)
	_, err = part.Write(payload)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	ctx := context.WithValue(req.Context(), userContextKey, user)
	if device != nil {
		ctx = context.WithValue(ctx, deviceContextKey, device)
	}
	rr := httptest.NewRecorder()
	handler(rr, req.WithContext(ctx))
	require.Equal(t, http.StatusSeeOther, rr.Code)
}

func importDeviceConfig(t *testing.T, s *Server, user *data.User, device *data.Device, imported data.Device) {
	t.Helper()
	postJSONFile(t, s.handleImportDeviceConfig, "/devices/"+device.ID+"/import_config", user, device, imported)
}

var invalidSchedule = data.ModeSchedule{End: &data.ScheduleTrigger{Kind: data.TriggerTime, Time: "25:00"}}

func TestImportDeviceConfigCopiesSchedules(t *testing.T) {
	s := newTestServer(t)
	user := data.User{Username: "testuser"}
	require.NoError(t, s.DB.Create(&user).Error)
	device := data.Device{
		ID:       "importdev",
		Username: "testuser",
		APIKey:   "importkey",
		QuietHours: data.QuietHoursConfig{Windows: []data.QuietWindow{
			{Enabled: true, StartHour: 22, EndHour: 7, Days: 0x7F, Mode: data.QuietModeOff},
		}},
	}
	require.NoError(t, s.DB.Create(&device).Error)

	imported := data.Device{
		Name: "window",
		DimSchedule: data.ModeSchedule{
			Start: &data.ScheduleTrigger{Kind: data.TriggerSunset, Offset: 30, NotBefore: "17:00"},
			End:   &data.ScheduleTrigger{Kind: data.TriggerSunrise},
		},
	}
	importDeviceConfig(t, s, &user, &device, imported)

	var saved data.Device
	require.NoError(t, s.DB.First(&saved, "id = ?", device.ID).Error)
	assert.Equal(t, imported.DimSchedule, saved.DimSchedule)
	assert.Empty(t, saved.QuietHours.Windows, "the target's old quiet hours are replaced, not kept")
}

func TestImportDeviceConfigRejectsInvalidSchedule(t *testing.T) {
	s := newTestServer(t)
	user := data.User{Username: "testuser"}
	require.NoError(t, s.DB.Create(&user).Error)
	device := data.Device{ID: "importdev", Username: "testuser", APIKey: "importkey", Name: "before"}
	require.NoError(t, s.DB.Create(&device).Error)

	for name, imported := range map[string]data.Device{
		"dim schedule": {Name: "after", DimSchedule: invalidSchedule},
		"quiet hours": {Name: "after", QuietHours: data.QuietHoursConfig{Windows: []data.QuietWindow{
			{Enabled: true, StartHour: 22, EndHour: 30, Days: 0x7F, Mode: data.QuietModeOff},
		}}},
	} {
		importDeviceConfig(t, s, &user, &device, imported)

		var saved data.Device
		require.NoError(t, s.DB.First(&saved, "id = ?", device.ID).Error)
		assert.Equal(t, "before", saved.Name, "nothing is imported for invalid %s", name)
	}
}

func TestImportDeviceConfigRejectsInvalidInstallationID(t *testing.T) {
	pushedPath := "pushed:_/1"
	for name, app := range map[string]*data.App{
		"iname with separator": {Name: "clock", Iname: "a/b"},
		"ephemeral pushed ID":  {Name: "pushed", Iname: "100", Pushed: true, Path: &pushedPath},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestServer(t)
			user := data.User{Username: "testuser"}
			require.NoError(t, s.DB.Create(&user).Error)
			device := data.Device{ID: "importdev", Username: "testuser", APIKey: "importkey", Name: "before"}
			require.NoError(t, s.DB.Create(&device).Error)

			imported := data.Device{Name: "after", Apps: []*data.App{app}}
			importDeviceConfig(t, s, &user, &device, imported)

			var saved data.Device
			require.NoError(t, s.DB.First(&saved, "id = ?", device.ID).Error)
			assert.Equal(t, "before", saved.Name, "nothing is imported")
		})
	}
}
