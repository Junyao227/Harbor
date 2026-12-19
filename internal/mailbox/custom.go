package mailbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	entry     CustomEntry
	proxy     string
	seenKeys  map[string]struct{}
	seenCodes map[string]struct{}
	released  bool
}

func msgKey(m customMessage) string {
	if m.ID != "" {
		return "id:" + m.ID
	}
	return "rec:" + m.ReceivedAt + "|sub:" + m.Subject + "|code:" + extractCodeFromMessage(m)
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

// SetProxy 为指定订单绑定账号自己的独立代理（实现一号一 IP 访问自定义邮箱 API）。
func (cs *CustomSource) SetProxy(order int64, proxy string) {
	cs.mu.Lock()
	if slot := cs.slots[order]; slot != nil {
		slot.proxy = proxy
	}
	cs.mu.Unlock()
}

// Acquire 从自定义列表中取出一个当前取码 URL 空闲的邮箱，并记录已有邮件指纹避免读到旧验证码。
func (cs *CustomSource) Acquire(ctx context.Context) (string, int64, error) {
	return cs.AcquireWithProxy(ctx, "")
}

// AcquireWithProxy 取出一个自定义邮箱，并绑定账号独立代理用于收件箱快照与后续轮询（一号一 IP）。
func (cs *CustomSource) AcquireWithProxy(ctx context.Context, proxy string) (string, int64, error) {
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
			slot = &customSlot{
				entry:     entry,
				proxy:     proxy,
				seenKeys:  make(map[string]struct{}),
				seenCodes: make(map[string]struct{}),
			}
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

	// 开始前先校验邮箱 API 链接内是否已有历史验证码，记录所有已有邮件指纹与旧验证码（最多重试 2 次防瞬时波动），
	// 后续收码时若与旧验证码一致则忽略并继续等够完整超时时间。
	cs.snapshotSlot(ctx, slot)
	return entry.Email, oid, nil
}

// snapshotSlot 拉取当前邮箱 API 内容，记录所有已存在的邮件指纹与验证码，避免误用旧码。
func (cs *CustomSource) snapshotSlot(ctx context.Context, slot *customSlot) {
	if slot == nil {
		return
	}
	cs.mu.Lock()
	useProxy := slot.proxy
	rawURL := slot.entry.URL
	cs.mu.Unlock()

	for attempt := 0; attempt < 2; attempt++ {
		snapCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		msgs, err := fetchCustomMessages(snapCtx, rawURL, useProxy)
		cancel()
		if err == nil {
			if len(msgs) > 0 {
				cs.mu.Lock()
				for _, m := range msgs {
					slot.seenKeys[msgKey(m)] = struct{}{}
					if code := extractCodeFromMessage(m); code != "" {
						slot.seenCodes[code] = struct{}{}
					}
				}
				cs.mu.Unlock()
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(600 * time.Millisecond):
		}
	}
}

// WaitCode 轮询自定义邮箱 API 提取新的 6 位验证码（优先走该账号独立代理，实现一号一 IP）。
// 若收到的验证码与开始前记录的旧验证码一致，则忽略并继续等待直至新验证码到达或等满超时（2 分钟）。
func (cs *CustomSource) WaitCode(ctx context.Context, order int64, timeout time.Duration) string {
	cs.mu.Lock()
	slot := cs.slots[order]
	cs.mu.Unlock()
	if slot == nil {
		return ""
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		cs.mu.Lock()
		useProxy := slot.proxy
		cs.mu.Unlock()
		pollCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		msgs, err := fetchCustomMessages(pollCtx, slot.entry.URL, useProxy)
		cancel()
		if err == nil && len(msgs) > 0 {
			for _, m := range msgs {
				k := msgKey(m)
				code := extractCodeFromMessage(m)
				cs.mu.Lock()
				_, seenKey := slot.seenKeys[k]
				_, seenCode := slot.seenCodes[code]
				if code == "" || seenKey || seenCode {
					// 与初始旧验证码一致或已处理过，记录指纹并跳过，继续等满 2 分钟
					slot.seenKeys[k] = struct{}{}
					cs.mu.Unlock()
					continue
				}
				slot.seenKeys[k] = struct{}{}
				slot.seenCodes[code] = struct{}{}
				cs.mu.Unlock()
				return code
			}
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(4 * time.Second):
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

// Done / Cancel 释放同源邮箱占用锁；MarkNext 在写密码发新邮件前再做一次旧码快照。
func (cs *CustomSource) Done(ctx context.Context, order int64)   { cs.release(order) }
func (cs *CustomSource) Cancel(ctx context.Context, order int64) { cs.release(order) }
func (cs *CustomSource) MarkNext(ctx context.Context, order int64) {
	cs.mu.Lock()
	slot := cs.slots[order]
	cs.mu.Unlock()
	cs.snapshotSlot(ctx, slot)
}

type customMessage struct {
	ID         string `json:"id"`
	Subject    string `json:"subject"`
	Sender     string `json:"sender"`
	ReceivedAt string `json:"received_at"`
	TextBody   string `json:"text_body"`
	HTMLBody   string `json:"html_body"`
}

func fetchCustomMessages(ctx context.Context, rawURL, proxy string) ([]customMessage, error) {
	targetURL := toJSONFeedURL(rawURL)
	doFetch := func(useProxy string) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("accept", "application/json, text/html;q=0.9, */*;q=0.8")
		cl, err := netx.NewClient(useProxy, "")
		if err != nil {
			return nil, 0, err
		}
		resp, err := cl.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		return raw, resp.StatusCode, err
	}

	// 直连拉取自定义邮箱接口，避免轮询消耗付费住宅代理流量
	raw, _, err := doFetch("")
	if err != nil {
		return nil, err
	}

	return parseCustomMessages(raw), nil
}

// parseCustomMessages 兼容多种自定义邮箱取码接口返回格式：
//  1. 标准列表结构（如 api.wdmail.top: {"code":0,"data":{"messages":[...]}}）
//  2. 通用单码/对象/数组 JSON（如 gapi.mailsapi.com: {"code":200,"data":"123456"} 或 {"code":200,"data":{"code":"123456",...}}）
//  3. 等待状态 JSON（如 {"code":601,"message":"Waiting for verification code","data":null} -> 返回 nil）
//  4. 兜底 HTML / 纯文本
func parseCustomMessages(raw []byte) []customMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}

	// 1. 优先按标准 messages 数组结构解析（如 api.wdmail.top f=json）
	var env struct {
		Code int `json:"code"`
		Data struct {
			Messages []customMessage `json:"messages"`
		} `json:"data"`
		Messages []customMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &env); err == nil {
		if len(env.Data.Messages) > 0 {
			return env.Data.Messages
		}
		if len(env.Messages) > 0 {
			return env.Messages
		}
	}

	// 2. 通用 JSON 结构解析（兼容 gapi.mailsapi.com 等直接返回 data 字符串/对象/数组或顶层字段的接口）
	var generic any
	if err := json.Unmarshal(raw, &generic); err == nil {
		switch v := generic.(type) {
		case map[string]any:
			if dataVal, hasData := v["data"]; hasData && dataVal != nil {
				if msgs := extractMessagesFromAny(dataVal); len(msgs) > 0 {
					return msgs
				}
			}
			// 若 data 为空/不存在，尝试从顶层字段提取（例如 {"verification_code":"123456"}）
			if cm, ok := mapToCustomMessage(v); ok && extractCodeFromMessage(cm) != "" {
				return []customMessage{cm}
			}
			return nil
		case []any:
			return extractMessagesFromAny(v)
		case string:
			if strings.TrimSpace(v) != "" {
				return []customMessage{{TextBody: v}}
			}
			return nil
		}
		return nil
	}

	// 3. 兜底：若第三方接口直接返回 HTML/纯文本
	return []customMessage{{ID: "", HTMLBody: trimmed}}
}

func extractMessagesFromAny(val any) []customMessage {
	switch d := val.(type) {
	case string:
		if strings.TrimSpace(d) != "" {
			return []customMessage{{TextBody: d}}
		}
	case float64:
		if d > 0 {
			return []customMessage{{TextBody: fmt.Sprintf("%.0f", d)}}
		}
	case map[string]any:
		if cm, ok := mapToCustomMessage(d); ok {
			return []customMessage{cm}
		}
	case []any:
		var out []customMessage
		for _, elem := range d {
			out = append(out, extractMessagesFromAny(elem)...)
		}
		return out
	}
	return nil
}

func mapToCustomMessage(m map[string]any) (customMessage, bool) {
	strOf := func(keys ...string) string {
		for _, k := range keys {
			v, ok := m[k]
			if !ok || v == nil {
				continue
			}
			switch tv := v.(type) {
			case string:
				if s := strings.TrimSpace(tv); s != "" {
					return s
				}
			case float64:
				return fmt.Sprintf("%.0f", tv)
			}
		}
		return ""
	}

	cm := customMessage{
		ID:         strOf("id", "msg_id", "message_id"),
		Subject:    strOf("subject", "title"),
		Sender:     strOf("sender", "from"),
		ReceivedAt: strOf("received_at", "created_at", "time", "date", "timestamp"),
		HTMLBody:   strOf("html_body", "html"),
	}

	var parts []string
	// 显式验证码字段优先（注意避免把 200/601 这类接口状态码误当验证码，只收 6 位纯数字或明确字段）
	for _, k := range []string{"verification_code", "verify_code", "otp", "captcha", "code"} {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		s := ""
		switch tv := v.(type) {
		case string:
			s = strings.TrimSpace(tv)
		case float64:
			s = fmt.Sprintf("%.0f", tv)
		}
		if s == "" {
			continue
		}
		if k == "code" && len(s) != 6 {
			continue
		}
		parts = append(parts, s)
	}
	for _, k := range []string{"text_body", "text", "content", "body", "snippet", "mail_content"} {
		if s := strOf(k); s != "" {
			parts = append(parts, s)
		}
	}
	cm.TextBody = strings.Join(parts, " ")
	if cm.Subject == "" && cm.TextBody == "" && cm.HTMLBody == "" {
		return customMessage{}, false
	}
	return cm, true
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
