package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func mockServer(t *testing.T, replies ...string) (*httptest.Server, *int32) {
	t.Helper()
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		i := int(atomic.AddInt32(&n, 1)) - 1
		if i >= len(replies) {
			i = len(replies) - 1
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": replies[i]}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func cfgFor(srv *httptest.Server) Config {
	return Config{BaseURL: srv.URL + "/v1", Model: "m", APIKey: "secret"}
}

func TestExtractJSON(t *testing.T) {
	got := extractJSON("<think>maybe [1]</think>Sure!\n```json\n[\"a\",\"b\"]\n```\nbye")
	if got != `["a","b"]` {
		t.Fatalf("got %q", got)
	}
}

func TestCleanMessage(t *testing.T) {
	cases := map[string]string{
		"1. \"feat: add thing\"": "feat: add thing",
		"- fix   spaces\n":       "fix spaces",
		"   ":                    "",
	}
	for in, want := range cases {
		if got := cleanMessage(in); got != want {
			t.Errorf("cleanMessage(%q) = %q, want %q", in, got, want)
		}
	}
	if n := len([]rune(cleanMessage(strings.Repeat("x", 500)))); n != maxMessageRunes {
		t.Errorf("long message not capped: %d", n)
	}
}

func TestGenerateMessagesDedupesAndBatches(t *testing.T) {
	// First batch has a duplicate and junk; second batch tops it up.
	srv, calls := mockServer(t,
		"```json\n[\"feat: one\", \"Feat: One\", \"2. fix: two\", \"\"]\n```",
		`["chore: three", "docs: four"]`,
	)
	msgs, err := GenerateMessages(context.Background(), cfgFor(srv), MessageRequest{Style: "conventional", Count: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[0] != "feat: one" || msgs[1] != "fix: two" {
		t.Fatalf("unexpected messages: %v", msgs)
	}
	if *calls != 2 {
		t.Fatalf("expected 2 API calls, got %d", *calls)
	}
}

func TestBadKeyIsReportedWithoutLeakingIt(t *testing.T) {
	srv, _ := mockServer(t, `["x"]`)
	cfg := cfgFor(srv)
	cfg.APIKey = "wrong-key-123"
	_, err := GenerateMessages(context.Background(), cfg, MessageRequest{Count: 1})
	if err == nil || !strings.Contains(err.Error(), "rejected the API key") {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), "wrong-key-123") {
		t.Fatal("error leaks the API key")
	}
}

func TestConfigValidate(t *testing.T) {
	if (Config{BaseURL: "https://x/v1", Model: "m"}).Validate() == nil {
		t.Error("missing key should fail for remote hosts")
	}
	if err := (Config{BaseURL: "http://localhost:11434/v1", Model: "llama3"}).Validate(); err != nil {
		t.Errorf("local provider without key should be fine: %v", err)
	}
}

func TestArtNormalisation(t *testing.T) {
	// Narrow picture gets centred, separators and symbols are tolerated.
	art, err := normalizeRows([]string{"..#..", "0,4,4,0,0", "#####", "12340", ".....", ".....", "....."})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range art.Rows {
		if len(r) != GridWeeks {
			t.Fatalf("row width %d", len(r))
		}
	}
	// width 5 -> left pad 24, so the '#' at index 2 lands in column 26
	if art.Rows[0][26] != '4' {
		t.Fatalf("picture not centred: %q", art.Rows[0])
	}
	if _, err := normalizeRows([]string{"1", "1"}); err == nil {
		t.Error("wrong row count must fail")
	}
	if _, err := normalizeRows(make([]string, 7)); err == nil {
		t.Error("blank picture must fail")
	}
}

func TestGenerateArtRetriesOnInvalidReply(t *testing.T) {
	good := make([]string, 7)
	for i := range good {
		good[i] = strings.Repeat("4", 3) + strings.Repeat("0", 50)
	}
	goodJSON, _ := json.Marshal(map[string]any{"rows": good})
	srv, calls := mockServer(t, "I cannot draw that, sorry", string(goodJSON))
	art, err := GenerateArt(context.Background(), cfgFor(srv), ArtRequest{Prompt: "a block"})
	if err != nil {
		t.Fatal(err)
	}
	if *calls != 2 {
		t.Fatalf("expected a retry, got %d calls", *calls)
	}
	if cells := art.Cells(); len(cells) != 21 || cells[0].Level != 4 {
		t.Fatalf("unexpected cells: %d", len(cells))
	}
}
