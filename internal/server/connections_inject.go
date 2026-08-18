package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"

	"tronbyt-server/internal/connections"
	"tronbyt-server/internal/data"
	"tronbyt-server/internal/oauth"

	"gorm.io/gorm"
)

// oauth2FieldsEntry memoizes the oauth2 fields extracted from one version
// of an app. Extracting them requires a full starlark evaluation
// (the schema loader runs the applet), which is far too expensive to
// repeat on every render on Pi-class hardware, so results are cached and
// revalidated against a cheap fingerprint of the app's source files.
// Negative results (no oauth2 fields, the overwhelmingly common case) are
// cached too.
type oauth2FieldsEntry struct {
	fingerprint string
	fields      []oauthSchemaField
}

// appFingerprint identifies the current content of an app cheaply enough
// to check on every render. Single-file apps use mtime+size; directory
// apps (every app from the system repo) fold in each source file, so
// editing or adding a .star invalidates the entry. A directory's own mtime
// is not enough: it doesn't change when a file inside is rewritten in
// place.
func appFingerprint(src *appSource) (string, error) {
	if !src.IsDir {
		info, err := src.Root.Stat(src.Name)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("f:%d:%d", info.ModTime().UnixNano(), info.Size()), nil
	}

	entries, err := fs.ReadDir(src.Root.FS(), ".") // sorted by filename
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("d:")
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".star") && name != "manifest.yaml" {
			continue
		}
		fi, err := entry.Info()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s:%d:%d;", name, fi.ModTime().UnixNano(), fi.Size())
	}
	return b.String(), nil
}

// oauth2FieldsForApp returns the oauth2 fields declared by the app, re-evaluating the schema only
// when the app's sources change.
func (s *Server) oauth2FieldsForApp(ctx context.Context, device *data.Device, src *appSource) []oauthSchemaField {
	if src.IsWebP() {
		return nil
	}
	fingerprint, err := appFingerprint(src)
	if err != nil {
		return nil
	}
	key := filepath.Join(src.Root.Name(), src.Name)

	s.oauth2FieldsMu.RLock()
	e, ok := s.oauth2FieldsCache[key]
	s.oauth2FieldsMu.RUnlock()
	if ok && e.fingerprint == fingerprint {
		return e.fields
	}

	schemaJSON, err := s.appSchema(ctx, device, src)
	if err != nil {
		// Don't cache failures. A transient error (a canceled request
		// context, or a get_schema() that fetches over the network) would
		// otherwise be pinned as "this app has no oauth2 fields" for the
		// life of the process, silently dropping token injection while the
		// UI still reports the account as connected.
		slog.Warn("Schema evaluation failed; skipping connection token injection",
			"path", key, "error", err)
		return nil
	}
	fields := oauthSchemaFields(schemaJSON)

	s.oauth2FieldsMu.Lock()
	if s.oauth2FieldsCache == nil {
		s.oauth2FieldsCache = make(map[string]oauth2FieldsEntry)
	}
	s.oauth2FieldsCache[key] = oauth2FieldsEntry{
		fingerprint: fingerprint,
		fields:      fields,
	}
	s.oauth2FieldsMu.Unlock()
	return fields
}

// serverOAuthFieldIDs returns the OAuth2 fields that server-managed OAuth
// clients sign in: those the app already holds a token for, and those
// declaring a token endpoint the user has a client for. Connections only
// handles the other fields, so every field has a single sign-in and a
// single source for its token. app may be nil for previews.
func (s *Server) serverOAuthFieldIDs(ctx context.Context, username string, app *data.App, fields []oauthSchemaField) map[string]bool {
	owned := make(map[string]bool)
	if len(fields) == 0 {
		return owned
	}
	if app != nil && app.ID != 0 {
		tokens, err := s.appOAuthTokens(ctx, app)
		if err != nil {
			slog.Error("Failed to load OAuth tokens", "app", app.Iname, "error", err)
		}
		for _, tok := range tokens {
			owned[tok.FieldID] = true
		}
	}
	user := &data.User{Username: username}
	for _, f := range fields {
		if owned[f.ID] || !f.serverManaged() {
			continue
		}
		issuerKey, err := oauth.IssuerKey(f.AuthorizationEndpoint, f.TokenEndpoint)
		if err != nil {
			continue
		}
		clients, err := s.usableOAuthClients(ctx, user, issuerKey)
		if err != nil {
			slog.Error("Failed to load OAuth clients", "error", err)
			continue
		}
		owned[f.ID] = len(clients) > 0
	}
	return owned
}

// connectionProviderForField returns the Connections provider that signs
// in the field: one whose preset matches the field's authorization
// endpoint and that the admin has configured.
func (s *Server) connectionProviderForField(f oauthSchemaField) (*connections.Provider, bool) {
	provider, ok := s.ConnectionsRegistry.MatchAuthorizeURL(f.AuthorizationEndpoint)
	if !ok {
		return nil, false
	}
	if !s.Connections.CodeFlowAvailable(provider) && !s.Connections.DeviceFlowAvailable(provider) {
		return nil, false
	}
	return provider, true
}

// injectConnectionTokens augments the render config with fresh access
// tokens for the OAuth2 fields Connections handles. It is best-effort: if
// a provider isn't recognised, isn't configured, or the user hasn't
// connected it, we leave the field absent so the starlark app can render
// its own "connect first" prompt.
//
// The returned set holds the field IDs that actually received a token;
// handleSchemaHandler uses it to route tokens into one-param handlers.
func (s *Server) injectConnectionTokens(ctx context.Context, config map[string]any, device *data.Device, app *data.App, src *appSource) map[string]bool {
	// A nil config is a legitimate input on the schema-handler path (the
	// request body may omit "config" entirely), and writing to a nil map
	// panics.
	if s.Connections == nil || s.ConnectionsRegistry == nil || config == nil || device == nil || device.Username == "" {
		return nil
	}

	fields := s.oauth2FieldsForApp(ctx, device, src)
	if len(fields) == 0 {
		return nil
	}
	serverOwned := s.serverOAuthFieldIDs(ctx, device.Username, app, fields)

	injected := make(map[string]bool, len(fields))
	for _, f := range fields {
		if serverOwned[f.ID] {
			continue
		}
		provider, ok := s.connectionProviderForField(f)
		if !ok {
			continue
		}
		token, err := s.Connections.AccessTokenForUser(ctx, provider.Name, device.Username)
		if err != nil {
			if !errors.Is(err, connections.ErrConnectionNotFound) {
				slog.Warn("Connection token unavailable for render", "provider", provider.Name, "user", device.Username, "error", err)
			}
			continue
		}
		// Pixlet's runtime stringifies config values before they reach
		// starlark, so we hand back a plain access token string. Apps
		// read config[field.id] as a string (the bearer token); they
		// never see the refresh token. Provider-side identifiers like
		// the Strava athlete id are derivable from the token itself.
		config[f.ID] = token
		injected[f.ID] = true
	}
	return injected
}

// annotateSchemaForUI rewrites the schema JSON before it's sent to the
// browser so the config form can render a Connect button for each OAuth2
// field Connections handles. Fields in serverOwned, and fields no
// configured provider matches, are left as they are for the server-managed
// OAuth UI. For the others we strip the bake-time client_id (the server
// controls credentials) and add tronbyt-specific hints:
//   - tronbyt_provider:     resolved provider name
//   - tronbyt_display_name: provider name for people
//   - tronbyt_device_flow:  bool, connect with a code instead of a redirect
//   - tronbyt_connected:    bool, does the user have a live connection?
//   - tronbyt_label:        display name from the connection (e.g. athlete name)
//   - tronbyt_scopes:       space-separated scopes to request
//
// The JS in configapp.html keys off these fields. Apps and pixlet itself
// continue to see the original shape; these extras are additive.
func (s *Server) annotateSchemaForUI(ctx context.Context, schemaJSON []byte, username string, serverOwned map[string]bool) []byte {
	if s.Connections == nil || s.ConnectionsRegistry == nil || len(schemaJSON) == 0 {
		return schemaJSON
	}

	var doc map[string]any
	if err := json.Unmarshal(schemaJSON, &doc); err != nil {
		return schemaJSON
	}
	rawFields, ok := doc["schema"].([]any)
	if !ok {
		return schemaJSON
	}

	mutated := false
	for _, raw := range rawFields {
		field, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := field["type"].(string)
		fieldID, _ := field["id"].(string)
		if typ != "oauth2" || serverOwned[fieldID] {
			continue
		}
		authzURL, _ := field["authorization_endpoint"].(string)
		provider, ok := s.connectionProviderForField(oauthSchemaField{AuthorizationEndpoint: authzURL})
		if !ok {
			continue
		}

		mutated = true
		field["tronbyt_provider"] = provider.Name
		field["tronbyt_display_name"] = provider.DisplayName
		// The device flow needs no secret, so GitHub is usable with just a
		// client id; the button then points at the code flow instead of a
		// redirect.
		field["tronbyt_device_flow"] = s.Connections.DeviceFlowAvailable(provider)

		// Don't leak the bake-time client_id from the app's schema; the
		// server uses its own. The auth flow happens server-side anyway.
		field["client_id"] = ""

		// Pass scopes through as a string the JS can forward.
		switch sc := field["scopes"].(type) {
		case []any:
			parts := make([]string, 0, len(sc))
			for _, v := range sc {
				if s, ok := v.(string); ok {
					parts = append(parts, s)
				}
			}
			field["tronbyt_scopes"] = strings.Join(parts, " ")
		case string:
			field["tronbyt_scopes"] = sc
		default:
			field["tronbyt_scopes"] = ""
		}

		// Look up the user's live connection (if any) for connection state.
		conn, err := gorm.G[data.Connection](s.DB).
			Where("user_id = ? AND provider = ?", username, provider.Name).
			First(ctx)
		if err == nil {
			field["tronbyt_connected"] = true
			field["tronbyt_label"] = conn.DisplayName
			field["tronbyt_connection_id"] = conn.ID
		} else {
			field["tronbyt_connected"] = false
		}
	}

	if !mutated {
		return schemaJSON
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return schemaJSON
	}
	return out
}
