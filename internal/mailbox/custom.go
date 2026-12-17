package mailbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/url"
	"regexp"
	"strconv"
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

// MakeAliasEmail 为邮箱生成确定性的 + 别名（如 user@icloud.com -> user+a7c3@icloud.com）。
// 若原邮箱已包含 + 则返回空串，避免重复拼接别名。
func MakeAliasEmail(baseEmail string, idx int) string {
	at := strings.Index(baseEmail, "@")
	if at <= 0 || at >= len(baseEmail)-1 {
		return ""
	}
	local := baseEmail[:at]
	domain := baseEmail[at+1:]
	if strings.Contains(local, "+") {
		return ""
	}
	if idx < 1 {
		idx = 1
	}
	sum := sha256.Sum256([]byte(strings.ToLower(baseEmail) + "#alias#" + strconv.Itoa(idx)))
	tag := hex.EncodeToString(sum[:])[:4]
	return local + "+" + tag + "@" + domain
}

// ExpandResult 描述自定义邮箱列表经过在库过滤与别名裂变后的结果。
type ExpandResult struct {
	Expanded        []CustomEntry // 实际待开户列表（原邮箱在前，别名在后）
	KeptBase        []CustomEntry // 仍有可用槽位（原邮箱或别名未在库）的原始行
	OrigAvailable   int           // 可用原邮箱数
	AliasAvailable  int           // 可用别名邮箱数
	ExistingRemoved int           // 已在库被跳过的邮箱槽位数
}

// ExpandCustomEntries 对解析后的自定义邮箱进行在库过滤与可选别名裂变。
// aliasCount <= 0 时不裂变；aliasCount > 0 时每个原邮箱额外生成 aliasCount 个别名，共享同一取码 URL。
func ExpandCustomEntries(entries []CustomEntry, aliasCount int, existing map[string]struct{}) ExpandResult {
	if aliasCount < 0 {
		aliasCount = 0
	}
	if aliasCount > 5 {
		aliasCount = 5
	}
	var origList []CustomEntry
	var aliasList []CustomEntry
	var keptBase []CustomEntry
	existingRemoved := 0
	seenExpanded := make(map[string]struct{}, len(entries)*(1+aliasCount))

	for _, e := range entries {
		baseHasSlot := false
		origKey := strings.ToLower(e.Email)
		if _, inDB := existing[origKey]; inDB {
			existingRemoved++
		} else if _, dup := seenExpanded[origKey]; !dup {
			seenExpanded[origKey] = struct{}{}
			origList = append(origList, e)
			baseHasSlot = true
		}

		for i := 1; i <= aliasCount; i++ {
			aliasEmail := MakeAliasEmail(e.Email, i)
			if aliasEmail == "" {
				continue
			}
			aliasKey := strings.ToLower(aliasEmail)
			if _, inDB := existing[aliasKey]; inDB {
				existingRemoved++
				continue
			}
			if _, dup := seenExpanded[aliasKey]; dup {
				continue
			}
			seenExpanded[aliasKey] = struct{}{}
			aliasList = append(aliasList, CustomEntry{Email: aliasEmail, URL: e.URL})
			baseHasSlot = true
		}

		if baseHasSlot {
			keptBase = append(keptBase, e)
		}
	}

	expanded := make([]CustomEntry, 0, len(origList)+len(aliasList))
	expanded = append(expanded, origList...)
	expanded = append(expanded, aliasList...)

	return ExpandResult{
		Expanded:        expanded,
		KeptBase:        keptBase,
		OrigAvailable:   len(origList),
		AliasAvailable:  len(aliasList),
		ExistingRemoved: existingRemoved,
	}
}

type customSlot struct {
	entry    CustomEntry
	lastID   string
	lastRec  string
	released bool
}

// CustomSource 实现基于自定义邮箱列表的取号与收码源。
// 对共享同一取码 URL 的原邮箱与别名邮箱，自动保证同源串行收码，防止验证码冲突。
type CustomSource struct {
	mu      sync.Mutex
	entries []CustomEntry
	inUse   map[string]bool
	slots   map[int64]*customSlot
	nextID  int64
}

// NewCustomSource 构造自定义邮箱源。
func NewCustomSource(entries []CustomEntry) *CustomSource {
	cp := make([]CustomEntry, len(entries))
	copy(cp, entries)
	return &CustomSource{
		entries: cp,
		inUse:   make(map[string]bool),
		slots:   make(map[int64]*customSlot),
	}
}

// Acquire 从自定义列表中取出一个当前取码 URL 空闲的邮箱，并记录已有邮件 ID 避免读到旧验证码。
func (cs *CustomSource) Acquire(ctx context.Context) (string, int64, error) {
	var entry CustomEntry
	var oid int64
	var slot *customSlot

	for {
		cs.mu.Lock()
		if len(cs.entries) == 0 {
			cs.mu.Unlock()
			return "", 0, errors.New("自定义邮箱列表已全部取完")
		}
		pickIdx := -1
		for i, cand := range cs.entries {
			if !cs.inUse[cand.URL] {
				pickIdx = i
				break
			}
		}
		if pickIdx >= 0 {
			entry = cs.entries[pickIdx]
			cs.entries = append(cs.entries[:pickIdx], cs.entries[pickIdx+1:]...)
			cs.inUse[entry.URL] = true
			cs.nextID++
			oid = cs.nextID
			slot = &customSlot{entry: entry}
			cs.slots[oid] = slot
			cs.mu.Unlock()
			break
		}
		cs.mu.Unlock()

		// 剩余邮箱的取码通道均被同源邮箱占用，等待释放后再取
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}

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

func (cs *CustomSource) release(order int64) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if slot := cs.slots[order]; slot != nil && !slot.released {
		slot.released = true
		delete(cs.inUse, slot.entry.URL)
	}
}

// Done / Cancel 释放同源邮箱占用锁；MarkNext 满足 CreditSource 接口。
func (cs *CustomSource) Done(ctx context.Context, order int64)     { cs.release(order) }
func (cs *CustomSource) Cancel(ctx context.Context, order int64)   { cs.release(order) }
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
