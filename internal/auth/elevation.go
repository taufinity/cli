package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/taufinity/cli/internal/config"
)

// ElevationToken holds a short-lived CLI elevation credential.
type ElevationToken struct {
	Token     string    `json:"token"`
	SessionID uint      `json:"session_id"`
	ExpiresAt time.Time `json:"expires_at"`
	// Host is the Studio host that issued the token. An elevation is a row in
	// that host's database; it means nothing elsewhere and must never be sent
	// to another host.
	Host string `json:"host,omitempty"`
}

// Elevation tokens are kept per Studio host, like credentials. They used to
// be one file for every host: `auth elevate --env staging` replaced the
// production elevation, and anything that sent the stored token would have
// sent a staging credential to production.

// ElevationTokenPathFor returns the elevation file for a Studio API URL:
// elevation.token for production, elevation-<host>.token for any other host.
func ElevationTokenPathFor(apiURL string) string {
	name := "elevation.token"
	if key := hostFileKey(apiURL); key != "" {
		name = "elevation-" + key + ".token"
	}
	return filepath.Join(config.Dir(), name)
}

// elevationTokenPath returns the elevation file for the current API URL.
func elevationTokenPath() string {
	return ElevationTokenPathFor(currentURL())
}

// SaveElevationToken persists an elevation token for the current API URL,
// with secure permissions.
func SaveElevationToken(token string, sessionID uint, expiresAt time.Time) error {
	dir := config.Dir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	et := ElevationToken{Token: token, SessionID: sessionID, ExpiresAt: expiresAt, Host: hostName(currentURL())}
	data, err := json.Marshal(et)
	if err != nil {
		return fmt.Errorf("marshal elevation token: %w", err)
	}
	return os.WriteFile(elevationTokenPath(), data, 0600)
}

// LoadElevationToken reads the stored elevation token for the current API URL.
// Returns ("", 0, zero, nil) when there is none, and also when the file was
// written for another host or by a CLI that did not record the host (then the
// user elevates again; an elevation lasts at most a day anyway).
func LoadElevationToken() (token string, sessionID uint, expiresAt time.Time, err error) {
	data, err := os.ReadFile(elevationTokenPath())
	if err != nil {
		if os.IsNotExist(err) {
			return "", 0, time.Time{}, nil
		}
		return "", 0, time.Time{}, fmt.Errorf("read elevation token: %w", err)
	}
	var et ElevationToken
	if err := json.Unmarshal(data, &et); err != nil {
		return "", 0, time.Time{}, fmt.Errorf("corrupt elevation token: %w", err)
	}
	if et.Host == "" || et.Host != hostName(currentURL()) {
		return "", 0, time.Time{}, nil
	}
	return et.Token, et.SessionID, et.ExpiresAt, nil
}

// LoadLegacyElevationToken reads an elevation stored by a CLI from before the
// host was recorded: elevation.token without a host. Such a file may have been
// issued by any Studio host (old CLIs used one file for all), so it is only
// used to revoke it, never sent as an elevation. Returns ("", 0, nil) when
// there is none.
func LoadLegacyElevationToken() (token string, sessionID uint, err error) {
	data, err := os.ReadFile(ElevationTokenPathFor(""))
	if err != nil {
		if os.IsNotExist(err) {
			return "", 0, nil
		}
		return "", 0, fmt.Errorf("read elevation token: %w", err)
	}
	var et ElevationToken
	if err := json.Unmarshal(data, &et); err != nil {
		return "", 0, fmt.Errorf("corrupt elevation token: %w", err)
	}
	if et.Host != "" {
		return "", 0, nil
	}
	return et.Token, et.SessionID, nil
}

// RemoveLegacyElevationToken deletes elevation.token only while it is still
// the legacy (host-less) file, so it never removes a production elevation
// saved in the new format meanwhile.
func RemoveLegacyElevationToken() error {
	if tok, _, err := LoadLegacyElevationToken(); err != nil || tok == "" {
		return err
	}
	err := os.Remove(ElevationTokenPathFor(""))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// LiveElevationToken returns the current host's elevation token when it has
// not expired, else "". Errors read as no elevation: callers send it as an
// optional extra, and the server decides.
func LiveElevationToken() string {
	if !SafeForCredentials(apiURLOrDefault(currentURL())) {
		return ""
	}
	token, _, expiresAt, err := LoadElevationToken()
	if err != nil || token == "" || !time.Now().Before(expiresAt) {
		return ""
	}
	return token
}

// RemoveElevationToken deletes the current host's elevation token file.
func RemoveElevationToken() error {
	err := os.Remove(elevationTokenPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// hostName is the lower-cased host of apiURL, production for an empty or
// unparseable URL.
func hostName(apiURL string) string {
	key := hostFileKey(apiURL)
	if key == "" {
		return DefaultHost
	}
	return key
}

// hostFileKey is the file-name part for apiURL's host: "" for production,
// else the host with every character outside [a-z0-9.-] replaced by "_".
func hostFileKey(apiURL string) string {
	name := credentialsFileName(apiURL)
	if name == "credentials.json" {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(name, "credentials-"), ".json")
}

// apiURLOrDefault is apiURL, or production's URL when unset.
func apiURLOrDefault(apiURL string) string {
	if strings.TrimSpace(apiURL) == "" {
		return "https://" + DefaultHost
	}
	return apiURL
}
