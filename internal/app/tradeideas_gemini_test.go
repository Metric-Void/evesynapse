package app

// Gemini as the trade-ideas model: a Google AI Studio key (AIza...)
// routes the refresh to Gemini instead of Muse Wonder or Gemma, and an
// answer cut off at its token limit never replaces the stored one.

import (
	"context"
	"evesynapse/internal/app/tradeideas"
	"evesynapse/internal/ideas"
	"net/http"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

const geminiReply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"Weigh Jita depth first.","thought":true},{"text":"### Station Flips\n* **Tritanium** · Jita IV-4 — deep volume"}]},"finishReason":"STOP"}]}`

// TestTradeIdeasRefreshUsesGemini: an AIza key asks Gemini (never Meta
// or Cloudflare, though Cloudflare is also configured), stores the
// answer under Gemini's model name, and the page credits it.
func TestTradeIdeasRefreshUsesGemini(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	app.cfg.metaAIKey = "AIza-test-key"
	app.cfg.cloudflareAccountID = "abcdef0123456789abcdef0123456789"
	app.cfg.cloudflareAuthToken = "test-token-for-trade-ideas-only"
	seedTradeIdeasScanner(t, conn, q)
	stub := &cloudflareStub{reply: geminiReply}
	app.tradeIdeasHTTP = &http.Client{Transport: stub}

	if stored := tradeideas.Refresh(ctx, app); stored != 1 || stub.calls != 1 {
		t.Fatalf("refresh stored %d with %d calls, want 1 and 1", stored, stub.calls)
	}
	if host := stub.last.URL.Host; host != "generativelanguage.googleapis.com" {
		t.Fatalf("asked %q, want generativelanguage.googleapis.com", host)
	}
	if !strings.Contains(string(mustReadStub(t, stub)), `"maxOutputTokens":32000`) {
		t.Fatalf("Gemini request lacks the page token cap: %s", stub.body)
	}
	page, err := q.GetTradeIdeasPage(ctx)
	if err != nil || page.Model != ideas.GeminiModel || !strings.Contains(page.Body, "Tritanium") || strings.Contains(page.Body, "Weigh Jita") {
		t.Fatalf("page row: %+v err %v", page, err)
	}

	code, body, _ := doReq(t, app, http.MethodGet, "/market/ideas/", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /market/ideas/: status %d", code)
	}
	mustContain(t, "/market/ideas/", body, "Gemini 4 Hydrogen on the Forge spread scanner", "Station Flips")
}

// TestTradeIdeasGeminiCutOffKeepsAnswer: a due refresh whose answer
// stops at MAX_TOKENS stores nothing; the previous answer stays.
func TestTradeIdeasGeminiCutOffKeepsAnswer(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedTradeIdeasScanner(t, conn, q)
	old := time.Now().UTC().Add(-48 * time.Hour)
	if err := q.PutTradeIdeasPage(ctx, db.PutTradeIdeasPageParams{Body: "### Kept\n* **Pyerite**", AsOf: old, Model: ideas.GeminiModel}); err != nil {
		t.Fatalf("seed page answer: %v", err)
	}
	app.cfg.metaAIKey = "AIza-test-key"
	stub := &cloudflareStub{reply: `{"candidates":[{"content":{"parts":[{"text":"### Station Fl"}]},"finishReason":"MAX_TOKENS"}]}`}
	app.tradeIdeasHTTP = &http.Client{Transport: stub}

	if stored := tradeideas.Refresh(ctx, app); stored != 0 || stub.calls != 1 {
		t.Fatalf("cut-off refresh stored %d with %d calls, want 0 and 1", stored, stub.calls)
	}
	page, err := q.GetTradeIdeasPage(ctx)
	if err != nil || page.Body != "### Kept\n* **Pyerite**" {
		t.Fatalf("page row after a cut-off answer: %+v err %v, want the kept answer", page, err)
	}
}
