// Package netx handles proxy strings, sid rotation and exit probing.
package netx

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/cookiejar"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

// ErrNoExit means probing never produced a usable exit.
var ErrNoExit = errors.New("no usable exit")

var probeURLs = []string{
	"https://api.ipify.org?format=json",
	"https://ifconfig.me/ip",
}

const (
	maxProbeRounds = 2
	jitterBase     = 450 * time.Millisecond
)

var (
	regionPattern = regexp.MustCompile(`([-_](?:region|country|loc|cc)[-_])([A-Za-z]{2})`)
	sidPattern    = regexp.MustCompile(`([-_](?:sid|session|sessid)[-_])([A-Za-z0-9]+)`)
	digitsOnlyRe  = regexp.MustCompile(`^[0-9]+$`)
	wsPattern     = regexp.MustCompile(`\s+`)
	ipv4Pattern   = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`)
	proxyPoolSeq  uint64
)

const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// Normalize cleans a pasted proxy string: drop every whitespace char
// (curl rejects inner spaces), fold full-width chars, and add a scheme.
func Normalize(proxy string) string {
	p := strings.TrimSpace(proxy)
	if p == "" {
		return ""
	}
	p = strings.NewReplacer(
		"：", ":", "／", "/", "＠", "@", "．", ".",
		"\u00a0", "", "\u200b", "",
	).Replace(p)
	p = wsPattern.ReplaceAllString(p, "")
	p = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, p)
	if p == "" {
		return ""
	}

	low := strings.ToLower(p)
	switch {
	case strings.HasPrefix(low, "socks5://"),
		strings.HasPrefix(low, "socks5h://"),
		strings.HasPrefix(low, "socks4://"),
		strings.HasPrefix(low, "http://"),
		strings.HasPrefix(low, "https://"):
		return p
	case strings.Contains(p, "@") && !strings.Contains(p, "://"):
		return "socks5h://" + p
	case !strings.Contains(p, "://"):
		return "http://" + p
	}
	return p
}

// SplitProxies 解析多行代理池（每行一个代理商模板，忽略空行与 # 注释）。
func SplitProxies(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if n := Normalize(s); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// PickProxy 从单行或多行代理池中轮询取出一个代理模板。
func PickProxy(raw string) string {
	list := SplitProxies(raw)
	if len(list) == 0 {
		return ""
	}
	if len(list) == 1 {
		return list[0]
	}
	idx := atomic.AddUint64(&proxyPoolSeq, 1) - 1
	return list[idx%uint64(len(list))]
}

// WithRegionList 对单行或多行代理池里的每一条代理统一改写地区段。
func WithRegionList(raw, code string) string {
	list := SplitProxies(raw)
	if len(list) == 0 {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(code), MultiRandCode) {
		code = PickMultiRegion()
	}
	for i, p := range list {
		list[i] = WithRegion(p, code)
	}
	return strings.Join(list, "\n")
}

// HostsOf 返回单行或多行代理池的主机列表（用于设置页展示）。
func HostsOf(raw string) string {
	list := SplitProxies(raw)
	if len(list) == 0 {
		return ""
	}
	hosts := make([]string, 0, len(list))
	for _, p := range list {
		if h := HostOf(p); h != "" {
			hosts = append(hosts, h)
		}
	}
	return strings.Join(hosts, ", ")
}

// WithRegion rewrites the region/country segment (e.g. -region-US, -country-us, _country-JP) in place.
//
// RandCode strips the segment so the provider picks any exit; when no segment
// exists (after a random pick, say) a country code is inserted just before
// -sid- / -session- so switching back still works. An empty or unknown code
// leaves the proxy untouched.
func WithRegion(proxy, code string) string {
	if strings.Contains(proxy, "\n") {
		return WithRegionList(proxy, code)
	}
	p := Normalize(proxy)
	if p == "" || code == "" {
		return p
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == MultiRandCode {
		code = PickMultiRegion()
	}
	if !ValidRegion(code) {
		return p
	}

	hasRegion := regionPattern.MatchString(p)
	switch {
	case code == RandCode && hasRegion:
		return regionPattern.ReplaceAllString(p, "")
	case code == RandCode:
		return p
	case hasRegion:
		return regionPattern.ReplaceAllStringFunc(p, func(m string) string {
			sub := regionPattern.FindStringSubmatch(m)
			if len(sub) < 3 {
				return m
			}
			rep := code
			// 若原代理商模板使用小写国家码（如 tnbproxy 的 -country-us），保持小写
			if sub[2] == strings.ToLower(sub[2]) {
				rep = strings.ToLower(code)
			}
			return sub[1] + rep
		})
	}

	// 没有 region 段：插到 sid / session 标记之前，保持厂商格式
	loc := sidPattern.FindStringIndex(p)
	if loc == nil {
		return p
	}
	return p[:loc[0]] + "-region-" + code + p[loc[0]:]
}

// RegionOf reads the region code out of a proxy, empty when absent.
func RegionOf(proxy string) string {
	m := regionPattern.FindStringSubmatch(proxy)
	if len(m) < 3 {
		return ""
	}
	return strings.ToUpper(m[2])
}

// Rotate 从单行或多行代理池中轮询选一条，并重写 sid / session 段为新鲜随机值（原串为纯数字则保持纯数字）。
func Rotate(proxy string) string {
	out := PickProxy(proxy)
	if out == "" {
		return ""
	}
	out = sidPattern.ReplaceAllStringFunc(out, func(m string) string {
		sub := sidPattern.FindStringSubmatch(m)
		if digitsOnlyRe.MatchString(sub[2]) {
			return sub[1] + randDigits(len(sub[2]))
		}
		return sub[1] + randToken(len(sub[2]))
	})
	if strings.HasPrefix(out, "socks5://") {
		out = "socks5h://" + strings.TrimPrefix(out, "socks5://")
	}
	return out
}

func randDigits(n int) string {
	if n <= 0 {
		n = 7
	}
	const digits = "0123456789"
	var b strings.Builder
	b.Grow(n)
	for i := 0; i < n; i++ {
		idx, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			b.WriteByte(digits[i%10])
			continue
		}
		// 首位避免 0
		d := idx.Int64()
		if i == 0 && d == 0 {
			d = 1
		}
		b.WriteByte(digits[d])
	}
	return b.String()
}

func randToken(n int) string {
	if n <= 0 {
		n = 8
	}
	var b strings.Builder
	b.Grow(n)
	for i := 0; i < n; i++ {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			b.WriteByte(alphabet[i%len(alphabet)])
			continue
		}
		b.WriteByte(alphabet[idx.Int64()])
	}
	return b.String()
}

// HostOf returns the host:port tail of a proxy, for logs.
func HostOf(proxy string) string {
	if i := strings.LastIndex(proxy, "@"); i >= 0 {
		return proxy[i+1:]
	}
	if u, err := url.Parse(proxy); err == nil {
		return u.Host
	}
	return proxy
}

// NewClient builds a fingerprinting client with a cookie jar and proxy (defaults to Chrome_150).
func NewClient(proxy string, ua string) (tls_client.HttpClient, error) {
	return NewClientWithProfile(proxy, ua, "chrome_150")
}

// NewClientWithProfile builds a fingerprinting client matched to the given TLS profile name.
func NewClientWithProfile(proxy string, ua string, profileName string) (tls_client.HttpClient, error) {
	p := PickProxy(proxy)
	jar, _ := cookiejar.New(nil)
	cp := profiles.Chrome_150
	switch strings.ToLower(strings.TrimSpace(profileName)) {
	case "chrome_146":
		cp = profiles.Chrome_146
	case "chrome_152":
		cp = profiles.Chrome_152
	case "safari_16_0":
		cp = profiles.Safari_16_0
	case "chrome_133":
		cp = profiles.Chrome_133
	}
	opts := []tls_client.HttpClientOption{
		tls_client.WithClientProfile(cp),
		tls_client.WithTimeoutSeconds(45),
		tls_client.WithRandomTLSExtensionOrder(),
		tls_client.WithCookieJar(jar),
	}
	if p != "" {
		opts = append(opts, tls_client.WithProxyUrl(p))
	}
	if ua != "" {
		opts = append(opts, tls_client.WithConnectHeaders(http.Header{"User-Agent": {ua}}))
	}
	return tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
}

// Exit is one usable exit.
type Exit struct {
	Proxy string
	IP    string
}

// Marker probes exits; functions are swappable in tests.
type Marker struct {
	Probe func(ctx context.Context, proxy string) (string, error)
	Sleep func(d time.Duration)
	Log   func(string)
}

// NewMarker wires the real network probe.
func NewMarker(log func(string)) *Marker {
	return &Marker{Probe: Probe, Sleep: time.Sleep, Log: log}
}

// isProxyQuotaOrAuthErr detects proxy-level 403/407 errors (e.g. quota exhausted / auth failed).
func isProxyQuotaOrAuthErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "non 200 code: 403") || strings.Contains(msg, "non 200 code: 407") || strings.Contains(msg, "Proxy Authentication Required")
}

// Acquire rotates sid and probes until an exit answers (supports multi-line proxy pools).
func (m *Marker) Acquire(ctx context.Context, proxy string) (Exit, error) {
	pool := SplitProxies(proxy)
	if len(pool) == 0 {
		return Exit{}, fmt.Errorf("%w: empty proxy", ErrNoExit)
	}
	deadHosts := make(map[string]bool)
	var last error
	for round := 1; round <= maxProbeRounds; round++ {
		if err := ctx.Err(); err != nil {
			return Exit{}, err
		}
		var alive []string
		for _, p := range pool {
			if !deadHosts[HostOf(p)] {
				alive = append(alive, p)
			}
		}
		if len(alive) == 0 {
			break
		}
		cand := Rotate(strings.Join(alive, "\n"))
		ip, err := m.Probe(ctx, cand)
		if err == nil && ip != "" {
			return Exit{Proxy: cand, IP: ip}, nil
		}
		last = err
		host := HostOf(cand)
		if m.Log != nil {
			m.Log(fmt.Sprintf("exit probe failed (%d/%d) %s: %v", round, maxProbeRounds, host, err))
		}
		if isProxyQuotaOrAuthErr(err) {
			// 代理商返回 403/407（额度耗尽或鉴权失败），立即熔断该节点不再重试刷流量
			deadHosts[host] = true
			if len(alive) <= 1 {
				break
			}
			continue
		}
		if m.Sleep != nil {
			m.Sleep(jitterBase * time.Duration(round))
		}
	}
	if last == nil {
		last = errors.New("probe returned nothing")
	}
	return Exit{}, fmt.Errorf("%w: %v", ErrNoExit, last)
}

// Probe hits a probe URL through the proxy and returns the reported IP.
func Probe(ctx context.Context, proxy string) (string, error) {
	c, err := NewClient(proxy, "")
	if err != nil {
		return "", err
	}
	var last error
	for _, target := range probeURLs {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			last = err
			continue
		}
		req.Header.Set("accept", "application/json, text/plain, */*")
		resp, err := c.Do(req)
		if err != nil {
			last = err
			if isProxyQuotaOrAuthErr(err) {
				return "", last
			}
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode != 200 {
			last = fmt.Errorf("probe HTTP %d", resp.StatusCode)
			continue
		}
		if ip := pickIP(raw); ip != "" {
			return ip, nil
		}
		last = errors.New("no ip in probe body")
	}
	if last == nil {
		last = errors.New("probe failed")
	}
	return "", last
}

func pickIP(raw []byte) string {
	var m struct {
		IP string `json:"ip"`
	}
	if json.Unmarshal(raw, &m) == nil && m.IP != "" {
		return m.IP
	}
	s := strings.TrimSpace(string(raw))
	if ipv4Pattern.MatchString(s) {
		return s
	}
	if strings.Contains(s, ":") && len(s) < 46 && !strings.ContainsAny(s, " \n") {
		return s
	}
	return ""
}
