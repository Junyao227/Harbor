package mailbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
	var stage atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var msgs []customMessage
		if stage.Load() == 0 {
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
		stage.Store(1)
	}()

	code := cs.WaitCode(context.Background(), order, 6*time.Second)
	if code != "987654" {
		t.Fatalf("expected 987654, got %q", code)
	}
}

func TestExpandCustomEntriesAndAliasSerialization(t *testing.T) {
	base := []CustomEntry{
		{Email: "alice@icloud.com", URL: "https://mail.example.com/1"},
		{Email: "bob@icloud.com", URL: "https://mail.example.com/2"},
	}
	// 1) 未在库时：2 个原邮箱 + 2 个别名 = 4 条，且原邮箱排在别名之前
	res := ExpandCustomEntries(base, 1, map[string]struct{}{})
	if len(res.Expanded) != 4 || res.OrigAvailable != 2 || res.AliasAvailable != 2 {
		t.Fatalf("unexpected expand: %+v", res)
	}
	if res.Expanded[0].Email != "alice@icloud.com" || res.Expanded[1].Email != "bob@icloud.com" {
		t.Fatalf("originals should come first: %+v", res.Expanded)
	}
	if !strings.HasPrefix(res.Expanded[2].Email, "alice+") || !strings.HasPrefix(res.Expanded[3].Email, "bob+") {
		t.Fatalf("expected aliases after originals: %+v", res.Expanded)
	}

	// 2) alice 原邮箱已在库，但 alice 别名未在库 -> 仍保留 alice 原始行供别名使用
	existing := map[string]struct{}{"alice@icloud.com": {}}
	res2 := ExpandCustomEntries(base, 1, existing)
	if len(res2.Expanded) != 3 || res2.OrigAvailable != 1 || res2.AliasAvailable != 2 || len(res2.KeptBase) != 2 {
		t.Fatalf("unexpected expand with partial existing: %+v", res2)
	}

	// 3) alice 原邮箱和别名都在库 -> 移除 alice 原始行
	existing[strings.ToLower(MakeAliasEmail("alice@icloud.com", 1))] = struct{}{}
	res3 := ExpandCustomEntries(base, 1, existing)
	if len(res3.Expanded) != 2 || len(res3.KeptBase) != 1 || res3.KeptBase[0].Email != "bob@icloud.com" {
		t.Fatalf("unexpected expand with fully used alice: %+v", res3)
	}
}

func TestParseCustomMessagesGenericFormats(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "mailsapi waiting 601",
			raw:  `{"code":601,"message":"Waiting for verification code","data":null}`,
			want: "",
		},
		{
			name: "mailsapi data string",
			raw:  `{"code":200,"message":"ok","data":"482910"}`,
			want: "482910",
		},
		{
			name: "mailsapi data object with code",
			raw:  `{"code":200,"message":"ok","data":{"code":"739104","subject":"Your ChatGPT code"}}`,
			want: "739104",
		},
		{
			name: "mailsapi data object with content",
			raw:  `{"code":200,"data":{"id":"m1","content":"Enter verification code 558899 to continue"}}`,
			want: "558899",
		},
		{
			name: "data array",
			raw:  `{"code":0,"data":[{"id":"a1","body":"Your code is 314159"}]}`,
			want: "314159",
		},
		{
			name: "top-level verification_code",
			raw:  `{"status":200,"verification_code":"246810"}`,
			want: "246810",
		},
	}
	for _, tc := range cases {
		msgs := parseCustomMessages([]byte(tc.raw))
		got := ""
		for _, m := range msgs {
			if c := extractCodeFromMessage(m); c != "" {
				got = c
				break
			}
		}
		if got != tc.want {
			t.Fatalf("%s: want %q, got %q (msgs=%+v)", tc.name, tc.want, got, msgs)
		}
	}
}

func TestCustomSourceIgnoresInitialSameCodeEvenIfIDChanges(t *testing.T) {
	var stage atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch stage.Load() {
		case 0:
			// 开始前已有旧验证码 111111
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"id": "req-0", "code": "111111"}})
		case 1:
			// 轮询时 id 变了但验证码仍是旧码 111111，必须继续等待
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"id": "req-1", "code": "111111"}})
		default:
			// 新验证码 654321 到达
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"id": "req-2", "code": "654321"}})
		}
	}))
	defer srv.Close()

	cs := NewCustomSource([]CustomEntry{{Email: "u@gmail.com", URL: srv.URL}})
	_, order, err := cs.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	stage.Store(1)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		stage.Store(2)
	}()

	code := cs.WaitCode(context.Background(), order, 8*time.Second)
	if code != "654321" {
		t.Fatalf("expected new code 654321 after ignoring old 111111, got %q", code)
	}
}
