// Package fingerprint 生成每号独立的浏览器档案与放行凭据。
//
// 载荷格式： "gAAAAAB" + base64(明文数组 ^ seed) + "~S"，seed 为单字节。
// 工作量证明：对 seed+answer 做 FNV-1a 32 再混合，取 hex 前缀与难度串字典序比较。
package fingerprint

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	sdkPath             = "/sentinel/20260810913b/sdk.js"
	sdkBase             = "https://sentinel.openai.com"
	prefix              = "gAAAAAB"
	suffix              = "~S"
	maxTries            = 500000
	chromeUATemplate    = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.%d.%d Safari/537.36"
	chromeWinUATemplate = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.%d.%d Safari/537.36"
	safariMacUA         = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.6 Safari/605.1.15"
)

// SDKURL 是档案里上报的脚本地址。
var SDKURL = sdkBase + sdkPath

// Profile 是一套指纹。全部值现场随机，账号之间不同源。
type Profile struct {
	Width      int
	Height     int
	UA         string
	Lang       string
	Languages  string
	Webdriver  int
	ScreenName string
	GlobalName string
	EventName  string
	TimeOrigin float64
	NowBase    float64
	FirstReq   float64
	DeviceID   string
	TZOffset   string
	TZName     string
	TLSProfile string // chrome_146 / chrome_150 / chrome_152 / safari_16_0
	IsSafari   bool
	Flags      map[string]int
}

type screenSize struct {
	W, H int
}

type tzSpec struct {
	Offset string
	Name   string
}

type localeSpec struct {
	Languages string
	Zones     []tzSpec
}

var (
	// 真实 macOS（MacBook Air / Pro / Studio Display）逻辑分辨率成对组合
	macScreens = []screenSize{
		{1440, 900},
		{1470, 956},
		{1512, 982},
		{1680, 1050},
		{1728, 1117},
		{1920, 1080},
		{2560, 1440},
	}
	// 按代理出口国家对齐语言与真实成对时区，避免出现国家/语言/时区自相矛盾
	regionLocales = map[string]localeSpec{
		"US": {Languages: "en-US,en;q=0.9", Zones: []tzSpec{{"GMT-0500", "Eastern Standard Time"}, {"GMT-0600", "Central Standard Time"}, {"GMT-0800", "Pacific Standard Time"}}},
		"CA": {Languages: "en-CA,en;q=0.9,fr-CA;q=0.8", Zones: []tzSpec{{"GMT-0500", "Eastern Standard Time"}, {"GMT-0800", "Pacific Standard Time"}}},
		"GB": {Languages: "en-GB,en;q=0.9", Zones: []tzSpec{{"GMT+0000", "Greenwich Mean Time"}}},
		"JP": {Languages: "ja-JP,ja;q=0.9,en-US;q=0.8,en;q=0.7", Zones: []tzSpec{{"GMT+0900", "Japan Standard Time"}}},
		"BR": {Languages: "pt-BR,pt;q=0.9,en-US;q=0.8,en;q=0.7", Zones: []tzSpec{{"GMT-0300", "Brasilia Standard Time"}}},
		"DE": {Languages: "de-DE,de;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0100", "Central European Standard Time"}}},
		"FR": {Languages: "fr-FR,fr;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0100", "Central European Standard Time"}}},
		"NL": {Languages: "nl-NL,nl;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0100", "Central European Standard Time"}}},
		"ES": {Languages: "es-ES,es;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0100", "Central European Standard Time"}}},
		"IT": {Languages: "it-IT,it;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0100", "Central European Standard Time"}}},
		"AU": {Languages: "en-AU,en;q=0.9", Zones: []tzSpec{{"GMT+1000", "Australian Eastern Standard Time"}}},
		"SG": {Languages: "en-SG,en;q=0.9,zh-CN;q=0.8", Zones: []tzSpec{{"GMT+0800", "Singapore Standard Time"}}},
		"HK": {Languages: "zh-HK,zh;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0800", "Hong Kong Standard Time"}}},
		"TW": {Languages: "zh-TW,zh;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0800", "Taipei Standard Time"}}},
		"KR": {Languages: "ko-KR,ko;q=0.9,en-US;q=0.8,en;q=0.7", Zones: []tzSpec{{"GMT+0900", "Korean Standard Time"}}},
		"IN": {Languages: "en-IN,en;q=0.9", Zones: []tzSpec{{"GMT+0530", "India Standard Time"}}},
		"VN": {Languages: "vi-VN,vi;q=0.9,en-US;q=0.8,en;q=0.7", Zones: []tzSpec{{"GMT+0700", "Indochina Time"}}},
		"PH": {Languages: "en-PH,en;q=0.9,tl-PH;q=0.8", Zones: []tzSpec{{"GMT+0800", "Philippine Standard Time"}}},
		"MX": {Languages: "es-MX,es;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT-0600", "Central Standard Time"}}},
		"AR": {Languages: "es-AR,es;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT-0300", "Argentina Standard Time"}}},
		"TR": {Languages: "tr-TR,tr;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0300", "Turkey Time"}}},
		"PL": {Languages: "pl-PL,pl;q=0.9,en;q=0.8", Zones: []tzSpec{{"GMT+0100", "Central European Standard Time"}}},
	}
	defaultLocales = []localeSpec{
		{Languages: "en-US,en;q=0.9", Zones: []tzSpec{{"GMT-0500", "Eastern Standard Time"}, {"GMT-0800", "Pacific Standard Time"}}},
		{Languages: "en-GB,en;q=0.9", Zones: []tzSpec{{"GMT+0000", "Greenwich Mean Time"}}},
		{Languages: "en-CA,en;q=0.9,fr-CA;q=0.8", Zones: []tzSpec{{"GMT-0500", "Eastern Standard Time"}}},
		{Languages: "en-AU,en;q=0.9", Zones: []tzSpec{{"GMT+1000", "Australian Eastern Standard Time"}}},
	}
	screenNames = []string{"availWidth", "availTop", "devicePixelRatio", "colorDepth"}
	globalNames = []string{"location", "onLine", "name", "status"}
	eventNames  = []string{"resizeTo", "online", "offline", "orientationchange"}
)

// New 造一套随机 macOS Chrome 指纹。
func New() Profile {
	return NewForRegion("")
}

// NewForRegion 按出口地区代码（如 BR / JP / US）造一套语言与时区对齐的 macOS Chrome_133 指纹。
func NewForRegion(region string) Profile {
	sz := pick(macScreens)
	cc := strings.ToUpper(strings.TrimSpace(region))
	loc, ok := regionLocales[cc]
	if !ok {
		loc = pick(defaultLocales)
	}
	tz := pick(loc.Zones)

	p := Profile{
		Width:      sz.W,
		Height:     sz.H,
		Languages:  loc.Languages,
		Webdriver:  pick([]int{4, 6, 8}),
		ScreenName: pick(screenNames),
		GlobalName: pick(globalNames),
		EventName:  pick(eventNames),
		TimeOrigin: round(randFloat(2000, 60000)),
		NowBase:    round(randFloat(10000, 40000)),
		FirstReq:   round(float64(time.Now().UnixMilli()) + randFloat(0, 500)),
		DeviceID:   uuid(),
		TZOffset:   tz.Offset,
		TZName:     tz.Name,
		Flags: map[string]int{
			"ai":             1,
			"cache":          1,
			"dataBuild":      pick([]int{0, 1}),
			"solana":         pick([]int{0, 1}),
			"installTrigger": 0,
		},
	}
	p.Lang = strings.Split(strings.Split(p.Languages, ",")[0], ";")[0]

	// 85% 桌面 Chrome 最新版本池（157 / 158 / 159，macOS 与 Windows 混跑）+ 15% macOS Safari 16 轮换，
	// 确保底层 TLS 模板、User-Agent 与 sec-ch-ua / sec-ch-ua-platform 严格对齐。
	type browserSpec struct {
		profile string
		major   int
		build   int
		safari  bool
		win     bool
	}
	pool := []browserSpec{
		{profile: "chrome_152", major: 157, build: 8290, win: false},
		{profile: "chrome_152", major: 158, build: 8340, win: true},
		{profile: "chrome_152", major: 159, build: 8410, win: false},
		{profile: "chrome_152", major: 159, build: 8410, win: true},
		{profile: "chrome_152", major: 159, build: 8410, win: true},
		{profile: "safari_16_0", safari: true},
	}
	br := pick(pool)
	p.TLSProfile = br.profile
	p.IsSafari = br.safari
	if br.safari {
		p.UA = safariMacUA
	} else if br.win {
		p.UA = fmt.Sprintf(chromeWinUATemplate, br.major, br.build, 40+randInt(140))
	} else {
		p.UA = fmt.Sprintf(chromeUATemplate, br.major, br.build, 40+randInt(140))
	}
	return p
}

// Arr 产出上报数组，下标含义与上游一致。第 3 位留 0，由 Solve 回填。
func (p Profile) Arr() []any {
	return []any{
		fmt.Sprintf("%d%d", p.Width, p.Height),
		p.dateString(),
		p.TimeOrigin,
		0,
		p.UA,
		SDKURL,
		nil,
		p.Lang,
		p.Languages,
		p.Webdriver,
		p.ScreenName,
		p.GlobalName,
		p.EventName,
		round(p.NowBase + randFloat(0.1, 50)),
		p.DeviceID,
		"",
		24,
		p.FirstReq,
		p.Flags["ai"],
		p.Flags["cache"],
		p.Flags["dataBuild"],
		p.Flags["solana"],
		p.Flags["installTrigger"],
		0,
		0,
	}
}

// Marshal 将固定设备指纹序列化为 JSON 以便按账号落库（终身 1 号 1 设备）。
func (p Profile) Marshal() string {
	b, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// Parse 还原账号持久化保存的固定设备指纹，并刷新本次打开页面的瞬时时间戳。
func Parse(raw string) (Profile, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Profile{}, false
	}
	var p Profile
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return Profile{}, false
	}
	if p.DeviceID == "" || p.UA == "" || p.Width <= 0 || p.Height <= 0 {
		return Profile{}, false
	}
	if p.Flags == nil {
		p.Flags = map[string]int{"ai": 1, "cache": 1, "dataBuild": 1, "solana": 0, "installTrigger": 0}
	}
	if p.TLSProfile == "" {
		if p.IsSafari {
			p.TLSProfile = "safari_16_0"
		} else {
			p.TLSProfile = "chrome_150"
		}
	}
	// 保持设备身份完全不变，仅刷新本次打开标签页的时间戳
	p.TimeOrigin = round(randFloat(2000, 60000))
	p.NowBase = round(randFloat(10000, 40000))
	p.FirstReq = round(float64(time.Now().UnixMilli()) + randFloat(0, 500))
	return p, true
}

// Headers 给出与该档案匹配的请求头（真实 Safari 不发 sec-ch-ua 头，Chrome 严格对齐版本号）。
func (p Profile) Headers() map[string]string {
	if p.IsSafari {
		return map[string]string{
			"User-Agent":      p.UA,
			"Accept-Language": p.Languages,
		}
	}
	chrome := "159"
	if i := strings.Index(p.UA, "Chrome/"); i >= 0 {
		rest := p.UA[i+len("Chrome/"):]
		if j := strings.Index(rest, "."); j > 0 {
			chrome = rest[:j]
		}
	}
	platform := `"macOS"`
	if strings.Contains(p.UA, "Windows NT") {
		platform = `"Windows"`
	}
	return map[string]string{
		"User-Agent":         p.UA,
		"Accept-Language":    p.Languages,
		"sec-ch-ua":          fmt.Sprintf(`"Google Chrome";v="%s", "Not/A)Brand";v="8", "Chromium";v="%s"`, chrome, chrome),
		"sec-ch-ua-mobile":   "?0",
		"sec-ch-ua-platform": platform,
	}
}

func (p Profile) dateString() string {
	off := p.TZOffset
	name := p.TZName
	if off == "" {
		off = "GMT-0500"
	}
	if name == "" {
		name = "Eastern Standard Time"
	}
	return time.Now().Format("Mon Jan 02 2006 15:04:05 ") + off + " (" + name + ")"
}

// Solve 按难度求出满足条件的 answer，并返回回填后的数组。
func Solve(arr []any, seedStr, difficulty string) ([]any, error) {
	want := len(difficulty)
	prefixBytes := []byte(seedStr)
	for i := 0; i < maxTries; i++ {
		ans := itoa(i)
		h := fnvMurmur(append(append([]byte{}, prefixBytes...), ans...))
		if fmt.Sprintf("%08x", h)[:want] <= difficulty {
			out := make([]any, len(arr))
			copy(out, arr)
			out[3] = i
			return out, nil
		}
	}
	return nil, fmt.Errorf("工作量证明超过 %d 次仍未命中", maxTries)
}

// Encode 把数组加密成载荷。
func Encode(arr []any, seed byte) (string, error) {
	raw, err := json.Marshal(arr)
	if err != nil {
		return "", err
	}
	mixed := make([]byte, len(raw))
	for i, b := range raw {
		mixed[i] = b ^ seed
	}
	return prefix + base64.StdEncoding.EncodeToString(mixed) + suffix, nil
}

// EncodePlain 产出 t 字段用的明文数组 base64。
func EncodePlain(arr []any) (string, error) {
	raw, err := json.Marshal(arr)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// Decode 解回数组，供校验与测试。
//
// seed 是整段单字节异或，不随载荷下发，按 0-255 试到能解析为止。
func Decode(payload string) ([]any, error) {
	body := strings.TrimSuffix(strings.TrimPrefix(payload, prefix), suffix)
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("载荷为空")
	}
	try := func(seed byte) ([]any, bool) {
		out := make([]byte, len(raw))
		for i, b := range raw {
			out[i] = b ^ seed
		}
		var arr []any
		if json.Unmarshal(out, &arr) != nil || len(arr) == 0 {
			return nil, false
		}
		return arr, true
	}
	// 种子为 0 最常见，先试。
	if arr, ok := try(0); ok {
		return arr, nil
	}
	for seed := 1; seed < 256; seed++ {
		if arr, ok := try(byte(seed)); ok {
			return arr, nil
		}
	}
	return nil, fmt.Errorf("载荷无法解出数组")
}

// SeedOf 反查载荷用的种子，测试与排障用。
func SeedOf(payload string) (byte, bool) {
	body := strings.TrimSuffix(strings.TrimPrefix(payload, prefix), suffix)
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil || len(raw) == 0 {
		return 0, false
	}
	for seed := 0; seed < 256; seed++ {
		out := make([]byte, len(raw))
		for i, b := range raw {
			out[i] = b ^ byte(seed)
		}
		var arr []any
		if json.Unmarshal(out, &arr) == nil && len(arr) > 0 {
			return byte(seed), true
		}
	}
	return 0, false
}

func fnvMurmur(buf []byte) uint32 {
	e := uint32(2166136261)
	for _, b := range buf {
		e ^= uint32(b)
		e *= 16777619
	}
	e ^= e >> 16
	e *= 2246822507
	e ^= e >> 13
	e *= 3266489909
	e ^= e >> 16
	return e
}

func pick[T any](list []T) T { return list[randInt(len(list))] }

func randInt(n int) int {
	if n <= 0 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func randFloat(min, max float64) float64 {
	v, err := rand.Int(rand.Reader, big.NewInt(1<<53))
	if err != nil {
		return min
	}
	f := float64(v.Int64()) / float64(int64(1)<<53)
	return min + f*(max-min)
}

func round(v float64) float64 {
	return float64(int64(v*10000)) / 10000
}

func uuid() string {
	const hex = "0123456789abcdef"
	var b [32]byte
	for i := range b {
		b[i] = hex[randInt(16)]
	}
	b[12] = '4'
	b[16] = "89ab"[randInt(4)]
	return fmt.Sprintf("%s-%s-%s-%s-%s", b[0:8], b[8:12], b[12:16], b[16:20], b[20:32])
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	return string(b)
}
