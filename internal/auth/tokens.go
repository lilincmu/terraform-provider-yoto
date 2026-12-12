package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// refreshMargin is how close to expiry an access token may get before we
// refresh it. Terraform applies can be long (audio transcodes), so be generous.
const refreshMargin = 5 * time.Minute

// OAuth talks to the Yoto login server.
type OAuth struct {
	BaseURL string // e.g. https://login.yotoplay.com
	HTTP    *http.Client
}

func (o *OAuth) httpClient() *http.Client {
	if o.HTTP != nil {
		return o.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int64  `json:"expires_in"`
	TokenType        string `json:"token_type"`
	Scope            string `json:"scope"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (o *OAuth) token(ctx context.Context, form url.Values) (*tokenResponse, error) {
	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = DefaultAuthBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := o.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tr tokenResponse
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		msg := tr.ErrorDescription
		if msg == "" {
			msg = tr.Error
		}
		if msg == "" && resp.StatusCode == http.StatusOK {
			// Never echo a 200 body: it may hold token fields.
			msg = "response had no access_token"
		}
		if msg == "" {
			msg = strings.TrimSpace(string(body))
			if len(msg) > 300 {
				msg = msg[:300] + "..."
			}
		}
		return nil, fmt.Errorf("token endpoint returned %d: %s", resp.StatusCode, msg)
	}
	return &tr, nil
}

// ExchangeCode trades an authorization code (PKCE) for tokens.
func (o *OAuth) ExchangeCode(ctx context.Context, clientID, code, verifier, redirectURI string) (*Credentials, error) {
	tr, err := o.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
	})
	if err != nil {
		return nil, err
	}
	if tr.RefreshToken == "" {
		return nil, fmt.Errorf("login succeeded but no refresh token was returned; is offline_access allowed for this app?")
	}
	return credsFrom(clientID, tr, ""), nil
}

// Refresh uses (and consumes) a refresh token.
func (o *OAuth) Refresh(ctx context.Context, clientID, refreshToken string) (*Credentials, error) {
	tr, err := o.token(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
	})
	if err != nil {
		return nil, err
	}
	return credsFrom(clientID, tr, refreshToken), nil
}

func credsFrom(clientID string, tr *tokenResponse, oldRefresh string) *Credentials {
	c := &Credentials{
		ClientID:     clientID,
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		TokenType:    tr.TokenType,
		Scope:        tr.Scope,
	}
	if c.RefreshToken == "" {
		c.RefreshToken = oldRefresh
	}
	if t, ok := JWTExpiry(tr.AccessToken); ok {
		c.ExpiresAt = t.Unix()
	} else if tr.ExpiresIn > 0 {
		c.ExpiresAt = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second).Unix()
	}
	return c
}

// FileTokenSource provides access tokens backed by a credentials file.
//
// Refresh tokens rotate and are single-use, so a refresh must never race with
// another process (terraform may run several provider processes, or the user
// may run plan in two terminals). Each refresh takes an exclusive flock on
// "<file>.lock", re-reads the file (another process may already have
// refreshed), and writes the rotated token atomically before unlocking.
type FileTokenSource struct {
	Path     string
	ClientID string // optional override; defaults to the file's client_id
	OAuth    *OAuth
	Now      func() time.Time

	mu     sync.Mutex
	cached *Credentials
}

func (s *FileTokenSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Token returns a valid access token, refreshing if needed.
func (s *FileTokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached.Valid(s.now(), refreshMargin) {
		return s.cached.AccessToken, nil
	}
	return s.refreshLocked(ctx, false)
}

// Invalidate forces the next Token call to refresh (used after a 401).
func (s *FileTokenSource) Invalidate(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshLocked(ctx, true)
}

func (s *FileTokenSource) refreshLocked(ctx context.Context, force bool) (string, error) {
	unlock, err := lockFile(ctx, s.Path+".lock")
	if err != nil {
		return "", fmt.Errorf("lock credentials: %w", err)
	}
	defer unlock()

	creds, err := ReadCredentials(s.Path)
	if err != nil {
		return "", err
	}
	// Another process may have refreshed while we waited for the lock. When
	// forcing, only reuse the file's token if it differs from ours.
	if creds.Valid(s.now(), refreshMargin) && (!force || s.cached == nil || creds.AccessToken != s.cached.AccessToken) {
		s.cached = creds
		return creds.AccessToken, nil
	}
	clientID := s.ClientID
	if clientID == "" {
		clientID = creds.ClientID
	}
	if clientID == "" {
		return "", fmt.Errorf("no client_id: set it in the provider config, YOTO_CLIENT_ID, or log in again")
	}
	if creds.RefreshToken == "" {
		return "", fmt.Errorf("credentials file %s has no refresh token; run `terraform-provider-yoto login`", s.Path)
	}
	oauth := s.OAuth
	if oauth == nil {
		oauth = &OAuth{}
	}
	fresh, err := oauth.Refresh(ctx, clientID, creds.RefreshToken)
	if err != nil {
		return "", fmt.Errorf("refresh access token (if this persists, run `terraform-provider-yoto login` again): %w", err)
	}
	if err := WriteCredentials(s.Path, fresh); err != nil {
		// The old refresh token is already consumed; surface loudly.
		return "", fmt.Errorf("refreshed token but could not save it to %s (you will need to log in again): %w", s.Path, err)
	}
	s.cached = fresh
	return fresh.AccessToken, nil
}
