// Package yoto is a thin client for the parts of the Yoto API used by the
// Terraform provider: MYO content, audio upload/transcode, cover images and
// display icons.
package yoto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the production Yoto API.
const DefaultBaseURL = "https://api.yotoplay.com"

// TokenSource supplies bearer tokens.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Invalidator is optionally implemented by token sources that can force a
// refresh after the API rejects a token.
type Invalidator interface {
	Invalidate(ctx context.Context) (string, error)
}

// StaticToken is a TokenSource for tests.
type StaticToken string

func (s StaticToken) Token(context.Context) (string, error) { return string(s), nil }

// Client is a Yoto API client.
type Client struct {
	BaseURL   string
	HTTP      *http.Client
	Tokens    TokenSource
	UserAgent string
	// MaxRetries for 429/5xx responses on idempotent requests and uploads.
	MaxRetries int
	// RetryBase is the first backoff delay (doubles each attempt, with jitter).
	RetryBase time.Duration
	// RequestTimeout bounds each JSON API attempt (default 2m). It does not
	// apply to PutUpload, which is bounded only by the caller's context.
	RequestTimeout time.Duration
}

// APIError is a non-2xx response from the API.
type APIError struct {
	Method     string
	Path       string
	StatusCode int
	Code       string
	Message    string
	Body       string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Body
	}
	if len(msg) > 500 {
		msg = msg[:500] + "..."
	}
	if e.Code != "" {
		return fmt.Sprintf("yoto API %s %s: %d %s: %s", e.Method, e.Path, e.StatusCode, e.Code, msg)
	}
	return fmt.Sprintf("yoto API %s %s: %d: %s", e.Method, e.Path, e.StatusCode, msg)
}

// IsNotFound reports whether err is a 404 from the API.
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusNotFound
}

func (c *Client) base() string {
	if c.BaseURL == "" {
		return DefaultBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

// defaultHTTP has no overall timeout: a whole-request timeout would also
// cap large uploads regardless of the resource's timeouts.create. Callers
// bound requests with contexts instead (see Client.RequestTimeout).
var defaultHTTP = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout:   30 * time.Second,
	ResponseHeaderTimeout: 2 * time.Minute,
	IdleConnTimeout:       90 * time.Second,
	ForceAttemptHTTP2:     true,
}}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return defaultHTTP
}

func (c *Client) requestTimeout() time.Duration {
	if c.RequestTimeout > 0 {
		return c.RequestTimeout
	}
	return 2 * time.Minute
}

type request struct {
	method      string
	path        string
	query       url.Values
	body        []byte
	contentType string
	retry       bool // safe to retry on 429/5xx
}

// do performs an authenticated API request and decodes JSON into out (if non-nil).
func (c *Client) do(ctx context.Context, r request, out any) error {
	u := c.base() + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	maxRetries := c.MaxRetries
	if !r.retry {
		maxRetries = 0
	}
	base := c.RetryBase
	if base == 0 {
		base = time.Second
	}
	reauthed := false
	for attempt := 0; ; attempt++ {
		token, err := c.Tokens.Token(ctx)
		if err != nil {
			return err
		}
		var body io.Reader
		if r.body != nil {
			body = bytes.NewReader(r.body)
		}
		attemptCtx, cancel := context.WithTimeout(ctx, c.requestTimeout())
		req, err := http.NewRequestWithContext(attemptCtx, r.method, u, body)
		if err != nil {
			cancel()
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		if r.contentType != "" {
			req.Header.Set("Content-Type", r.contentType)
		}
		if c.UserAgent != "" {
			req.Header.Set("User-Agent", c.UserAgent)
		}
		resp, err := c.httpClient().Do(req)
		if err != nil {
			cancel()
			if attempt < maxRetries && ctx.Err() == nil {
				if werr := sleep(ctx, backoff(base, attempt)); werr != nil {
					return werr
				}
				continue
			}
			return err
		}
		respBody, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		cancel()
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusUnauthorized && !reauthed {
			if inv, ok := c.Tokens.(Invalidator); ok {
				reauthed = true
				if _, err := inv.Invalidate(ctx); err != nil {
					return err
				}
				attempt--
				continue
			}
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < maxRetries {
			wait := backoff(base, attempt)
			if ra, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && ra > 0 {
				wait = time.Duration(ra) * time.Second
			}
			if werr := sleep(ctx, wait); werr != nil {
				return werr
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return newAPIError(r.method, r.path, resp.StatusCode, respBody)
		}
		if out != nil && len(bytes.TrimSpace(respBody)) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return fmt.Errorf("decode %s %s response: %w", r.method, r.path, err)
			}
		}
		return nil
	}
}

func newAPIError(method, path string, status int, body []byte) *APIError {
	e := &APIError{Method: method, Path: path, StatusCode: status, Body: strings.TrimSpace(string(body))}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &env) == nil {
		e.Code = env.Error.Code
		e.Message = env.Error.Message
		if e.Message == "" {
			e.Message = env.Message
		}
	}
	return e
}

func backoff(base time.Duration, attempt int) time.Duration {
	d := base << attempt
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d/2 + time.Duration(rand.Int63n(int64(d/2)+1))
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
