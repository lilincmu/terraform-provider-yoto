// Package auth handles Yoto OAuth tokens: the browser PKCE login, the
// credentials file on disk, and refreshing access tokens safely across
// concurrent processes (Yoto refresh tokens are single-use).
package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Default OAuth endpoints and parameters for Yoto.
const (
	DefaultAuthBaseURL = "https://login.yotoplay.com"
	DefaultAudience    = "https://api.yotoplay.com"
	// DefaultScopes are requested at login. user:icons:manage is needed for
	// icon upload and the public icon list; offline_access yields a refresh token.
	DefaultScopes      = "user:content:view user:content:manage user:icons:manage offline_access"
	DefaultRedirectURI = "http://127.0.0.1:8787/callback"
)

// Credentials is the on-disk token file format.
type Credentials struct {
	ClientID     string `json:"client_id"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type,omitempty"`
	Scope        string `json:"scope,omitempty"`
	// ExpiresAt is the access token expiry as a Unix timestamp (seconds).
	ExpiresAt int64 `json:"expires_at"`
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// DefaultCredentialsFile returns ~/.config/yoto/credentials.json.
func DefaultCredentialsFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "yoto", "credentials.json"), nil
}

// ExpandPath expands a leading "~/" to the user's home directory.
func ExpandPath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// LoginClientID picks the client id for `login`: the explicit value (the
// --client-id flag or YOTO_CLIENT_ID) if set, else the one saved in the
// credentials file by a previous login. It returns "" if neither exists.
func LoginClientID(explicit, credentialsPath string) string {
	if explicit != "" {
		return explicit
	}
	if c, err := ReadCredentials(credentialsPath); err == nil {
		return c.ClientID
	}
	return ""
}

// ReadCredentials loads the credentials file.
func ReadCredentials(path string) (*Credentials, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("credentials file %s not found; run `terraform-provider-yoto login` first", path)
		}
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse credentials file %s: %w", path, err)
	}
	return &c, nil
}

// WriteCredentials writes the file atomically (temp file + rename) with mode 0600.
// The lock file stays next to the configured path, so a symlinked file is still
// locked consistently.
func WriteCredentials(path string, c *Credentials) error {
	// Write through a symlink (e.g. into a secrets dir) instead of replacing it.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	c.UpdatedAt = time.Now().Unix()
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".credentials-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// JWTExpiry returns the exp claim of a JWT without verifying it.
func JWTExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp == 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(claims.Exp), 0), true
}

// expiry returns the best-known access token expiry.
func (c *Credentials) expiry() time.Time {
	if c.ExpiresAt > 0 {
		return time.Unix(c.ExpiresAt, 0)
	}
	if t, ok := JWTExpiry(c.AccessToken); ok {
		return t
	}
	return time.Time{}
}

// Valid reports whether the access token is usable for at least `margin`.
func (c *Credentials) Valid(now time.Time, margin time.Duration) bool {
	if c == nil || c.AccessToken == "" {
		return false
	}
	return now.Add(margin).Before(c.expiry())
}
