package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var jwtSeq atomic.Int64

func fakeJWT(exp time.Time) string {
	enc := base64.RawURLEncoding
	payload, _ := json.Marshal(map[string]any{"exp": exp.Unix(), "jti": jwtSeq.Add(1)})
	return enc.EncodeToString([]byte(`{"alg":"none"}`)) + "." + enc.EncodeToString(payload) + ".sig"
}

// fakeAuth is a token endpoint whose refresh tokens are single-use.
type fakeAuth struct {
	mu       sync.Mutex
	valid    map[string]bool
	n        int
	refreshs int
	codes    map[string]string // code -> expected verifier
}

func newFakeAuth(initialRefresh string) *fakeAuth {
	return &fakeAuth{valid: map[string]bool{initialRefresh: true}, codes: map[string]string{}}
}

func (f *fakeAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/oauth/token" {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Form.Get("grant_type") {
	case "refresh_token":
		rt := r.Form.Get("refresh_token")
		if !f.valid[rt] {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"invalid_grant","error_description":"Unknown or invalid refresh token."}`)
			return
		}
		delete(f.valid, rt) // single use
		f.refreshs++
	case "authorization_code":
		want, ok := f.codes[r.Form.Get("code")]
		if !ok || PKCEChallenge(r.Form.Get("code_verifier")) != want {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
	default:
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.n++
	next := fmt.Sprintf("rt-%d", f.n)
	f.valid[next] = true
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": fakeJWT(time.Now().Add(time.Hour)), "refresh_token": next,
		"expires_in": 3600, "token_type": "Bearer", "scope": DefaultScopes,
	})
}

func writeCreds(t *testing.T, c *Credentials) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "yoto", "credentials.json")
	if err := WriteCredentials(p, c); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWriteCredentialsMode(t *testing.T) {
	p := writeCreds(t, &Credentials{AccessToken: "a", RefreshToken: "r"})
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix permission bits; Go reports 0666 for any writable file.
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

func TestCachedTokenUsedWithoutRefresh(t *testing.T) {
	fa := newFakeAuth("rt-0")
	srv := httptest.NewServer(fa)
	defer srv.Close()
	access := fakeJWT(time.Now().Add(time.Hour))
	p := writeCreds(t, &Credentials{ClientID: "cid", AccessToken: access, RefreshToken: "rt-0"})
	ts := &FileTokenSource{Path: p, OAuth: &OAuth{BaseURL: srv.URL}}
	got, err := ts.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != access || fa.refreshs != 0 {
		t.Fatalf("expected cached token without refresh; refreshes=%d", fa.refreshs)
	}
}

func TestRefreshRotatesAndPersists(t *testing.T) {
	fa := newFakeAuth("rt-0")
	srv := httptest.NewServer(fa)
	defer srv.Close()
	p := writeCreds(t, &Credentials{ClientID: "cid", AccessToken: fakeJWT(time.Now().Add(time.Minute)), RefreshToken: "rt-0"})
	ts := &FileTokenSource{Path: p, OAuth: &OAuth{BaseURL: srv.URL}}
	if _, err := ts.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	c, _ := ReadCredentials(p)
	if c.RefreshToken != "rt-1" || c.ClientID != "cid" {
		t.Fatalf("rotated token not saved: %+v", c)
	}
	// Second call uses the in-memory cache.
	if _, err := ts.Token(context.Background()); err != nil || fa.refreshs != 1 {
		t.Fatalf("unexpected refreshes=%d err=%v", fa.refreshs, err)
	}
}

// Several "processes" (independent token sources on one file) refreshing at
// once must consume the single-use refresh token exactly once.
func TestConcurrentRefreshIsSerialised(t *testing.T) {
	fa := newFakeAuth("rt-0")
	srv := httptest.NewServer(fa)
	defer srv.Close()
	p := writeCreds(t, &Credentials{ClientID: "cid", AccessToken: "expired", ExpiresAt: 1, RefreshToken: "rt-0"})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ts := &FileTokenSource{Path: p, OAuth: &OAuth{BaseURL: srv.URL}}
			if _, err := ts.Token(context.Background()); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if fa.refreshs != 1 {
		t.Fatalf("refreshes = %d, want 1", fa.refreshs)
	}
}

func TestInvalidateForcesRefresh(t *testing.T) {
	fa := newFakeAuth("rt-0")
	srv := httptest.NewServer(fa)
	defer srv.Close()
	p := writeCreds(t, &Credentials{ClientID: "cid", AccessToken: fakeJWT(time.Now().Add(time.Hour)), RefreshToken: "rt-0"})
	ts := &FileTokenSource{Path: p, OAuth: &OAuth{BaseURL: srv.URL}}
	old, _ := ts.Token(context.Background())
	nw, err := ts.Invalidate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if nw == old || fa.refreshs != 1 {
		t.Fatalf("expected a new token; refreshes=%d", fa.refreshs)
	}
}

func TestRefreshErrorMentionsLogin(t *testing.T) {
	fa := newFakeAuth("other")
	srv := httptest.NewServer(fa)
	defer srv.Close()
	p := writeCreds(t, &Credentials{ClientID: "cid", AccessToken: "x", ExpiresAt: 1, RefreshToken: "stale"})
	ts := &FileTokenSource{Path: p, OAuth: &OAuth{BaseURL: srv.URL}}
	_, err := ts.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "login") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginPKCE(t *testing.T) {
	fa := newFakeAuth("unused")
	srv := httptest.NewServer(fa)
	defer srv.Close()

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", port)

	pr, pw := newLineCapture()
	done := make(chan struct{})
	var creds *Credentials
	var loginErr error
	go func() {
		defer close(done)
		creds, loginErr = Login(context.Background(), LoginOptions{
			ClientID: "cid", AuthBaseURL: srv.URL, RedirectURI: redirect, Out: pw, Timeout: 10 * time.Second,
		})
	}()
	authURL := pr.waitFor(t, srv.URL+"/authorize?")
	u, _ := url.Parse(strings.TrimSpace(authURL))
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("audience") != DefaultAudience || q.Get("scope") != DefaultScopes {
		t.Fatalf("bad authorize query: %v", q)
	}
	fa.mu.Lock()
	fa.codes["the-code"] = q.Get("code_challenge")
	fa.mu.Unlock()
	stray, err := http.Get(q.Get("redirect_uri") + "?code=evil&state=wrong")
	if err != nil {
		t.Fatal(err)
	}
	stray.Body.Close()
	if stray.StatusCode != http.StatusBadRequest {
		t.Fatalf("stray callback status %d", stray.StatusCode)
	}
	cb := q.Get("redirect_uri") + "?code=the-code&state=" + url.QueryEscape(q.Get("state"))
	resp, err := http.Get(cb)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	<-done
	if loginErr != nil {
		t.Fatal(loginErr)
	}
	if creds.RefreshToken == "" || creds.ClientID != "cid" || creds.ExpiresAt == 0 {
		t.Fatalf("bad creds %+v", creds)
	}
}

// lineCapture is an io.Writer that lets a test wait for printed text.
type lineCapture struct {
	mu  sync.Mutex
	buf strings.Builder
}

func newLineCapture() (*lineCapture, *lineCapture) { c := &lineCapture{}; return c, c }

func (c *lineCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *lineCapture) waitFor(t *testing.T, prefix string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		s := c.buf.String()
		c.mu.Unlock()
		for _, line := range strings.Split(s, "\n") {
			if l := strings.TrimSpace(line); strings.HasPrefix(l, prefix) {
				return l
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("did not see %q", prefix)
	return ""
}

func TestLockHonoursContext(t *testing.T) {
	p := filepath.Join(t.TempDir(), "creds.lock")
	unlock, err := lockFile(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := lockFile(ctx, p); err == nil {
		t.Fatal("second lock should time out")
	}
}

func TestWriteCredentialsKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "secrets", "yoto.json")
	_ = os.MkdirAll(filepath.Dir(target), 0o700)
	_ = os.WriteFile(target, []byte("{}"), 0o600)
	link := filepath.Join(dir, "credentials.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteCredentials(link, &Credentials{AccessToken: "a"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink replaced by a regular file")
	}
	if c, err := ReadCredentials(target); err != nil || c.AccessToken != "a" {
		t.Fatalf("target not updated: %v %v", c, err)
	}
}

func TestTokenErrorDoesNotEchoTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"refresh_token":"super-secret"}`)
	}))
	defer srv.Close()
	_, err := (&OAuth{BaseURL: srv.URL}).Refresh(context.Background(), "cid", "rt")
	if err == nil || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginClientIDFallsBackToSavedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "creds.json")
	if got := LoginClientID("", path); got != "" {
		t.Fatalf("no file: got %q, want empty", got)
	}
	if err := WriteCredentials(path, &Credentials{ClientID: "saved-id", RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	if got := LoginClientID("", path); got != "saved-id" {
		t.Fatalf("got %q, want the saved client id", got)
	}
	if got := LoginClientID("flag-id", path); got != "flag-id" {
		t.Fatalf("got %q, want the explicit client id to win", got)
	}
}
