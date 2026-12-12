package yoto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// UploadURL is the response of GET /media/transcode/audio/uploadUrl.
type UploadURL struct {
	UploadID string `json:"uploadId"`
	// UploadURL is empty when the server already has this file (only possible
	// when a sha256 was supplied).
	UploadURL string `json:"uploadUrl"`
}

// GetAudioUploadURL requests a signed upload URL. sha256Hex and filename are
// optional hints; when the sha is already known to Yoto the returned
// UploadURL may be empty and the upload can be skipped.
func (c *Client) GetAudioUploadURL(ctx context.Context, sha256Hex, filename string) (*UploadURL, error) {
	q := url.Values{}
	if sha256Hex != "" {
		q.Set("sha256", sha256Hex)
	}
	if filename != "" {
		q.Set("filename", filename)
	}
	var out struct {
		Upload UploadURL `json:"upload"`
	}
	if err := c.do(ctx, request{method: http.MethodGet, path: "/media/transcode/audio/uploadUrl", query: q, retry: true}, &out); err != nil {
		return nil, err
	}
	if out.Upload.UploadID == "" {
		return nil, fmt.Errorf("yoto API returned no uploadId")
	}
	return &out.Upload, nil
}

// PutUpload sends the file bytes to the signed upload URL (no auth header).
func (c *Client) PutUpload(ctx context.Context, uploadURL string, body io.ReadSeeker, size int64, contentType string) error {
	var lastErr error
	for attempt := 0; attempt <= c.MaxRetries; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, backoff(c.retryBase(), attempt-1)); err != nil {
				return err
			}
		}
		if _, err := body.Seek(0, io.SeekStart); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, io.NopCloser(body))
		if err != nil {
			return err
		}
		req.ContentLength = size
		req.Header.Set("Content-Type", contentType)
		resp, err := c.httpClient().Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("upload to signed URL: %w", ctx.Err())
			}
			lastErr = redactURLError(err)
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
			return nil
		}
		lastErr = &APIError{Method: http.MethodPut, Path: "(signed upload URL)", StatusCode: resp.StatusCode, Body: string(b)}
		if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
			return lastErr
		}
	}
	return lastErr
}

// redactURLError drops the request URL (which carries the upload signature)
// from transport errors.
func redactURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s (signed upload URL): %w", ue.Op, ue.Err)
	}
	return err
}

func (c *Client) retryBase() time.Duration {
	if c.RetryBase == 0 {
		return time.Second
	}
	return c.RetryBase
}

// TranscodedInfo describes a transcoded audio file.
type TranscodedInfo struct {
	Duration float64         `json:"duration"`
	FileSize float64         `json:"fileSize"`
	Channels json.RawMessage `json:"channels"`
	Format   string          `json:"format"`
	Metadata map[string]any  `json:"metadata,omitempty"`
}

// ChannelsString normalises channels, which the API has been seen to return
// either as a number (1/2) or a string ("mono"/"stereo").
func (t TranscodedInfo) ChannelsString() string {
	var n float64
	if json.Unmarshal(t.Channels, &n) == nil {
		switch n {
		case 1:
			return "mono"
		case 2:
			return "stereo"
		default:
			return fmt.Sprintf("%g", n)
		}
	}
	var s string
	if json.Unmarshal(t.Channels, &s) == nil {
		return s
	}
	return ""
}

// Transcode is the transcode status of an upload.
type Transcode struct {
	UploadID         string          `json:"uploadId"`
	TranscodedSha256 string          `json:"transcodedSha256"`
	TranscodedInfo   *TranscodedInfo `json:"transcodedInfo"`
	Progress         json.RawMessage `json:"progress,omitempty"`
	Error            json.RawMessage `json:"error,omitempty"`
}

// GetTranscode checks the transcode status of an upload once.
func (c *Client) GetTranscode(ctx context.Context, uploadID string, loudnorm bool) (*Transcode, error) {
	q := url.Values{"loudnorm": {fmt.Sprint(loudnorm)}}
	var out struct {
		Transcode Transcode `json:"transcode"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/media/upload/" + url.PathEscape(uploadID) + "/transcoded", query: q, retry: true}, &out)
	if err != nil {
		return nil, err
	}
	return &out.Transcode, nil
}

// Failed reports whether the transcode reports a terminal error. The live
// failure shape is not documented, so look for any of the plausible markers:
// an "error" object or string, or a progress phase/status containing
// "fail" or "error".
func (t *Transcode) Failed() (string, bool) {
	if len(t.Error) > 0 && string(t.Error) != "null" {
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(t.Error, &e) == nil && (e.Code != "" || e.Message != "") {
			return strings.TrimSpace(e.Code + " " + e.Message), true
		}
		var s string
		if json.Unmarshal(t.Error, &s) == nil && s != "" {
			return s, true
		}
		return string(t.Error), true
	}
	var p struct {
		Phase  string `json:"phase"`
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if len(t.Progress) > 0 && json.Unmarshal(t.Progress, &p) == nil {
		if p.Error != "" {
			return p.Error, true
		}
		for _, v := range []string{p.Phase, p.Status} {
			l := strings.ToLower(v)
			if strings.Contains(l, "fail") || strings.Contains(l, "error") {
				return v, true
			}
		}
	}
	return "", false
}

// PollOptions controls WaitForTranscode.
type PollOptions struct {
	Initial time.Duration // first delay, default 2s
	Max     time.Duration // cap, default 30s
	// NotFoundTimeout is how long the API may keep answering "not found"
	// before WaitForTranscode gives up (default 10m). A new upload can be
	// unknown for a while before Yoto registers it, longer for big files.
	// ctx's deadline still applies, so a shorter create timeout wins.
	NotFoundTimeout time.Duration
}

// defaultNotFoundTimeout bounds how long an upload may stay unknown to Yoto.
const defaultNotFoundTimeout = 10 * time.Minute

// WaitForTranscode polls until the transcode has a sha256 or ctx is done.
// While not finished the API may answer 404, which is treated as pending
// for up to opts.NotFoundTimeout.
func (c *Client) WaitForTranscode(ctx context.Context, uploadID string, loudnorm bool, opts PollOptions) (*Transcode, error) {
	delay := opts.Initial
	if delay == 0 {
		delay = 2 * time.Second
	}
	maxDelay := opts.Max
	if maxDelay == 0 {
		maxDelay = 30 * time.Second
	}
	notFoundTimeout := opts.NotFoundTimeout
	if notFoundTimeout == 0 {
		notFoundTimeout = defaultNotFoundTimeout
	}
	var notFoundSince time.Time // start of the current run of 404s
	var lastNotFound error
	for {
		t, err := c.GetTranscode(ctx, uploadID, loudnorm)
		switch {
		case IsNotFound(err):
			if notFoundSince.IsZero() {
				notFoundSince = time.Now()
			}
			lastNotFound = err
			if waited := time.Since(notFoundSince); waited >= notFoundTimeout {
				return nil, fmt.Errorf("upload %s was still not found by Yoto after %s; the upload may have been rejected: %w",
					uploadID, waited.Round(time.Second), err)
			}
		case err != nil:
			if ctx.Err() != nil && lastNotFound != nil {
				return nil, stillNotFound(uploadID, notFoundSince, err)
			}
			return nil, err
		default:
			notFoundSince, lastNotFound = time.Time{}, nil
			if t.TranscodedSha256 != "" && t.TranscodedInfo != nil {
				return t, nil
			}
			if msg, failed := t.Failed(); failed {
				return nil, fmt.Errorf("yoto could not transcode upload %s: %s", uploadID, msg)
			}
		}
		if err := sleep(ctx, delay); err != nil {
			if lastNotFound != nil {
				return nil, stillNotFound(uploadID, notFoundSince, err)
			}
			return nil, fmt.Errorf("waiting for transcode of upload %s: %w", uploadID, err)
		}
		delay = delay * 3 / 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
}

// stillNotFound wraps a context error that ended a run of 404s.
func stillNotFound(uploadID string, since time.Time, err error) error {
	return fmt.Errorf("waiting for transcode of upload %s (still not found by Yoto after %s): %w",
		uploadID, time.Since(since).Round(time.Second), err)
}

// CoverImage is the response of a cover upload.
type CoverImage struct {
	MediaID  string `json:"mediaId"`
	MediaURL string `json:"mediaUrl"`
}

// UploadCoverImage uploads a cover image (raw bytes).
func (c *Client) UploadCoverImage(ctx context.Context, data []byte, contentType, coverType string) (*CoverImage, error) {
	if coverType == "" {
		coverType = "default"
	}
	q := url.Values{"autoconvert": {"true"}, "coverType": {coverType}}
	var out struct {
		CoverImage CoverImage `json:"coverImage"`
	}
	err := c.do(ctx, request{method: http.MethodPost, path: "/media/coverImage/user/me/upload", query: q, body: data, contentType: contentType, retry: true}, &out)
	if err != nil {
		return nil, err
	}
	if out.CoverImage.MediaURL == "" {
		return nil, fmt.Errorf("cover upload returned no mediaUrl")
	}
	return &out.CoverImage, nil
}

// DisplayIcon is a user or public display icon.
type DisplayIcon struct {
	DisplayIconID string          `json:"displayIconId"`
	MediaID       string          `json:"mediaId"`
	UserID        string          `json:"userId"`
	Title         string          `json:"title"`
	URL           json.RawMessage `json:"url"` // a string, or {} for an already-existing icon
	Public        bool            `json:"public"`
	New           bool            `json:"new"`
	PublicTags    []string        `json:"publicTags"`
	CreatedAt     string          `json:"createdAt"`
}

// URLString returns the icon URL if it is a string.
func (d DisplayIcon) URLString() string {
	var s string
	if json.Unmarshal(d.URL, &s) == nil {
		return s
	}
	return ""
}

// UploadDisplayIcon uploads a 16x16 icon (raw bytes, auto-converted).
func (c *Client) UploadDisplayIcon(ctx context.Context, data []byte, contentType, filename string) (*DisplayIcon, error) {
	q := url.Values{"autoConvert": {"true"}}
	if filename != "" {
		q.Set("filename", filename)
	}
	var out struct {
		DisplayIcon DisplayIcon `json:"displayIcon"`
	}
	err := c.do(ctx, request{method: http.MethodPost, path: "/media/displayIcons/user/me/upload", query: q, body: data, contentType: contentType, retry: true}, &out)
	if err != nil {
		return nil, err
	}
	if out.DisplayIcon.MediaID == "" {
		return nil, fmt.Errorf("icon upload returned no mediaId")
	}
	return &out.DisplayIcon, nil
}

// ListPublicIcons lists Yoto's public display icons.
func (c *Client) ListPublicIcons(ctx context.Context) ([]DisplayIcon, error) {
	var out struct {
		DisplayIcons []DisplayIcon `json:"displayIcons"`
	}
	if err := c.do(ctx, request{method: http.MethodGet, path: "/media/displayIcons/user/yoto", retry: true}, &out); err != nil {
		return nil, err
	}
	return out.DisplayIcons, nil
}
