package mailbox

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	http "github.com/bogdanfinn/fhttp"

	"github.com/chixi/harbor/internal/netx"
)

// CustomEntry 表示一条自定义邮箱及其取码 API 地址。
type CustomEntry struct {
	Email string `json:"email"`
	URL   string `json:"url"`
}

var (
	styleScriptRe = regexp.MustCompile(`(?is)<(style|script)[^>]*>.*?</(style|script)>`)
	htmlTagRe     = regexp.MustCompile(`<[^>]+>`)
	wordCodeRe    = regexp.MustCompile(`\b(\d{6})\b`)
	wsRe          = regexp.MustCompile(`\s+`)
)

// ParseCustomList 解析多行自定义邮箱文本（自动去重）。
func ParseCustomList(raw string) []CustomEntry {
	entries, _, _ := ParseCustomListDetailed(raw)
	return entries
}

// ParseCustomListDetailed 解析多行自定义邮箱文本，同时统计重复行与无效行数量。
// 支持：
//   - email----https://...
//   - email|https://...  /  email,https://...  /  email https://...
//   - 仅链接 https://api.wdmail.top/m?f=html&e=email:pass（自动从 e 参数提取邮箱）
func ParseCustomListDetailed(raw string) (entries []CustomEntry, dupCount int, invalidCount int) {
	lines := strings.Split(raw, "\n")
	seen := make(map[string]struct{}, len(lines))
	out := make([]CustomEntry, 0, len(lines))
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		var email, rawURL string
		switch {
		case strings.Contains(s, "----"):
			parts := strings.SplitN(s, "----", 2)
			email = strings.TrimSpace(parts[0])
			rawURL = strings.TrimSpace(parts[1])
		case strings.Contains(s, "|"):
			parts := strings.SplitN(s, "|", 2)
			email = strings.TrimSpace(parts[0])
			rawURL = strings.TrimSpace(parts[1])
		case strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://"):
			rawURL = s
			email = extractEmailFromURL(rawURL)
		default:
			fields := strings.Fields(strings.ReplaceAll(s, ",", " "))
			if len(fields) >= 2 {
				email = strings.TrimSpace(fields[0])
				rawURL = strings.TrimSpace(fields[1])
			}
		}
		if email == "" && rawURL != "" {
			email = extractEmailFromURL(rawURL)
		}
		if email == "" || !strings.Contains(email, "@") || (!strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://")) {
			invalidCount++
			continue
		}
		key := strings.ToLower(email)
		if _, dup := seen[key]; dup {
			dupCount++
			continue
		}
		seen[key] = struct{}{}
		out = append(out, CustomEntry{Email: email, URL: rawURL})
	}
	return out, dupCount, invalidCount
}

func extractEmailFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	e := strings.TrimSpace(u.Query().Get("e"))
	if e == "" {
		e = strings.TrimSpace(u.Query().Get("email"))
	}
	if i := strings.Index(e, ":"); i > 0 {
		e = e[:i]
	}
	if strings.Contains(e, "@") {
		return e
	}
	return ""
}

// toJSONFeedURL 将类似 f=html 的链接转为 f=json 以便结构化解析。
func toJSONFeedURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	if strings.EqualFold(q.Get("f"), "html") {
		q.Set("f", "json")
		u.RawQuery = q.Encode()
		return u.String()
	}
	return rawURL
}

type customSlot struct {
	entry   CustomEntry
	lastID  string
	lastRec string
}

// CustomSource 实现基于自定义邮箱列表的取号与收码源。
type CustomSource struct {
	mu      sync.Mutex
	entries []CustomEntry
	cursor  int
	slots   map[int64]*customSlot
	nextID  int64
}

// NewCustomSource 构造自定义邮箱源。
func NewCustomSource(entries []CustomEntry) *CustomSource {
	cp := make([]CustomEntry, len(entries))
	copy(cp, entries)
	return &CustomSource{
		entries: cp,
		slots:   make(map[int64]*customSlot),
	}
}

// Acquire 从自定义列表中顺序取出一个邮箱，并记录当前已有邮件 ID 避免读到旧验证码。
func (cs *CustomSource) Acquire(ctx context.Context) (string, int64, error) {
	cs.mu.Lock()
	if cs.cursor >= len(cs.entries) {
		cs.mu.Unlock()
		return "", 0, errors.New("自定义邮箱列表已全部取完")
	}
	entry := cs.entries[cs.cursor]
	cs.cursor++
	cs.nextID++
	oid := cs.nextID
	slot := &customSlot{entry: entry}
	cs.slots[oid] = slot
	cs.mu.Unlock()

	// 记录当前最新邮件 ID，后续只接收新到达的验证码邮件。
	snapCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if msgs, err := fetchCustomMessages(snapCtx, entry.URL); err == nil && len(msgs) > 0 {
		cs.mu.Lock()
		slot.lastID = msgs[0].ID
		slot.lastRec = msgs[0].ReceivedAt
		cs.mu.Unlock()
	}
	return entry.Email, oid, nil
}

// WaitCode 轮询自定义邮箱 API 提取新的 6 位验证码。
func (cs *CustomSource) WaitCode(ctx context.Context, order int64, timeout time.Duration) string {
	cs.mu.Lock()
	slot := cs.slots[order]
	cs.mu.Unlock()
	if slot == nil {
		return ""
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		pollCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		msgs, err := fetchCustomMessages(pollCtx, slot.entry.URL)
		cancel()
		if err == nil && len(msgs) > 0 {
			cs.mu.Lock()
			prevID := slot.lastID
			prevRec := slot.lastRec
			cs.mu.Unlock()

			for _, m := range msgs {
				// 跳过取号前已经存在的旧邮件
				if prevID != "" && m.ID != "" && m.ID == prevID {
					continue
				}
				if prevID == "" && prevRec != "" && m.ReceivedAt == prevRec {
					continue
				}
				if code := extractCodeFromMessage(m); code != "" {
					cs.mu.Lock()
					if m.ID != "" {
						slot.lastID = m.ID
					}
					if m.ReceivedAt != "" {
						slot.lastRec = m.ReceivedAt
					}
					cs.mu.Unlock()
					return code
				}
			}
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(3 * time.Second):
		}
	}
	return ""
}

// Done / Cancel / MarkNext 满足 CreditSource 接口（自定义邮箱无需通知接码平台）。
func (cs *CustomSource) Done(ctx context.Context, order int64)     {}
func (cs *CustomSource) Cancel(ctx context.Context, order int64)   {}
func (cs *CustomSource) MarkNext(ctx context.Context, order int64) {}

type customMessage struct {
	ID         string `json:"id"`
	Subject    string `json:"subject"`
	Sender     string `json:"sender"`
	ReceivedAt string `json:"received_at"`
	TextBody   string `json:"text_body"`
	HTMLBody   string `json:"html_body"`
}

func fetchCustomMessages(ctx context.Context, rawURL string) ([]customMessage, error) {
	targetURL := toJSONFeedURL(rawURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("accept", "application/json, text/html;q=0.9, */*;q=0.8")
	cl, err := netx.NewClient("", "")
	if err != nil {
		return nil, err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}

	// 1. 优先按标准 JSON 结构解析（如 api.wdmail.top f=json）
	var env struct {
		Code int `json:"code"`
		Data struct {
			Messages []customMessage `json:"messages"`
		} `json:"data"`
		Messages []customMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &env); err == nil {
		if len(env.Data.Messages) > 0 {
			return env.Data.Messages, nil
		}
		if len(env.Messages) > 0 {
			return env.Messages, nil
		}
		// 合法 JSON 但暂时无邮件
		return nil, nil
	}

	// 2. 兜底：若第三方接口直接返回 HTML/纯文本
	body := string(raw)
	if strings.TrimSpace(body) == "" {
		return nil, nil
	}
	return []customMessage{{ID: "", HTMLBody: body}}, nil
}

func extractCodeFromMessage(m customMessage) string {
	// 优先从标题提取（如 "Your ChatGPT code is 123456"）
	if sub := strings.TrimSpace(m.Subject); sub != "" {
		if match := wordCodeRe.FindStringSubmatch(sub); len(match) == 2 {
			return match[1]
		}
	}
	body := m.TextBody
	if strings.TrimSpace(body) == "" {
		body = m.HTMLBody
	}
	if strings.TrimSpace(body) == "" {
		return ""
	}
	clean := styleScriptRe.ReplaceAllString(body, " ")
	clean = htmlTagRe.ReplaceAllString(clean, " ")
	clean = html.UnescapeString(clean)
	clean = wsRe.ReplaceAllString(clean, " ")
	if match := wordCodeRe.FindStringSubmatch(clean); len(match) == 2 {
		return match[1]
	}
	return ""
}
