package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

// The types in this file are plain-Go views of a card, used to translate
// between Terraform values and the Yoto card document without dragging
// framework types into the JSON logic.

type cardSpec struct {
	Title       string
	Description *string // nil = leave as is
	CoverURL    *string // nil = leave as is; "" = remove
	Config      *configSpec
	Chapters    []chapterSpec
}

type configSpec struct {
	Autoadvance   *string // nil = leave as is
	ResumeTimeout *int64  // nil = leave as is
	Shuffle       []shuffleSpec
	ShuffleSet    bool // false = leave as is; true with empty Shuffle = remove
}

type shuffleSpec struct{ Start, End, Limit int64 }

type chapterSpec struct {
	Title  string
	Icon   string // "" = none
	Tracks []trackSpec
}

type trackSpec struct {
	Title    string
	Icon     string // "" = inherit chapter icon
	Type     string // audio | stream
	URL      string // yoto:#sha or https stream url
	Format   string
	Duration float64
	FileSize int64
	Channels string
}

// fieldsDroppedOnUpdate are top-level fields from GET that are not sent back.
var fieldsDroppedOnUpdate = []string{"_id"}

// chapterKey is the positional key used for chapters and tracks. Inserting a
// chapter renumbers every chapter after it.
func chapterKey(i int) string { return fmt.Sprintf("%02d", i+1) }

// trackUID derives a stable uid from a track's position and source, so plans
// are deterministic and unchanged tracks keep their uid across applies.
func trackUID(ch, tr int, url string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s", ch, tr, url)))
	b := h[:16]
	b[6] = (b[6] & 0x0f) | 0x50 // version 5 style
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// deepCopy clones a JSON-like value.
func deepCopy(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, vv := range t {
			m[k] = deepCopy(vv)
		}
		return m
	case yoto.Card:
		return deepCopy(map[string]any(t))
	case []any:
		s := make([]any, len(t))
		for i, vv := range t {
			s[i] = deepCopy(vv)
		}
		return s
	default:
		return v
	}
}

// copyCard returns a deep copy of a card document as a plain map.
func copyCard(c yoto.Card) map[string]any {
	m, _ := deepCopy(map[string]any(c)).(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func child(m map[string]any, key string) map[string]any {
	if c, ok := m[key].(map[string]any); ok {
		return c
	}
	c := map[string]any{}
	m[key] = c
	return c
}

// totals sums durations and sizes over all tracks.
func (s cardSpec) totals() (float64, int64) {
	var d float64
	var f int64
	for _, ch := range s.Chapters {
		for _, t := range ch.Tracks {
			d += t.Duration
			f += t.FileSize
		}
	}
	return d, f
}

// buildCard overlays the managed fields of spec onto base (the current card
// document from GET, or nil for a create) and returns the document to POST.
// Unmanaged fields in base (editSettings, shareLimit, slug, category, ...)
// are preserved. Chapters are always fully replaced.
func buildCard(base yoto.Card, cardID string, s cardSpec) yoto.Card {
	doc := map[string]any{}
	if base != nil {
		doc = copyCard(base)
		for _, k := range fieldsDroppedOnUpdate {
			delete(doc, k)
		}
	}
	if cardID != "" {
		doc["cardId"] = cardID
	}
	doc["title"] = s.Title

	meta := child(doc, "metadata")
	if s.Description != nil {
		meta["description"] = *s.Description
	}
	if s.CoverURL != nil {
		cover := child(meta, "cover")
		if *s.CoverURL == "" {
			delete(cover, "imageL")
		} else {
			cover["imageL"] = *s.CoverURL
		}
	}
	dur, size := s.totals()
	media := child(meta, "media")
	media["duration"] = dur
	media["fileSize"] = size
	media["readableFileSize"] = math.Round(float64(size)/1024/1024*10) / 10
	hasStreams := false

	content := child(doc, "content")
	if s.Config != nil {
		cfg := child(content, "config")
		if s.Config.Autoadvance != nil {
			cfg["autoadvance"] = *s.Config.Autoadvance
		}
		if s.Config.ResumeTimeout != nil {
			cfg["resumeTimeout"] = *s.Config.ResumeTimeout
		}
		if s.Config.ShuffleSet {
			if len(s.Config.Shuffle) == 0 {
				delete(cfg, "shuffle")
			} else {
				sh := make([]any, len(s.Config.Shuffle))
				for i, x := range s.Config.Shuffle {
					sh[i] = map[string]any{"start": x.Start, "end": x.End, "limit": x.Limit}
				}
				cfg["shuffle"] = sh
			}
		}
	}

	baseChapters := mapsOf(content["chapters"])
	chapterMatch := matchChapters(baseChapters, s.Chapters)
	chapters := make([]any, len(s.Chapters))
	chapterKeys := reserveKeys(baseChapters, chapterMatch)
	uids := map[string]bool{} // track uids must be unique across the card
	for i, ch := range s.Chapters {
		// Chapters are matched to the existing card by what they play (see
		// matchChapters), so per-chapter fields the provider doesn't manage
		// (ambient, availableFrom, app-assigned keys and labels, ...) stay
		// with the chapter when chapters are reordered, inserted or removed.
		chm := map[string]any{}
		from := chapterMatch[i]
		if from >= 0 {
			chm = baseChapters[from] // already a deep copy
		}
		label := fmt.Sprint(i + 1)
		// relabeled: the chapter moved and its label was the positional one,
		// so tracks that showed that label follow it.
		relabeled, oldLabel := false, ""
		if from >= 0 {
			// Keys and labels that were positional follow the new position;
			// anything else was set in the app and is kept.
			chm["key"] = keptKey(chm, from, i)
			oldLabel = fmt.Sprint(from + 1)
			if from != i && str(chm["overlayLabel"]) == oldLabel {
				chm["overlayLabel"] = label
				relabeled = true
			}
		}
		chm["key"] = chapterKeys.take(i, str(chm["key"]), chapterKey(i))
		chm["title"] = ch.Title
		setDefault(chm, "overlayLabel", label)
		setDefault(chm, "defaultTrackDisplay", nil)
		setDefault(chm, "defaultTrackAmbient", nil)
		setIcon(chm, ch.Icon)

		baseTracks := mapsOf(chm["tracks"])
		trackMatch := matchTracks(baseTracks, ch.Tracks)
		trackKeys := reserveKeys(baseTracks, trackMatch)
		var chDur float64
		var chSize int64
		tracks := make([]any, len(ch.Tracks))
		for j, t := range ch.Tracks {
			icon := t.Icon
			if icon == "" {
				icon = ch.Icon
			}
			// A track keeps its unmanaged fields only while it still plays
			// the same audio; a track with new audio starts fresh.
			tr := map[string]any{}
			if k := trackMatch[j]; k >= 0 {
				tr = baseTracks[k]
				tr["key"] = keptKey(tr, k, j)
				if relabeled && str(tr["overlayLabel"]) == oldLabel {
					tr["overlayLabel"] = str(chm["overlayLabel"])
				}
			}
			tr["key"] = trackKeys.take(j, str(tr["key"]), chapterKey(j))
			setDefault(tr, "uid", trackUID(i, j, t.URL))
			// A kept uid was derived from the track's old position, so it can
			// collide with a new track's uid; derive another one if so.
			for n := 1; uids[str(tr["uid"])]; n++ {
				tr["uid"] = trackUID(i, j, fmt.Sprintf("%s#%d", t.URL, n))
			}
			uids[str(tr["uid"])] = true
			setDefault(tr, "overlayLabel", str(chm["overlayLabel"]))
			tr["title"] = t.Title
			tr["trackUrl"] = t.URL
			tr["format"] = t.Format
			tr["type"] = t.Type
			tr["duration"] = t.Duration
			tr["fileSize"] = t.FileSize
			if t.Channels != "" {
				tr["channels"] = t.Channels
			}
			setIcon(tr, icon)
			if t.Type == "stream" {
				hasStreams = true
			}
			tracks[j] = tr
			chDur += t.Duration
			chSize += t.FileSize
		}
		chm["duration"] = chDur
		chm["fileSize"] = chSize
		chm["tracks"] = tracks
		chapters[i] = chm
	}
	content["chapters"] = chapters
	media["hasStreams"] = hasStreams
	return yoto.Card(doc)
}

// mapsOf returns the object elements of a JSON array; other elements become
// nil so indexes stay aligned.
func mapsOf(v any) []map[string]any {
	arr, _ := v.([]any)
	out := make([]map[string]any, len(arr))
	for i, x := range arr {
		out[i], _ = x.(map[string]any)
	}
	return out
}

// matchChapters pairs each wanted chapter with the existing chapter it
// continues, returning an index into base or -1 for a new chapter. Yoto
// doesn't keep a stable chapter id, so chapters are identified by what they
// play, in order of confidence: the same list of track URLs, the same first
// track URL, the same title, and finally the same position. Each existing
// chapter is used at most once, and at every step the chapter at the same
// position is preferred, so an unchanged card matches position for position.
func matchChapters(base []map[string]any, want []chapterSpec) []int {
	baseKeys := func(f func(m map[string]any) string) []string {
		out := make([]string, len(base))
		for i, m := range base {
			if m != nil {
				out[i] = f(m)
			}
		}
		return out
	}
	wantKeys := func(f func(c chapterSpec) string) []string {
		out := make([]string, len(want))
		for i, c := range want {
			out[i] = f(c)
		}
		return out
	}
	baseURLs := func(m map[string]any) []string {
		var urls []string
		for _, t := range mapsOf(m["tracks"]) {
			urls = append(urls, str(t["trackUrl"]))
		}
		return urls
	}
	wantURLs := func(c chapterSpec) []string {
		urls := make([]string, len(c.Tracks))
		for i, t := range c.Tracks {
			urls[i] = t.URL
		}
		return urls
	}
	first := func(urls []string) string {
		if len(urls) == 0 {
			return ""
		}
		return urls[0]
	}
	// The weaker keys (first track, title) are used only where they are
	// unambiguous: chapters that share an intro track or a title could
	// otherwise hand one chapter's settings to another.
	baseTitles := baseKeys(func(m map[string]any) string { return str(m["title"]) })
	wantTitles := wantKeys(func(c chapterSpec) string { return c.Title })
	passes := []matchPass{
		// Chapters with identical audio are told apart by title.
		{base: baseKeys(func(m map[string]any) string { return strings.Join(baseURLs(m), "\n") }),
			want:     wantKeys(func(c chapterSpec) string { return strings.Join(wantURLs(c), "\n") }),
			baseTies: baseTitles, wantTies: wantTitles},
		{base: baseKeys(func(m map[string]any) string { return first(baseURLs(m)) }),
			want: wantKeys(func(c chapterSpec) string { return first(wantURLs(c)) }), unique: true},
		{base: baseTitles, want: wantTitles, unique: true},
	}
	return match(len(base), len(want), passes, func(i int) bool { return base[i] != nil })
}

// matchTracks pairs each wanted track with an existing track of the chapter
// that plays the same URL (preferring the same position), or -1.
func matchTracks(base []map[string]any, want []trackSpec) []int {
	b, bt := make([]string, len(base)), make([]string, len(base))
	for i, m := range base {
		if m != nil {
			b[i], bt[i] = str(m["trackUrl"]), str(m["title"])
		}
	}
	w, wt := make([]string, len(want)), make([]string, len(want))
	for i, t := range want {
		w[i], wt[i] = t.URL, t.Title
	}
	// The same audio twice in a chapter is told apart by title.
	return match(len(base), len(want), []matchPass{{base: b, want: w, baseTies: bt, wantTies: wt}}, nil)
}

// matchPass gives one identity key per base and wanted item. With unique,
// a key that occurs more than once on either side is ignored. With ties,
// items whose tie values also agree are paired before the others, so equal
// keys are told apart (by title) before falling back to position.
type matchPass struct {
	base, want         []string
	baseTies, wantTies []string
	unique             bool
}

// match assigns each of nWant items an index in [0, nBase) or -1. In each
// pass an item is matched to an unused base item with the same non-empty
// key; items whose own position matches are paired first. With positional
// set, a final pass matches leftovers to the unused base item at the same
// position when positional(i) is true.
func match(nBase, nWant int, passes []matchPass, positional func(i int) bool) []int {
	out := make([]int, nWant)
	for i := range out {
		out[i] = -1
	}
	used := make([]bool, nBase)
	take := func(i, j int) { out[i], used[j] = j, true }
	// pair matches wanted item i to an unused base item for which eq holds,
	// the one at its own position first.
	pair := func(eq func(i, j int) bool) {
		for i := range nWant {
			if out[i] < 0 && i < nBase && !used[i] && eq(i, i) {
				take(i, i)
			}
		}
		for i := range nWant {
			for j := 0; out[i] < 0 && j < nBase; j++ {
				if !used[j] && eq(i, j) {
					take(i, j)
				}
			}
		}
	}
	for _, p := range passes {
		bk, wk := p.base, p.want
		if p.unique {
			bk, wk = dropRepeated(bk), dropRepeated(wk)
		}
		if p.baseTies != nil {
			pair(func(i, j int) bool {
				return wk[i] != "" && bk[j] == wk[i] && p.wantTies[i] != "" && p.baseTies[j] == p.wantTies[i]
			})
		}
		pair(func(i, j int) bool { return wk[i] != "" && bk[j] == wk[i] })
	}
	if positional != nil {
		for i := range nWant {
			if out[i] < 0 && i < nBase && !used[i] && positional(i) {
				take(i, i)
			}
		}
	}
	return out
}

// dropRepeated returns keys with every value that occurs more than once
// blanked out.
func dropRepeated(keys []string) []string {
	n := map[string]int{}
	for _, k := range keys {
		n[k]++
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		if n[k] == 1 {
			out[i] = k
		}
	}
	return out
}

// setDefault sets m[k] only when it is missing or empty.
func setDefault(m map[string]any, k string, v any) {
	if cur, ok := m[k]; !ok || cur == nil || cur == "" {
		m[k] = v
	}
}

// setIcon sets display.icon16x16, keeping other display fields.
func setIcon(m map[string]any, icon string) {
	d, ok := m["display"].(map[string]any)
	if !ok {
		d = map[string]any{}
		m["display"] = d
	}
	d["icon16x16"] = nullable(icon)
}

// keptKey is the key a matched chapter or track keeps when it moves from
// position from to position to: a positional key follows the new position,
// anything else was set in the app and is kept.
func keptKey(m map[string]any, from, to int) string {
	k := str(m["key"])
	if k == chapterKey(from) {
		return chapterKey(to)
	}
	return k
}

// reserveKeys returns a uniqueKeys in which every matched item's kept key is
// reserved for it, so a new item processed earlier can't take it.
func reserveKeys(base []map[string]any, matched []int) uniqueKeys {
	u := uniqueKeys{taken: map[string]bool{}, owner: map[string]int{}}
	for i, from := range matched {
		if from < 0 || base[from] == nil {
			continue
		}
		if k := keptKey(base[from], from, i); k != "" {
			if _, dup := u.owner[k]; !dup {
				u.owner[k] = i
			}
		}
	}
	return u
}

// uniqueKeys hands out chapter/track keys, keeping an existing key when it
// is not already taken and falling back to the positional one. A key in
// owner is only given to the item that owns it.
type uniqueKeys struct {
	taken map[string]bool
	owner map[string]int
}

func (u uniqueKeys) take(i int, existing, positional string) string {
	free := func(k string) bool {
		if k == "" || u.taken[k] {
			return false
		}
		o, owned := u.owner[k]
		return !owned || o == i
	}
	for _, k := range []string{existing, positional} {
		if free(k) {
			u.taken[k] = true
			return k
		}
	}
	for n := 1; ; n++ {
		k := fmt.Sprintf("%s-%d", positional, n)
		if free(k) {
			u.taken[k] = true
			return k
		}
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---------------------------------------------------------------- parsing

// remoteCard is the managed subset of a card document.
type remoteCard struct {
	Title       string
	Description string
	CoverURL    string
	Autoadvance *string
	Resume      *int64
	Shuffle     []shuffleSpec
	Chapters    []chapterSpec
	Deleted     bool
}

func str(v any) string { s, _ := v.(string); return s }

func num(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int64:
		return float64(t), true
	case int:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	}
	return 0, false
}

func channelsString(v any) string {
	if n, ok := num(v); ok {
		switch n {
		case 1:
			return "mono"
		case 2:
			return "stereo"
		}
		return fmt.Sprintf("%g", n)
	}
	return str(v)
}

func icon(display any) string {
	d, _ := display.(map[string]any)
	return str(d["icon16x16"])
}

// parseCard extracts the managed fields from a card document.
func parseCard(c yoto.Card) remoteCard {
	var r remoteCard
	r.Title = str(c["title"])
	r.Deleted, _ = c["deleted"].(bool)
	meta, _ := c["metadata"].(map[string]any)
	r.Description = str(meta["description"])
	cover, _ := meta["cover"].(map[string]any)
	r.CoverURL = str(cover["imageL"])
	content, _ := c["content"].(map[string]any)
	cfg, _ := content["config"].(map[string]any)
	if s, ok := cfg["autoadvance"].(string); ok {
		r.Autoadvance = &s
	}
	if n, ok := num(cfg["resumeTimeout"]); ok {
		i := int64(n)
		r.Resume = &i
	}
	if sh, ok := cfg["shuffle"].([]any); ok {
		for _, x := range sh {
			m, _ := x.(map[string]any)
			s, _ := num(m["start"])
			e, _ := num(m["end"])
			l, _ := num(m["limit"])
			r.Shuffle = append(r.Shuffle, shuffleSpec{int64(s), int64(e), int64(l)})
		}
	}
	chs, _ := content["chapters"].([]any)
	for _, x := range chs {
		ch, _ := x.(map[string]any)
		cs := chapterSpec{Title: str(ch["title"]), Icon: icon(ch["display"])}
		trs, _ := ch["tracks"].([]any)
		for _, y := range trs {
			t, _ := y.(map[string]any)
			d, _ := num(t["duration"])
			f, _ := num(t["fileSize"])
			typ := str(t["type"])
			if typ == "" {
				typ = "audio"
			}
			cs.Tracks = append(cs.Tracks, trackSpec{
				Title: str(t["title"]), Icon: icon(t["display"]), Type: typ, URL: str(t["trackUrl"]),
				Format: str(t["format"]), Duration: d, FileSize: int64(f), Channels: channelsString(t["channels"]),
			})
		}
		r.Chapters = append(r.Chapters, cs)
	}
	return r
}
