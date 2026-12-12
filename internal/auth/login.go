package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// LoginOptions configures the browser PKCE login.
type LoginOptions struct {
	ClientID    string
	AuthBaseURL string // default DefaultAuthBaseURL
	RedirectURI string // default DefaultRedirectURI; must be registered for the app
	Scopes      string // default DefaultScopes
	Audience    string // default DefaultAudience
	OpenBrowser bool
	Out         io.Writer
	Timeout     time.Duration // default 5 minutes
}

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// PKCEChallenge returns the S256 code challenge for a verifier.
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthorizeURL builds the browser URL for the authorization request.
func AuthorizeURL(o LoginOptions, challenge, state string) string {
	q := url.Values{
		"audience":              {o.Audience},
		"scope":                 {o.Scopes},
		"response_type":         {"code"},
		"client_id":             {o.ClientID},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"redirect_uri":          {o.RedirectURI},
		"state":                 {state},
	}
	return strings.TrimRight(o.AuthBaseURL, "/") + "/authorize?" + q.Encode()
}

func (o *LoginOptions) defaults() {
	if o.AuthBaseURL == "" {
		o.AuthBaseURL = DefaultAuthBaseURL
	}
	if o.RedirectURI == "" {
		o.RedirectURI = DefaultRedirectURI
	}
	if o.Scopes == "" {
		o.Scopes = DefaultScopes
	}
	if o.Audience == "" {
		o.Audience = DefaultAudience
	}
	if o.Timeout == 0 {
		o.Timeout = 5 * time.Minute
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
}

// Login runs the loopback PKCE flow and returns fresh credentials.
func Login(ctx context.Context, o LoginOptions) (*Credentials, error) {
	o.defaults()
	if o.ClientID == "" {
		return nil, errors.New("client id is required (--client-id or YOTO_CLIENT_ID; later logins reuse the one saved in the credentials file)")
	}
	redirect, err := url.Parse(o.RedirectURI)
	if err != nil || redirect.Scheme != "http" || redirect.Host == "" {
		return nil, fmt.Errorf("redirect URI must be an http loopback URL, got %q", o.RedirectURI)
	}
	verifier, err := randomURLSafe(48)
	if err != nil {
		return nil, err
	}
	state, err := randomURLSafe(16)
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", redirect.Host)
	if err != nil {
		return nil, fmt.Errorf("listen on %s for the OAuth callback: %w", redirect.Host, err)
	}
	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	mux := http.NewServeMux()
	mux.HandleFunc(redirect.Path, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != state {
			// A stray or stale request (browser retry, another local
			// process): reject it but keep waiting for the real callback.
			http.Error(w, "unexpected login callback (state mismatch); return to the newest login tab", http.StatusBadRequest)
			return
		}
		var res result
		switch {
		case q.Get("error") != "":
			res.err = fmt.Errorf("authorization failed: %s: %s", q.Get("error"), q.Get("error_description"))
		case q.Get("code") == "":
			res.err = errors.New("no authorization code in callback")
		default:
			res.code = q.Get("code")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if res.err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, "<h1>Yoto login failed</h1><p>%s</p>", html.EscapeString(res.err.Error()))
		} else {
			fmt.Fprint(w, "<h1>Yoto login complete</h1><p>You can close this tab and return to the terminal.</p>")
		}
		select {
		case results <- res:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	authURL := AuthorizeURL(o, PKCEChallenge(verifier), state)
	fmt.Fprintf(o.Out, "Open this URL in your browser to log in to Yoto:\n\n  %s\n\n", authURL)
	if o.OpenBrowser {
		_ = openBrowser(authURL)
	}
	fmt.Fprintf(o.Out, "Waiting for the callback on %s ...\n", o.RedirectURI)

	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	var res result
	select {
	case res = <-results:
	case <-ctx.Done():
		return nil, fmt.Errorf("timed out waiting for login: %w", ctx.Err())
	}
	if res.err != nil {
		return nil, res.err
	}
	oauth := &OAuth{BaseURL: o.AuthBaseURL}
	return oauth.ExchangeCode(ctx, o.ClientID, res.code, verifier, o.RedirectURI)
}

func openBrowser(u string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", u).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	default:
		return exec.Command("xdg-open", u).Start()
	}
}
