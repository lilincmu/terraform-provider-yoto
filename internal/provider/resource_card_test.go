package provider

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lilincmu/terraform-provider-yoto/internal/fakeyoto"
	"github.com/lilincmu/terraform-provider-yoto/internal/yoto"
)

// recordingPrivate is a privateSetter that remembers what was stored.
type recordingPrivate map[string][]byte

func (p recordingPrivate) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	p[key] = value
	return nil
}

func TestAssumeSavedUpdatedAt(t *testing.T) {
	doc := yoto.Card{"title": "x", "updatedAt": "old"}
	if got := assumeSaved(doc, yoto.Card{"updatedAt": "new"}); got["updatedAt"] != "new" {
		t.Fatalf("updatedAt = %v, want the POST response's", got["updatedAt"])
	}
	got := assumeSaved(doc, yoto.Card{})
	if _, ok := got["updatedAt"]; ok {
		t.Fatalf("updatedAt = %v, want it cleared (the pre-update value is stale)", got["updatedAt"])
	}
	if doc["updatedAt"] != "old" {
		t.Fatal("assumeSaved must not modify doc")
	}
}

// After a successful update whose re-read fails, and with no updatedAt in
// the POST response, the stored private updatedAt must not be the
// pre-update one: the next update without a refresh would be refused as if
// the card had changed in the app.
func TestUpdateReReadFailureDoesNotStoreStaleUpdatedAt(t *testing.T) {
	ctx := context.Background()
	fake := fakeyoto.New("tok")
	defer fake.Close()
	r := &cardResource{client: &yoto.Client{BaseURL: fake.URL, Tokens: yoto.StaticToken("tok"), MaxRetries: 1, RetryBase: time.Millisecond}}

	spec := sampleSpec()
	created, err := r.client.PostContent(ctx, buildCard(nil, "", spec))
	if err != nil {
		t.Fatal(err)
	}
	id := created.CardID()
	before, err := r.client.GetContent(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	spec.Title = "Renamed"
	fake.OmitPostUpdatedAt = true
	fake.FailCardGets = 2 // the re-read and its retry
	m := cardModel{
		CardID: types.StringValue(id), Title: types.StringValue(spec.Title),
		Description: types.StringValue(*spec.Description), CoverURL: types.StringValue(*spec.CoverURL),
		Config: types.ObjectUnknown(configTypes), Chapters: types.ListUnknown(types.ObjectType{AttrTypes: chapterTypes}),
	}
	priv := recordingPrivate{}
	var diags diag.Diagnostics
	r.postAndReconcile(ctx, buildCard(before, id, spec), &m, spec, &diags, priv, nil)
	if diags.HasError() {
		t.Fatalf("unexpected errors: %v", diags)
	}
	if diags.WarningsCount() == 0 {
		t.Fatal("expected a re-read warning")
	}
	stored, ok := priv[privateUpdatedAt]
	if !ok {
		t.Fatal("private updatedAt was not set")
	}
	// Without a fresh timestamp nothing may be stored: anything stored here
	// would be the pre-update value.
	if len(stored) != 0 {
		var ts string
		_ = json.Unmarshal(stored, &ts)
		t.Fatalf("stored updatedAt %q (pre-update: %v), want it cleared", ts, before["updatedAt"])
	}

	// The next update without a refresh (seen = stored) must be allowed.
	now := fake.Card(id)
	if summary, detail, ok := guardUpdate(id, stored, yoto.Card(now)); !ok {
		t.Fatalf("next update refused: %s: %s", summary, detail)
	}
}
