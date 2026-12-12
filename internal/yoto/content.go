package yoto

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// Card is a raw card document. It is kept as a generic map so that updates
// can round-trip fields the provider does not manage (editSettings,
// shareLimit, slug, category, ...).
type Card map[string]any

// CardID returns the card's id.
func (c Card) CardID() string { s, _ := c["cardId"].(string); return s }

// GetContent fetches a card. playable is never requested, so track URLs are
// returned as stored rather than as signed playback URLs.
func (c *Client) GetContent(ctx context.Context, cardID string) (Card, error) {
	var out struct {
		Card Card `json:"card"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/content/" + url.PathEscape(cardID), retry: true}, &out)
	if err != nil {
		return nil, err
	}
	return out.Card, nil
}

// PostContent creates (no cardId) or updates (with cardId) a card.
func (c *Client) PostContent(ctx context.Context, card Card) (Card, error) {
	body, err := json.Marshal(card)
	if err != nil {
		return nil, err
	}
	var out struct {
		Card Card `json:"card"`
	}
	// Not retried: a create is not idempotent.
	err = c.do(ctx, request{method: http.MethodPost, path: "/content", body: body, contentType: "application/json"}, &out)
	if err != nil {
		return nil, err
	}
	return out.Card, nil
}

// DeleteContent deletes a MYO card.
func (c *Client) DeleteContent(ctx context.Context, cardID string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/content/" + url.PathEscape(cardID), retry: true}, nil)
}

// CardSummary is an entry from GET /content/mine.
type CardSummary struct {
	CardID    string `json:"cardId"`
	Title     string `json:"title"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Deleted   bool   `json:"deleted"`
	Metadata  struct {
		Description string `json:"description"`
		Category    string `json:"category"`
		Cover       struct {
			ImageL string `json:"imageL"`
		} `json:"cover"`
		Media struct {
			Duration float64 `json:"duration"`
			FileSize float64 `json:"fileSize"`
		} `json:"media"`
	} `json:"metadata"`
}

// ListMyContent lists the user's MYO cards.
func (c *Client) ListMyContent(ctx context.Context) ([]CardSummary, error) {
	var out struct {
		Cards []CardSummary `json:"cards"`
	}
	if err := c.do(ctx, request{method: http.MethodGet, path: "/content/mine", retry: true}, &out); err != nil {
		return nil, err
	}
	return out.Cards, nil
}
