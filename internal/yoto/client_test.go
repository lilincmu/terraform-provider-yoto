package yoto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lilincmu/terraform-provider-yoto/internal/fakeyoto"
)

func newClient(url string) *Client {
	return &Client{BaseURL: url, Tokens: StaticToken("tok"), MaxRetries: 3, RetryBase: time.Millisecond}
}

func TestRetriesTransientErrors(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	f.FailNext = 2
	if _, err := newClient(f.URL).ListMyContent(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPostIsNotRetried(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	f.FailNext = 1
	_, err := newClient(f.URL).PostContent(context.Background(), Card{"title": "x"})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestNotFound(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	_, err := newClient(f.URL).GetContent(context.Background(), "nope1")
	if !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
}

type flipToken struct {
	n           atomic.Int32
	invalidated atomic.Bool
}

func (f *flipToken) Token(context.Context) (string, error) {
	if f.invalidated.Load() {
		return "tok", nil
	}
	return "stale", nil
}

func (f *flipToken) Invalidate(context.Context) (string, error) {
	f.n.Add(1)
	f.invalidated.Store(true)
	return "tok", nil
}

func TestUnauthorizedTriggersOneRefresh(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	ft := &flipToken{}
	c := &Client{BaseURL: f.URL, Tokens: ft}
	if _, err := c.ListMyContent(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ft.n.Load() != 1 {
		t.Fatalf("invalidations = %d", ft.n.Load())
	}
}

func TestAudioUploadFlow(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	f.PollsBeforeDone = 2
	c := newClient(f.URL)
	ctx := context.Background()
	u, err := c.GetAudioUploadURL(ctx, "", "a.mp3")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("hello audio")
	if err := c.PutUpload(ctx, u.UploadURL, bytes.NewReader(data), int64(len(data)), "audio/mpeg"); err != nil {
		t.Fatal(err)
	}
	tr, err := c.WaitForTranscode(ctx, u.UploadID, false, PollOptions{Initial: time.Millisecond, Max: 2 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.TranscodedSha256) != 43 || tr.TranscodedInfo.ChannelsString() != "stereo" || tr.TranscodedInfo.Format != "opus" {
		t.Fatalf("bad transcode %+v", tr)
	}
}

func TestWaitForTranscodeHonoursContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"transcode":{"uploadId":"x"}}`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := newClient(srv.URL).WaitForTranscode(ctx, "x", false, PollOptions{Initial: 5 * time.Millisecond})
	if err == nil {
		t.Fatal("expected timeout")
	}
}

func TestAPIErrorMessage(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	err := newClient(f.URL).DeleteContent(context.Background(), "abcde")
	if err == nil || !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
	if got := err.Error(); !bytes.Contains([]byte(got), []byte("not-found")) {
		t.Fatalf("message = %q", got)
	}
}

func TestUnauthorizedPostRetriedOnceWithoutDuplicates(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	f.RejectUnauthorizedOnce = true
	ft := &flipToken{}
	ft.invalidated.Store(true) // token is "valid" but the server rejects it once
	c := &Client{BaseURL: f.URL, Tokens: ft}
	if _, err := c.PostContent(context.Background(), Card{"title": "once"}); err != nil {
		t.Fatal(err)
	}
	if len(f.Cards) != 1 || ft.n.Load() != 1 {
		t.Fatalf("cards = %d, invalidations = %d", len(f.Cards), ft.n.Load())
	}
}

func TestUploadNotCappedByRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		if r.Method == http.MethodPut {
			w.WriteHeader(200)
			return
		}
		_, _ = w.Write([]byte(`{"cards":[]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Tokens: StaticToken("tok"), RequestTimeout: 50 * time.Millisecond}
	data := []byte("big file")
	if err := c.PutUpload(context.Background(), srv.URL+"/put?sig=secret", bytes.NewReader(data), int64(len(data)), "audio/mpeg"); err != nil {
		t.Fatalf("upload capped by API request timeout: %v", err)
	}
	if _, err := c.ListMyContent(context.Background()); err == nil {
		t.Fatal("API call should be bounded by RequestTimeout")
	}
}

func TestUploadErrorRedactsSignedURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL
	srv.Close() // connection refused
	c := &Client{Tokens: StaticToken("tok")}
	err := c.PutUpload(context.Background(), u+"/put?X-Amz-Signature=secret", bytes.NewReader(nil), 0, "audio/mpeg")
	if err == nil || bytes.Contains([]byte(err.Error()), []byte("secret")) {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscodeFailureDetected(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	f.TranscodeFail = true
	c := newClient(f.URL)
	ctx := context.Background()
	u, _ := c.GetAudioUploadURL(ctx, "", "")
	_ = c.PutUpload(ctx, u.UploadURL, bytes.NewReader([]byte("x")), 1, "audio/mpeg")
	_, err := c.WaitForTranscode(ctx, u.UploadID, false, PollOptions{Initial: time.Millisecond})
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("could not transcode")) {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscodeGivesUpAfterNotFoundTimeout(t *testing.T) {
	f := fakeyoto.New("tok")
	defer f.Close()
	start := time.Now()
	_, err := newClient(f.URL).WaitForTranscode(context.Background(), "never-uploaded", false,
		PollOptions{Initial: time.Millisecond, Max: 5 * time.Millisecond, NotFoundTimeout: 50 * time.Millisecond})
	if err == nil || !IsNotFound(err) || !strings.Contains(err.Error(), "may have been rejected") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d < 50*time.Millisecond {
		t.Fatalf("gave up after %s, before the 50ms not-found budget", d)
	}
}

// The not-found budget is time-based, not a count: many fast 404 polls must
// not give up early, and the context deadline (timeouts.create) still wins.
func TestTranscode404sAllowedUntilDeadline(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if polls.Add(1) <= 40 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not-found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"transcode":{"uploadId":"x","transcodedSha256":"abc","transcodedInfo":{"duration":1,"fileSize":2,"channels":2,"format":"opus"}}}`))
	}))
	defer srv.Close()
	tr, err := newClient(srv.URL).WaitForTranscode(context.Background(), "x", false,
		PollOptions{Initial: time.Millisecond, Max: time.Millisecond})
	if err != nil || tr.TranscodedSha256 != "abc" {
		t.Fatalf("tr=%+v err=%v (after %d polls)", tr, err, polls.Load())
	}

	// Never found: the context deadline ends the wait, with a not-found hint.
	never := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer never.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err = newClient(never.URL).WaitForTranscode(ctx, "x", false, PollOptions{Initial: time.Millisecond, Max: time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscodeFailedShapes(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"uploadId":"x"}`:                                false,
		`{"progress":{"phase":"transcoding"}}`:            false,
		`{"progress":{"phase":"failed"}}`:                 true,
		`{"progress":{"status":"ERROR"}}`:                 true,
		`{"error":{"code":"bad-audio","message":"nope"}}`: true,
		`{"error":"unsupported"}`:                         true,
		`{"error":null}`:                                  false,
	} {
		var tr Transcode
		if err := json.Unmarshal([]byte(raw), &tr); err != nil {
			t.Fatal(err)
		}
		if _, got := tr.Failed(); got != want {
			t.Errorf("%s: failed = %v, want %v", raw, got, want)
		}
	}
}
