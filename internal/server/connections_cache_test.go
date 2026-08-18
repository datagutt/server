package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"tronbyt-server/internal/data"
	"tronbyt-server/internal/oauth"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeStarApp writes a minimal pixlet app whose schema declares one
// OAuth2 field pointing at authorizeURL, and returns its path.
func writeStarApp(t *testing.T, dir, authorizeURL string) string {
	t.Helper()
	return writeStarAppWithTokenEndpoint(t, dir, authorizeURL, "")
}

// writeStarAppWithTokenEndpoint is writeStarApp for a field that also
// declares a token endpoint, which server-managed OAuth clients can sign
// in. Pixlet requires such a field to leave client_id and handler to the
// server.
func writeStarAppWithTokenEndpoint(t *testing.T, dir, authorizeURL, tokenURL string) string {
	t.Helper()
	signIn := `handler = oauth_handler,
                client_id = "unused",`
	if tokenURL != "" {
		signIn = fmt.Sprintf("token_endpoint = %q,", tokenURL)
	}
	src := fmt.Sprintf(`
load("render.star", "render")
load("schema.star", "schema")

def main(config):
    return render.Root(child = render.Text("hi"))

def oauth_handler(params):
    return ""

def get_schema():
    return schema.Schema(
        version = "1",
        fields = [
            schema.OAuth2(
                id = "auth",
                name = "Test Provider",
                desc = "Connect your account",
                icon = "link",
                authorization_endpoint = "%s",
                %s
                scopes = ["read"],
            ),
        ],
    )
`, authorizeURL, signIn)

	path := filepath.Join(dir, "app.star")
	require.NoError(t, os.WriteFile(path, []byte(src), 0o644))
	return path
}

// plainStarApp writes an app with no OAuth2 field — the common case that
// must be cached negatively so renders don't re-evaluate starlark.
func plainStarApp(t *testing.T, path string) {
	t.Helper()
	src := `
load("render.star", "render")

def main(config):
    return render.Root(child = render.Text("plain"))
`
	require.NoError(t, os.WriteFile(path, []byte(src), 0o644))
}

// openTestAppSource opens an app file the way renders do.
func openTestAppSource(t *testing.T, path string) *appSource {
	t.Helper()
	src, err := openAppSourcePath(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	return src
}

var aliceDevice = &data.Device{ID: "dev1", Username: "alice"}

func TestOAuth2FieldsForAppCachesAndInvalidates(t *testing.T) {
	s := newTestServer(t)
	path := writeStarApp(t, t.TempDir(), "https://www.strava.com/oauth/authorize")

	src := openTestAppSource(t, path)

	first := s.oauth2FieldsForApp(context.Background(), aliceDevice, src)
	require.Len(t, first, 1)
	assert.Equal(t, "auth", first[0].ID)
	assert.Equal(t, "https://www.strava.com/oauth/authorize", first[0].AuthorizationEndpoint)

	// A second call must hit the cache: same backing array, no re-evaluation.
	second := s.oauth2FieldsForApp(context.Background(), aliceDevice, src)
	require.Len(t, second, 1)
	assert.Same(t, &first[0], &second[0], "expected the cached slice, not a fresh parse")

	// Rewriting the app invalidates the entry (mtime and size both change).
	plainStarApp(t, path)
	assert.Empty(t, s.oauth2FieldsForApp(context.Background(), aliceDevice, src),
		"cache must invalidate when the app file changes")
}

func TestOAuth2FieldsForAppMissingFile(t *testing.T) {
	s := newTestServer(t)
	path := writeStarApp(t, t.TempDir(), "https://www.strava.com/oauth/authorize")
	src := openTestAppSource(t, path)
	require.NoError(t, os.Remove(path))
	assert.Nil(t, s.oauth2FieldsForApp(context.Background(), aliceDevice, src))
}

// TestInjectConnectionTokensEndToEnd walks the whole path: a connected
// user, an app declaring an OAuth2 field for that provider, and the
// resulting render config carrying a live access token.
func TestInjectConnectionTokensEndToEnd(t *testing.T) {
	s, fp, cookie := makeServerWithFakeProvider(t)
	_ = cookie

	path := writeStarApp(t, t.TempDir(), fp.server.URL+"/authorize")

	// Connect alice to the fake provider.
	_, err := s.Connections.ExchangeCode(
		context.Background(), "fake", "alice",
		"http://localhost/oauth-callback", "auth-code", []string{"read"},
	)
	require.NoError(t, err)

	config := map[string]any{}
	injected := s.injectConnectionTokens(context.Background(), config, aliceDevice, nil, openTestAppSource(t, path))

	assert.True(t, injected["auth"], "the oauth2 field should be reported as injected")
	assert.Equal(t, "fake-access-token", config["auth"],
		"apps receive a plain access-token string, never the refresh token")
}

func TestInjectConnectionTokensSkipsUnconnectedUser(t *testing.T) {
	s, fp, _ := makeServerWithFakeProvider(t)
	path := writeStarApp(t, t.TempDir(), fp.server.URL+"/authorize")

	config := map[string]any{}
	injected := s.injectConnectionTokens(context.Background(), config, aliceDevice, nil, openTestAppSource(t, path))

	assert.Empty(t, injected)
	assert.NotContains(t, config, "auth",
		"an unconnected user leaves the field absent so the app can prompt")
}

// connectAliceToFake gives alice a Connections token for the fake provider.
func connectAliceToFake(t *testing.T, s *Server) {
	t.Helper()
	_, err := s.Connections.ExchangeCode(
		context.Background(), "fake", "alice",
		"http://localhost/oauth-callback", "auth-code", []string{"read"},
	)
	require.NoError(t, err)
}

// A field the user has a server-managed OAuth client for is signed in
// there, so Connections must not hand the app a second token.
func TestInjectConnectionTokensDefersToServerOAuthClient(t *testing.T) {
	s, fp, _ := makeServerWithFakeProvider(t)
	authURL, tokenURL := fp.server.URL+"/authorize", fp.server.URL+"/token"
	path := writeStarAppWithTokenEndpoint(t, t.TempDir(), authURL, tokenURL)
	connectAliceToFake(t, s)

	src := openTestAppSource(t, path)
	injected := s.injectConnectionTokens(context.Background(), map[string]any{}, aliceDevice, nil, src)
	require.True(t, injected["auth"], "without an OAuth client, Connections signs the field in")

	issuerKey, err := oauth.IssuerKey(authURL, tokenURL)
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&data.OAuthClient{
		ID: "c1", Name: "Mine", OwnerUsername: "alice",
		AuthorizationEndpoint: authURL, TokenEndpoint: tokenURL, IssuerKey: issuerKey,
	}).Error)

	config := map[string]any{}
	injected = s.injectConnectionTokens(context.Background(), config, aliceDevice, nil, src)
	assert.Empty(t, injected)
	assert.NotContains(t, config, "auth")
}

// A field the app already holds a server-managed OAuth token for keeps
// that token, even when the app declares no token endpoint any more.
func TestInjectConnectionTokensDefersToServerOAuthToken(t *testing.T) {
	s, fp, _ := makeServerWithFakeProvider(t)
	path := writeStarApp(t, t.TempDir(), fp.server.URL+"/authorize")
	connectAliceToFake(t, s)

	app := &data.App{ID: 7, DeviceID: aliceDevice.ID, Iname: "100"}
	require.NoError(t, s.DB.Create(&data.OAuthToken{
		AppID: app.ID, DeviceID: app.DeviceID, Iname: app.Iname, FieldID: "auth", OAuthClientID: "c1",
	}).Error)

	config := map[string]any{}
	injected := s.injectConnectionTokens(context.Background(), config, aliceDevice, app, openTestAppSource(t, path))
	assert.Empty(t, injected)
	assert.NotContains(t, config, "auth")
}
