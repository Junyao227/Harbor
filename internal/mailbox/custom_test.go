package mailbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseCustomList(t *testing.T) {
	raw := `
# comment line
alice@example.com----https://mail.example.com/m?f=html&e=alice@example.com:token1
bob@example.com|https://mail.example.com/m?f=json&e=bob@example.com:token2
https://mail.example.com/m?f=html&e=carol@example.com:token3
alice@example.com----https://mail.example.com/m?f=html&e=alice@example.com:dup
invalid-line-without-url
`
	entries := ParseCustomList(raw)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d: %+v", len(entries), entries)
	}
	if entries[0].Email != "alice@example.com" || !strings.Contains(entries[0].URL, "token1") {
		t.Fatalf("unexpected entry[0]: %+v", entries[0])
	}
	if entries[1].Email != "bob@example.com" {
		t.Fatalf("unexpected entry[1]: %+v", entries[1])
	}
	if entries[2].Email != "carol@example.com" {
		t.Fatalf("unexpected entry[2]: %+v", entries[2])
	}
}

func TestToJSONFeedURL(t *testing.T) {
	got := toJSONFeedURL("https://mail.example.com/m?f=html&e=user@example.com:pass")
	if !strings.Contains(got, "f=json") {
		t.Fatalf("expected f=json, got %s", got)
	}
}

func TestExtractCodeFromMessage(t *testing.T) {
	msg := customMessage{
		Subject:  "Verify your email",
		HTMLBody: `<html><head><style>.c { color: #123456; }</style></head><body><p>Your code is <b>654321</b>.</p></body></html>`,
	}
	if code := extractCodeFromMessage(msg); code != "654321" {
		t.Fatalf("expected 654321, got %q", code)
	}
}

func TestCustomSourceAcquireAndWaitCode(t *testing.T) {
	var stage int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var msgs []customMessage
		if stage == 0 {
			msgs = []customMessage{{ID: "old-1", Subject: "Old code 111111"}}
		} else {
			msgs = []customMessage{{ID: "new-2", Subject: "Your ChatGPT code is 987654"}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"messages": msgs},
		})
	}))
	defer srv.Close()

	cs := NewCustomSource([]CustomEntry{{Email: "test@example.com", URL: srv.URL + "?f=html"}})
	email, order, err := cs.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire error: %v", err)
	}
	if email != "test@example.com" || order != 1 {
		t.Fatalf("unexpected acquire: %s %d", email, order)
	}

	go func() {
		time.Sleep(200 * time.Millisecond)
		stage = 1
	}()

	code := cs.WaitCode(context.Background(), order, 6*time.Second)
	if code != "987654" {
		t.Fatalf("expected 987654, got %q", code)
	}
}
