// Package fakeyoto is an in-memory fake of the Yoto API for tests.
//
// POST /content mimics the behaviour observed against the live API:
// a shallow top-level merge where every key that is sent replaces the stored
// one, so a "content" object missing editSettings loses them.
package fakeyoto

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Server is a fake Yoto API.
type Server struct {
	*httptest.Server
	Token string

	mu      sync.Mutex
	Cards   map[string]map[string]any
	uploads map[string]*upload
	known   map[string][]byte // hex sha256 of uploaded source -> bytes
	// SkippedPuts counts uploads short-circuited by a sha256 hint.
	SkippedPuts int
	n           int
	Calls       []string
	// PollsBeforeDone is how many transcode polls report "not ready".
	PollsBeforeDone int
	// FailNext makes the next N API calls return 500.
	FailNext int
	// FailCardGets makes the next N "GET /content/{id}" calls return 500.
	FailCardGets int
	// OmitPostUpdatedAt leaves updatedAt out of POST /content responses
	// (it is still stored).
	OmitPostUpdatedAt bool
	// TranscodeFail makes transcodes report a failed phase.
	TranscodeFail bool
	// RejectUnauthorizedOnce answers the next authorised request with 401
	// (as if the token had just expired) without processing it.
	RejectUnauthorizedOnce bool
}

type upload struct {
	data  []byte
	polls int
}

// New starts a fake server; requests must carry "Bearer <token>".
func New(token string) *Server {
	s := &Server{Token: token, Cards: map[string]map[string]any{}, uploads: map[string]*upload{}, known: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// Card returns a copy of a stored card.
func (s *Server) Card(id string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Cards[id]
	if !ok {
		return nil
	}
	b, _ := json.Marshal(c)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// Mutate edits a stored card in place (simulating changes in the Yoto app,
// which also bump updatedAt).
func (s *Server) Mutate(id string, f func(card map[string]any)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.Cards[id])
	s.Cards[id]["updatedAt"] = time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Calls = append(s.Calls, r.Method+" "+r.URL.Path)

	if strings.HasPrefix(r.URL.Path, "/upload/") && r.Method == http.MethodPut {
		id := strings.TrimPrefix(r.URL.Path, "/upload/")
		u, ok := s.uploads[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		u.data, _ = io.ReadAll(r.Body)
		sum := sha256.Sum256(u.data)
		s.known[hex.EncodeToString(sum[:])] = u.data
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.Token {
		apiErr(w, http.StatusUnauthorized, "unauthorized", "bad token")
		return
	}
	if s.RejectUnauthorizedOnce {
		s.RejectUnauthorizedOnce = false
		apiErr(w, http.StatusUnauthorized, "unauthorized", "token expired")
		return
	}
	if s.FailNext > 0 {
		s.FailNext--
		apiErr(w, http.StatusInternalServerError, "internal", "transient")
		return
	}
	p := r.URL.Path
	switch {
	case p == "/content" && r.Method == http.MethodPost:
		s.postContent(w, r)
	case p == "/content/mine" && r.Method == http.MethodGet:
		cards := []any{}
		for _, c := range s.Cards {
			if c["deleted"] == true {
				continue
			}
			summary := map[string]any{}
			for k, v := range c {
				if k != "content" {
					summary[k] = v
				}
			}
			cards = append(cards, summary)
		}
		writeJSON(w, 200, map[string]any{"cards": cards})
	case strings.HasPrefix(p, "/content/") && r.Method == http.MethodGet && s.FailCardGets > 0:
		s.FailCardGets--
		apiErr(w, http.StatusInternalServerError, "internal", "transient")
	case strings.HasPrefix(p, "/content/") && r.Method == http.MethodGet:
		// Observed live: a deleted card still GETs, with "deleted": true.
		c, ok := s.Cards[strings.TrimPrefix(p, "/content/")]
		if !ok {
			apiErr(w, 404, "not-found", "Card does not exist.")
			return
		}
		writeJSON(w, 200, map[string]any{"card": c})
	case strings.HasPrefix(p, "/content/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(p, "/content/")
		c, ok := s.Cards[id]
		if !ok || c["deleted"] == true {
			apiErr(w, 404, "not-found", "Card "+id+" does not exist.")
			return
		}
		c["deleted"] = true
		writeJSON(w, 200, map[string]any{"status": "ok"})
	case p == "/media/transcode/audio/uploadUrl":
		s.n++
		id := fmt.Sprintf("up%d", s.n)
		// Like Yoto: a sha256 hint for a file already uploaded returns no
		// upload URL; the transcode is available straight away.
		if known, ok := s.known[r.URL.Query().Get("sha256")]; ok {
			s.uploads[id] = &upload{data: known}
			s.SkippedPuts++
			writeJSON(w, 200, map[string]any{"upload": map[string]any{"uploadId": id, "uploadUrl": nil}})
			return
		}
		s.uploads[id] = &upload{}
		writeJSON(w, 200, map[string]any{"upload": map[string]any{"uploadId": id, "uploadUrl": s.URL + "/upload/" + id}})
	case strings.HasPrefix(p, "/media/upload/") && strings.HasSuffix(p, "/transcoded"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/media/upload/"), "/transcoded")
		u, ok := s.uploads[id]
		if !ok || u.data == nil {
			apiErr(w, 404, "not-found", "no upload")
			return
		}
		u.polls++
		if s.TranscodeFail {
			writeJSON(w, 200, map[string]any{"transcode": map[string]any{"uploadId": id, "progress": map[string]any{"phase": "failed"}}})
			return
		}
		if u.polls <= s.PollsBeforeDone {
			writeJSON(w, 200, map[string]any{"transcode": map[string]any{"uploadId": id}})
			return
		}
		sum := sha256.Sum256(u.data)
		writeJSON(w, 200, map[string]any{"transcode": map[string]any{
			"uploadId": id, "transcodedSha256": base64.RawURLEncoding.EncodeToString(sum[:]),
			"transcodedInfo": map[string]any{"duration": float64(len(u.data)), "fileSize": len(u.data) * 2, "channels": "stereo", "format": "opus"},
		}})
	case p == "/media/coverImage/user/me/upload" && r.Method == http.MethodPost:
		b, _ := io.ReadAll(r.Body)
		if len(b) == 0 {
			apiErr(w, 400, "bad-request", "A binary image file body or imageUrl param is required")
			return
		}
		sum := sha256.Sum256(b)
		h := hex.EncodeToString(sum[:])
		writeJSON(w, 200, map[string]any{"coverImage": map[string]any{"mediaId": h, "mediaUrl": "https://card-content.yotoplay.com/cover/" + h}})
	case p == "/media/displayIcons/user/me/upload" && r.Method == http.MethodPost:
		b, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(b)
		h := hex.EncodeToString(sum[:])[:43]
		writeJSON(w, 200, map[string]any{"displayIcon": map[string]any{"mediaId": h, "displayIconId": "di" + h[:6], "userId": "auth0|me", "url": "https://media/" + h, "new": true}})
	case p == "/media/displayIcons/user/yoto":
		writeJSON(w, 200, map[string]any{"displayIcons": []any{
			map[string]any{"mediaId": "moonMOONmoonMOONmoonMOONmoonMOONmoonMOONmoo", "title": "Moon", "url": "https://media/moon", "userId": "yoto", "public": true, "publicTags": []string{"night", "space"}},
			map[string]any{"mediaId": "starSTARstarSTARstarSTARstarSTARstarSTARsta", "title": "Star", "url": "https://media/star", "userId": "yoto", "public": true, "publicTags": []string{"space"}},
			map[string]any{"mediaId": "bookBOOKbookBOOKbookBOOKbookBOOKbookBOOKboo", "title": "Book", "url": "https://media/book", "userId": "yoto", "public": true},
		}})
	default:
		apiErr(w, 404, "not-found", "no route "+r.Method+" "+p)
	}
}

func (s *Server) postContent(w http.ResponseWriter, r *http.Request) {
	var doc map[string]any
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		apiErr(w, 400, "bad-request", err.Error())
		return
	}
	if t, _ := doc["title"].(string); t == "" {
		apiErr(w, 400, "bad-request", "title is required")
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	id, _ := doc["cardId"].(string)
	if id == "" {
		s.n++
		id = fmt.Sprintf("c%04d", s.n)
		doc["createdAt"] = now
	} else {
		old, ok := s.Cards[id]
		if !ok {
			apiErr(w, 404, "not-found", "Card "+id+" does not exist.")
			return
		}
		if old["deleted"] == true {
			apiErr(w, 400, "bad-request", "Deleted card cannot be restored")
			return
		}
		// Observed live: top-level keys that are not sent are kept, but each
		// key that is sent (e.g. the whole "content" object) is replaced.
		for k, v := range old {
			if _, sent := doc[k]; !sent {
				doc[k] = v
			}
		}
		doc["createdAt"] = old["createdAt"]
	}
	delete(doc, "_id")
	// Observed live: track uids are not stored.
	if content, ok := doc["content"].(map[string]any); ok {
		chs, _ := content["chapters"].([]any)
		for _, ch := range chs {
			chm, _ := ch.(map[string]any)
			trs, _ := chm["tracks"].([]any)
			for _, tr := range trs {
				if trm, ok := tr.(map[string]any); ok {
					delete(trm, "uid")
				}
			}
		}
	}
	doc["cardId"] = id
	doc["updatedAt"] = now
	doc["userId"] = "auth0|me"
	content, _ := doc["content"].(map[string]any)
	if content != nil {
		cfg, _ := content["config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
			content["config"] = cfg
		}
		if _, ok := cfg["resumeTimeout"]; !ok {
			cfg["resumeTimeout"] = 2592000
		}
	}
	// Normalise numbers the way a JSON round trip would.
	b, _ := json.Marshal(doc)
	var stored map[string]any
	_ = json.Unmarshal(b, &stored)
	s.Cards[id] = stored
	out := map[string]any{"_id": "mongo" + id}
	for k, v := range stored {
		out[k] = v
	}
	if s.OmitPostUpdatedAt {
		delete(out, "updatedAt")
	}
	writeJSON(w, 200, map[string]any{"card": out})
}

// MarshalCards is a debugging helper.
func (s *Server) MarshalCards() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.MarshalIndent(s.Cards, "", "  ")
	return string(b)
}

// CallsSnapshot returns the "METHOD /path" calls received so far.
func (s *Server) CallsSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.Calls...)
}
