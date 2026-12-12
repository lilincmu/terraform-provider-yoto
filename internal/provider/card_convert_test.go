package provider

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

func ptr[T any](v T) *T { return &v }

func sampleSpec() cardSpec {
	return cardSpec{
		Title:       "Bedtime",
		Description: ptr("Stories"),
		CoverURL:    ptr("https://cover"),
		Config:      &configSpec{Autoadvance: ptr("next"), ShuffleSet: true},
		Chapters: []chapterSpec{
			{Title: "One", Icon: "yoto:#moon", Tracks: []trackSpec{
				{Title: "A", Type: "audio", URL: "yoto:#aaa", Format: "opus", Duration: 60, FileSize: 1000, Channels: "stereo"},
				{Title: "B", Icon: "yoto:#star", Type: "audio", URL: "yoto:#bbb", Format: "opus", Duration: 30, FileSize: 500},
			}},
			{Title: "Radio", Tracks: []trackSpec{{Title: "Live", Type: "stream", URL: "https://radio/x.mp3", Format: "mp3"}}},
		},
	}
}

func roundTrip(t *testing.T, c yoto.Card) yoto.Card {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var out yoto.Card
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBuildCardCreate(t *testing.T) {
	doc := roundTrip(t, buildCard(nil, "", sampleSpec()))
	if _, ok := doc["cardId"]; ok {
		t.Fatal("create must not send cardId")
	}
	content := doc["content"].(map[string]any)
	chs := content["chapters"].([]any)
	ch0 := chs[0].(map[string]any)
	if ch0["key"] != "01" || ch0["overlayLabel"] != "1" || ch0["duration"].(float64) != 90 {
		t.Fatalf("chapter 0 = %v", ch0)
	}
	tr0 := ch0["tracks"].([]any)[0].(map[string]any)
	if tr0["display"].(map[string]any)["icon16x16"] != "yoto:#moon" {
		t.Fatal("track should inherit chapter icon")
	}
	tr1 := ch0["tracks"].([]any)[1].(map[string]any)
	if tr1["key"] != "02" || tr1["display"].(map[string]any)["icon16x16"] != "yoto:#star" {
		t.Fatalf("track 1 = %v", tr1)
	}
	for _, k := range []string{"key", "uid", "title", "trackUrl", "format", "type", "display", "duration", "fileSize"} {
		if _, ok := tr0[k]; !ok {
			t.Errorf("track missing required field %s", k)
		}
	}
	for _, k := range []string{"key", "title", "display", "defaultTrackDisplay", "defaultTrackAmbient", "tracks"} {
		if _, ok := ch0[k]; !ok {
			t.Errorf("chapter missing required field %s", k)
		}
	}
	meta := doc["metadata"].(map[string]any)
	media := meta["media"].(map[string]any)
	if media["duration"].(float64) != 90 || media["fileSize"].(float64) != 1500 || media["hasStreams"] != true {
		t.Fatalf("media = %v", media)
	}
	if meta["cover"].(map[string]any)["imageL"] != "https://cover" {
		t.Fatal("cover not set")
	}
}

func TestBuildCardPreservesUnmanagedFields(t *testing.T) {
	base := yoto.Card{
		"_id": "mongo", "cardId": "abcde", "title": "Old", "slug": "old", "shareLimit": 5.0,
		"metadata": map[string]any{"category": "stories", "description": "old desc", "cover": map[string]any{"imageL": "https://old"}},
		"content": map[string]any{
			"editSettings": map[string]any{"editKeys": true},
			"config":       map[string]any{"resumeTimeout": 100.0, "onlineOnly": false, "shuffle": []any{map[string]any{"start": 0.0, "end": 1.0, "limit": 1.0}}},
			"playbackType": "linear",
			"chapters":     []any{map[string]any{"key": "01", "title": "stale"}},
		},
	}
	s := sampleSpec()
	s.Description = nil // unmanaged -> keep
	s.CoverURL = ptr("")
	s.Config = &configSpec{ShuffleSet: true} // shuffle cleared, others kept
	doc := roundTrip(t, buildCard(base, "abcde", s))
	if _, ok := doc["_id"]; ok {
		t.Fatal("_id should be dropped")
	}
	if doc["slug"] != "old" || doc["shareLimit"] != 5.0 || doc["cardId"] != "abcde" || doc["title"] != "Bedtime" {
		t.Fatalf("top-level = %v", doc)
	}
	meta := doc["metadata"].(map[string]any)
	if meta["category"] != "stories" || meta["description"] != "old desc" {
		t.Fatalf("metadata = %v", meta)
	}
	if _, ok := meta["cover"].(map[string]any)["imageL"]; ok {
		t.Fatal("cover should be removed")
	}
	content := doc["content"].(map[string]any)
	if content["editSettings"].(map[string]any)["editKeys"] != true || content["playbackType"] != "linear" {
		t.Fatal("editSettings/playbackType lost")
	}
	cfg := content["config"].(map[string]any)
	if cfg["resumeTimeout"] != 100.0 || cfg["onlineOnly"] != false {
		t.Fatalf("config = %v", cfg)
	}
	if _, ok := cfg["shuffle"]; ok {
		t.Fatal("shuffle should be removed")
	}
	if len(content["chapters"].([]any)) != 2 {
		t.Fatal("chapters should be replaced")
	}
	// base must not be mutated
	if base["title"] != "Old" || base["_id"] != "mongo" {
		t.Fatal("base mutated")
	}
}

func TestTrackUIDStable(t *testing.T) {
	a := trackUID(0, 1, "yoto:#x")
	if a != trackUID(0, 1, "yoto:#x") {
		t.Fatal("not deterministic")
	}
	if a == trackUID(0, 2, "yoto:#x") || a == trackUID(0, 1, "yoto:#y") {
		t.Fatal("collision")
	}
	if len(a) != 36 {
		t.Fatalf("uid %q not uuid-shaped", a)
	}
}

func TestParseCardRoundTrip(t *testing.T) {
	doc := roundTrip(t, buildCard(nil, "", sampleSpec()))
	rc := parseCard(doc)
	if rc.Title != "Bedtime" || rc.Description != "Stories" || rc.CoverURL != "https://cover" || *rc.Autoadvance != "next" {
		t.Fatalf("parsed %+v", rc)
	}
	if len(rc.Chapters) != 2 || len(rc.Chapters[0].Tracks) != 2 {
		t.Fatalf("chapters %+v", rc.Chapters)
	}
	tr := rc.Chapters[0].Tracks[0]
	if tr.URL != "yoto:#aaa" || tr.Duration != 60 || tr.FileSize != 1000 || tr.Channels != "stereo" || tr.Icon != "yoto:#moon" {
		t.Fatalf("track %+v", tr)
	}
	st := rc.Chapters[1].Tracks[0]
	if st.Type != "stream" || st.URL != "https://radio/x.mp3" || st.Format != "mp3" {
		t.Fatalf("stream %+v", st)
	}
}

func TestChannelsNormalised(t *testing.T) {
	for in, want := range map[any]string{2.0: "stereo", 1.0: "mono", "stereo": "stereo", nil: ""} {
		if got := channelsString(in); got != want {
			t.Errorf("channelsString(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildCardMergesChaptersAndTracks(t *testing.T) {
	base := yoto.Card{"cardId": "abcde", "content": map[string]any{"chapters": []any{
		map[string]any{
			"key": "1", "title": "old", "overlayLabel": "A", "availableFrom": "2027-01-01",
			"ambient": map[string]any{"x": 1.0}, "display": map[string]any{"icon16x16": "yoto:#old", "extra": "e"},
			"defaultTrackDisplay": map[string]any{"icon16x16": "yoto:#d"},
			"tracks": []any{
				map[string]any{"key": "t1", "uid": "keep-uid", "trackUrl": "yoto:#aaa", "events": "e", "overlayLabel": "A"},
				map[string]any{"key": "t2", "uid": "gone", "trackUrl": "yoto:#changed", "events": "e"},
			},
		},
		map[string]any{"key": "01", "title": "second"}, // collides with chapter 0's positional key
	}}}
	doc := roundTrip(t, buildCard(base, "abcde", sampleSpec()))
	chs := doc["content"].(map[string]any)["chapters"].([]any)
	ch0 := chs[0].(map[string]any)
	if ch0["key"] != "1" || ch0["title"] != "One" || ch0["overlayLabel"] != "A" || ch0["availableFrom"] != "2027-01-01" || ch0["ambient"] == nil {
		t.Fatalf("chapter 0 = %v", ch0)
	}
	if d := ch0["display"].(map[string]any); d["extra"] != "e" || d["icon16x16"] != "yoto:#moon" {
		t.Fatalf("display = %v", d)
	}
	if ch0["defaultTrackDisplay"] == nil {
		t.Fatal("defaultTrackDisplay overwritten")
	}
	trs := ch0["tracks"].([]any)
	tr0 := trs[0].(map[string]any)
	if tr0["key"] != "t1" || tr0["uid"] != "keep-uid" || tr0["events"] != "e" || tr0["title"] != "A" {
		t.Fatalf("track 0 = %v", tr0)
	}
	tr1 := trs[1].(map[string]any)
	if tr1["key"] != "02" || tr1["uid"] == "gone" || tr1["events"] != nil || tr1["trackUrl"] != "yoto:#bbb" {
		t.Fatalf("track 1 (new audio) should start fresh: %v", tr1)
	}
	if k := chs[1].(map[string]any)["key"]; k != "01" {
		t.Fatalf("chapter 1 key = %v", k)
	}
}

func TestUniqueKeys(t *testing.T) {
	u := reserveKeys(nil, nil)
	if u.take(0, "01", "01") != "01" || u.take(1, "01", "02") != "02" || u.take(2, "", "02") != "02-1" {
		t.Fatal("keys not unique")
	}
}

func TestGuardUpdate(t *testing.T) {
	seen := []byte(`"2026-12-12T01:00:00Z"`)
	cases := []struct {
		name string
		seen []byte
		card yoto.Card
		ok   bool
	}{
		{"unchanged", seen, yoto.Card{"updatedAt": "2026-12-12T01:00:00Z"}, true},
		{"edited in app", seen, yoto.Card{"updatedAt": "2026-12-12T02:00:00Z"}, false},
		{"deleted", seen, yoto.Card{"updatedAt": "2026-12-12T01:00:00Z", "deleted": true}, false},
		{"no private state", nil, yoto.Card{"updatedAt": "x"}, true},
		{"server sends no updatedAt", seen, yoto.Card{}, true},
	}
	for _, c := range cases {
		if _, _, ok := guardUpdate("abcde", c.seen, c.card); ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
		}
	}
}

// appChapter is a stored chapter with app-made settings, as the Yoto app
// writes it: positional key and label, plus an ambient colour to track.
func appChapter(pos int, title, ambient string, urls ...string) map[string]any {
	label := fmt.Sprint(pos + 1)
	var tracks []any
	for j, u := range urls {
		tracks = append(tracks, map[string]any{"key": chapterKey(j), "trackUrl": u, "overlayLabel": label, "events": "ev-" + u})
	}
	return map[string]any{"key": chapterKey(pos), "title": title, "overlayLabel": label, "ambient": ambient, "tracks": tracks}
}

func audioChapter(title string, urls ...string) chapterSpec {
	c := chapterSpec{Title: title}
	for _, u := range urls {
		c.Tracks = append(c.Tracks, trackSpec{Title: u, Type: "audio", URL: u, Format: "opus"})
	}
	return c
}

// chapterSummary returns "title/ambient/key/label/track labels" per chapter.
func chapterSummary(t *testing.T, doc yoto.Card) []string {
	t.Helper()
	doc = roundTrip(t, doc)
	var out []string
	for _, x := range doc["content"].(map[string]any)["chapters"].([]any) {
		ch := x.(map[string]any)
		s := fmt.Sprintf("%s/%v/%v/%v", ch["title"], ch["ambient"], ch["key"], ch["overlayLabel"])
		for _, y := range ch["tracks"].([]any) {
			tr := y.(map[string]any)
			s += fmt.Sprintf(" [%v %v %v]", tr["key"], tr["overlayLabel"], tr["events"])
		}
		out = append(out, s)
	}
	return out
}

func TestBuildCardChapterSettingsFollowTheChapter(t *testing.T) {
	base3 := func() yoto.Card {
		return yoto.Card{"content": map[string]any{"chapters": []any{
			appChapter(0, "A", "red", "yoto:#a"),
			appChapter(1, "B", "green", "yoto:#b"),
			appChapter(2, "C", "blue", "yoto:#c1", "yoto:#c2"),
		}}}
	}
	A, B, C := audioChapter("A", "yoto:#a"), audioChapter("B", "yoto:#b"), audioChapter("C", "yoto:#c1", "yoto:#c2")
	cases := []struct {
		name string
		want []chapterSpec
		exp  []string
	}{
		{"unchanged", []chapterSpec{A, B, C}, []string{
			"A/red/01/1 [01 1 ev-yoto:#a]",
			"B/green/02/2 [01 2 ev-yoto:#b]",
			"C/blue/03/3 [01 3 ev-yoto:#c1] [02 3 ev-yoto:#c2]",
		}},
		{"reorder", []chapterSpec{C, A, B}, []string{
			"C/blue/01/1 [01 1 ev-yoto:#c1] [02 1 ev-yoto:#c2]",
			"A/red/02/2 [01 2 ev-yoto:#a]",
			"B/green/03/3 [01 3 ev-yoto:#b]",
		}},
		{"remove first", []chapterSpec{B, C}, []string{
			"B/green/01/1 [01 1 ev-yoto:#b]",
			"C/blue/02/2 [01 2 ev-yoto:#c1] [02 2 ev-yoto:#c2]",
		}},
		{"insert", []chapterSpec{A, audioChapter("New", "yoto:#n"), B, C}, []string{
			"A/red/01/1 [01 1 ev-yoto:#a]",
			"New/<nil>/02/2 [01 2 <nil>]",
			"B/green/03/3 [01 3 ev-yoto:#b]",
			"C/blue/04/4 [01 4 ev-yoto:#c1] [02 4 ev-yoto:#c2]",
		}},
		{"track added and reordered", []chapterSpec{A, B, audioChapter("C", "yoto:#c2", "yoto:#c3", "yoto:#c1")}, []string{
			"A/red/01/1 [01 1 ev-yoto:#a]",
			"B/green/02/2 [01 2 ev-yoto:#b]",
			"C/blue/03/3 [01 3 ev-yoto:#c2] [02 3 <nil>] [03 3 ev-yoto:#c1]",
		}},
		// New audio, same title: matched by title.
		{"new audio, same title", []chapterSpec{B, audioChapter("A", "yoto:#a2")}, []string{
			"B/green/01/1 [01 1 ev-yoto:#b]",
			"A/red/02/2 [01 2 <nil>]",
		}},
		// New audio and a new title: falls back to the position.
		{"new audio and title", []chapterSpec{A, audioChapter("Z", "yoto:#z"), C}, []string{
			"A/red/01/1 [01 1 ev-yoto:#a]",
			"Z/green/02/2 [01 2 <nil>]",
			"C/blue/03/3 [01 3 ev-yoto:#c1] [02 3 ev-yoto:#c2]",
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := chapterSummary(t, buildCard(base3(), "abcde", cardSpec{Title: "x", Chapters: c.want}))
			if strings.Join(got, "\n") != strings.Join(c.exp, "\n") {
				t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.exp, "\n"))
			}
		})
	}
}

// App-assigned (non-positional) keys and labels are kept when a chapter moves.
func TestBuildCardKeepsAppAssignedKeysOnReorder(t *testing.T) {
	base := yoto.Card{"content": map[string]any{"chapters": []any{
		map[string]any{"key": "intro", "title": "A", "overlayLabel": "★", "tracks": []any{map[string]any{"key": "x", "trackUrl": "yoto:#a", "overlayLabel": "★"}}},
		appChapter(1, "B", "green", "yoto:#b"),
	}}}
	got := chapterSummary(t, buildCard(base, "abcde", cardSpec{Title: "x", Chapters: []chapterSpec{
		audioChapter("B", "yoto:#b"), audioChapter("A", "yoto:#a"),
	}}))
	exp := []string{"B/green/01/1 [01 1 ev-yoto:#b]", "A/<nil>/intro/★ [x ★ <nil>]"}
	if strings.Join(got, "\n") != strings.Join(exp, "\n") {
		t.Fatalf("got %q", got)
	}
}

// Duplicate chapters (the same audio twice) keep their own positions.
func TestMatchPrefersOwnPosition(t *testing.T) {
	base := []map[string]any{appChapter(0, "Song", "red", "yoto:#s"), appChapter(1, "Song", "blue", "yoto:#s")}
	got := matchChapters(base, []chapterSpec{audioChapter("Song", "yoto:#s"), audioChapter("Song", "yoto:#s")})
	if got[0] != 0 || got[1] != 1 {
		t.Fatalf("match = %v", got)
	}
}

// An unchanged card with app-set (non-positional) labels is left alone:
// track labels are only rewritten when their chapter's label moved.
func TestBuildCardUnchangedKeepsCustomLabels(t *testing.T) {
	base := yoto.Card{"content": map[string]any{"chapters": []any{
		map[string]any{"key": "01", "title": "A", "overlayLabel": "A", "tracks": []any{
			map[string]any{"key": "01", "trackUrl": "yoto:#a1", "overlayLabel": "1"},
			map[string]any{"key": "02", "trackUrl": "yoto:#a2", "overlayLabel": "2"},
		}},
	}}}
	got := chapterSummary(t, buildCard(base, "abcde", cardSpec{Title: "x", Chapters: []chapterSpec{
		audioChapter("A", "yoto:#a1", "yoto:#a2"),
	}}))
	if exp := "A/<nil>/01/A [01 1 <nil>] [02 2 <nil>]"; got[0] != exp {
		t.Fatalf("got %q, want %q", got[0], exp)
	}
}

// Chapters that share a first track (a common intro) are not matched on it.
func TestMatchIgnoresSharedFirstTrack(t *testing.T) {
	base := []map[string]any{
		appChapter(0, "A", "red", "yoto:#intro", "yoto:#a"),
		appChapter(1, "B", "green", "yoto:#intro", "yoto:#b"),
	}
	got := matchChapters(base, []chapterSpec{
		audioChapter("X", "yoto:#intro", "yoto:#x"),
		audioChapter("A", "yoto:#intro", "yoto:#a", "yoto:#a2"),
		audioChapter("B", "yoto:#intro", "yoto:#b"),
	})
	if got[0] != -1 || got[1] != 0 || got[2] != 1 {
		t.Fatalf("match = %v, want [-1 0 1]", got)
	}
}

// A moved track keeps the uid derived from its old position; a new track at
// that old position must not get the same uid.
func TestBuildCardTrackUIDsUnique(t *testing.T) {
	base := roundTrip(t, buildCard(nil, "", cardSpec{Title: "x", Chapters: []chapterSpec{audioChapter("A", "yoto:#u")}}))
	doc := roundTrip(t, buildCard(base, "abcde", cardSpec{Title: "x", Chapters: []chapterSpec{
		audioChapter("X", "yoto:#u", "yoto:#v"), audioChapter("A", "yoto:#u"),
	}}))
	seen := map[any]bool{}
	for _, x := range doc["content"].(map[string]any)["chapters"].([]any) {
		for _, y := range x.(map[string]any)["tracks"].([]any) {
			uid := y.(map[string]any)["uid"]
			if seen[uid] {
				t.Fatalf("duplicate uid %v in %v", uid, doc["content"])
			}
			seen[uid] = true
		}
	}
}

// Reviewer repro (PR #3, finding 1): inserting a chapter that repeats the
// audio of a matched chapter where that chapter used to be.
func TestBuildCardInsertRepeatedAudioUIDsUnique(t *testing.T) {
	base := roundTrip(t, buildCard(nil, "", cardSpec{Title: "x", Chapters: []chapterSpec{audioChapter("C0", "yoto:#u", "yoto:#v")}}))
	doc := roundTrip(t, buildCard(base, "abcde", cardSpec{Title: "x", Chapters: []chapterSpec{
		audioChapter("X", "yoto:#u"), audioChapter("C0", "yoto:#u", "yoto:#v"),
	}}))
	seen := map[any]bool{}
	for _, x := range doc["content"].(map[string]any)["chapters"].([]any) {
		for _, y := range x.(map[string]any)["tracks"].([]any) {
			uid := y.(map[string]any)["uid"]
			if seen[uid] {
				t.Fatalf("duplicate uid %v", uid)
			}
			seen[uid] = true
		}
	}
}

// Reviewer repro (PR #3, finding 2): swapping two chapters that play the
// same audio keeps each chapter's settings, told apart by title.
func TestBuildCardSwapIdenticalAudio(t *testing.T) {
	base := yoto.Card{"content": map[string]any{"chapters": []any{
		appChapter(0, "A", "red", "yoto:#u"),
		appChapter(1, "B", "green", "yoto:#u"),
	}}}
	got := chapterSummary(t, buildCard(base, "abcde", cardSpec{Title: "x", Chapters: []chapterSpec{
		audioChapter("B", "yoto:#u"), audioChapter("A", "yoto:#u"),
	}}))
	exp := []string{"B/green/01/1 [01 1 ev-yoto:#u]", "A/red/02/2 [01 2 ev-yoto:#u]"}
	if strings.Join(got, "\n") != strings.Join(exp, "\n") {
		t.Fatalf("got %q, want %q", got, exp)
	}
}

// The same audio twice in one chapter: tracks are told apart by title.
func TestMatchTracksTieBreakByTitle(t *testing.T) {
	base := []map[string]any{
		{"trackUrl": "yoto:#s", "title": "Verse"},
		{"trackUrl": "yoto:#s", "title": "Chorus"},
	}
	got := matchTracks(base, []trackSpec{{Title: "Chorus", URL: "yoto:#s"}, {Title: "Verse", URL: "yoto:#s"}})
	if got[0] != 1 || got[1] != 0 {
		t.Fatalf("match = %v, want [1 0]", got)
	}
}

// Reviewer repro (PR #3, finding 3): a new chapter must not take an
// app-set key that belongs to a later matched chapter.
func TestBuildCardNewChapterDoesNotStealAppKey(t *testing.T) {
	base := yoto.Card{"content": map[string]any{"chapters": []any{
		map[string]any{"key": "02", "title": "A", "tracks": []any{map[string]any{"key": "01", "trackUrl": "yoto:#a"}}},
		map[string]any{"key": "01", "title": "B", "tracks": []any{map[string]any{"key": "01", "trackUrl": "yoto:#b"}}},
	}}}
	doc := roundTrip(t, buildCard(base, "abcde", cardSpec{Title: "x", Chapters: []chapterSpec{
		audioChapter("X", "yoto:#x"), audioChapter("A", "yoto:#a"), audioChapter("B", "yoto:#b"),
	}}))
	keys := map[string]any{}
	for _, x := range doc["content"].(map[string]any)["chapters"].([]any) {
		ch := x.(map[string]any)
		keys[ch["title"].(string)] = ch["key"]
	}
	if keys["A"] != "02" || keys["B"] != "01" || keys["X"] == "01" || keys["X"] == "02" {
		t.Fatalf("keys = %v, want A:02 B:01 and X something else", keys)
	}
}

// The same for tracks within a chapter.
func TestBuildCardNewTrackDoesNotStealAppKey(t *testing.T) {
	base := yoto.Card{"content": map[string]any{"chapters": []any{
		map[string]any{"key": "01", "title": "A", "tracks": []any{
			map[string]any{"key": "02", "trackUrl": "yoto:#p"},
			map[string]any{"key": "01", "trackUrl": "yoto:#q"},
		}},
	}}}
	doc := roundTrip(t, buildCard(base, "abcde", cardSpec{Title: "x", Chapters: []chapterSpec{
		audioChapter("A", "yoto:#new", "yoto:#p", "yoto:#q"),
	}}))
	keys := map[string]any{}
	for _, y := range doc["content"].(map[string]any)["chapters"].([]any)[0].(map[string]any)["tracks"].([]any) {
		tr := y.(map[string]any)
		keys[tr["trackUrl"].(string)] = tr["key"]
	}
	if keys["yoto:#p"] != "02" || keys["yoto:#q"] != "01" || keys["yoto:#new"] == "01" || keys["yoto:#new"] == "02" {
		t.Fatalf("keys = %v", keys)
	}
}
