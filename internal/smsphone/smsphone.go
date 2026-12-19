// Package smsphone 封装 smsbower 手机接码与价格/国家查询（支持服务代码 dr 及价格区间筛选）。
package smsphone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	http "github.com/bogdanfinn/fhttp"

	"github.com/chixi/harbor/internal/netx"
)

const (
	DefaultBaseURL  = "https://smsbower.page"
	DefaultService  = "dr"
	DefaultMinPrice = 0.03
	DefaultMaxPrice = 0.09
)

var (
	ErrNoNumbers = errors.New("smsbower 当前无可用号码")
	ErrBadKey    = errors.New("smsbower API Key 无效或未配置")
	smsCodeRe    = regexp.MustCompile(`\b(\d{6})\b`)
)

// Offer 表示 smsbower 上某个国家+项目的报价与库存（基于 getPricesV3 聚合区间内所有卡商）。
type Offer struct {
	CountryID      string  `json:"country_id"`
	CountryZh      string  `json:"country_zh"`
	CountryEn      string  `json:"country_en"`
	Service        string  `json:"service"`
	ServiceName    string  `json:"service_name"`
	Cost           float64 `json:"cost"`
	Count          int     `json:"count"`
	ProviderCount  int     `json:"provider_count"`
	BestProviderID string  `json:"best_provider_id"`
}

// ProviderOffer 表示某国家下单个卡商（provider_id）的实时报价与库存。
type ProviderOffer struct {
	ProviderID string  `json:"provider_id"`
	Price      float64 `json:"price"`
	Count      int     `json:"count"`
}

// Number 表示一次成功取到的虚拟手机号订单。
type Number struct {
	ActivationID string  `json:"activation_id"`
	Phone        string  `json:"phone"` // 带 + 号 E.164 格式
	CountryID    string  `json:"country_id"`
	CountryName  string  `json:"country_name"`
	ProviderID   string  `json:"provider_id"`
	Service      string  `json:"service"`
	Cost         float64 `json:"cost"`
}

// Client 是 smsbower 手机接码客户端。
type Client struct {
	Key     string
	BaseURL string

	mu          sync.Mutex
	fetchMu     sync.Mutex
	countries   map[string]countryInfo
	countriesAt time.Time
	services    map[string]string
	servicesAt  time.Time
	rawPrices   map[string][]byte
	rawPricesAt map[string]time.Time
	v3Cache     map[string]map[string][]ProviderOffer // service -> countryID -> providers
	v3CacheAt   map[string]time.Time
	rrCursor    int
	CooldownFn  func(ctx context.Context) map[string]map[string]struct{} // 返回冷却中卡商: countryID -> providerID set
	httpDo      func(ctx context.Context, rawURL string) ([]byte, error) // 测试可注入
}

type countryInfo struct {
	ID  string `json:"id"`
	Eng string `json:"eng"`
	Chn string `json:"chn"`
	Rus string `json:"rus"`
}

// New 构造 smsbower 手机接码客户端。
func New(apiKey string) *Client {
	return &Client{
		Key:     strings.TrimSpace(apiKey),
		BaseURL: DefaultBaseURL,
	}
}

func (c *Client) baseURL() string {
	if strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return DefaultBaseURL
}

func (c *Client) callStub(ctx context.Context, params map[string]string) ([]byte, error) {
	if strings.TrimSpace(c.Key) == "" {
		return nil, ErrBadKey
	}
	q := url.Values{}
	q.Set("api_key", c.Key)
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u := c.baseURL() + "/stubs/handler_api.php?" + q.Encode()
	if c.httpDo != nil {
		return c.httpDo(ctx, u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("user-agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	cl, err := netx.NewClient("", "")
	if err != nil {
		return nil, err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
}

// LoadCountries 拉取国家字典（10 分钟缓存）。
func (c *Client) LoadCountries(ctx context.Context) (map[string]countryInfo, error) {
	c.mu.Lock()
	if len(c.countries) > 0 && time.Since(c.countriesAt) < 10*time.Minute {
		cp := c.countries
		c.mu.Unlock()
		return cp, nil
	}
	c.mu.Unlock()

	raw, err := c.callStub(ctx, map[string]string{"action": "getCountries"})
	if err != nil {
		return nil, err
	}
	var m map[string]countryInfo
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("解析国家列表失败: %w", err)
	}
	c.mu.Lock()
	c.countries = m
	c.countriesAt = time.Now()
	c.mu.Unlock()
	return m, nil
}

// LoadServices 拉取服务代码字典（10 分钟缓存）。
func (c *Client) LoadServices(ctx context.Context) (map[string]string, error) {
	c.mu.Lock()
	if len(c.services) > 0 && time.Since(c.servicesAt) < 10*time.Minute {
		cp := c.services
		c.mu.Unlock()
		return cp, nil
	}
	c.mu.Unlock()

	raw, err := c.callStub(ctx, map[string]string{"action": "getServicesList"})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Status   string `json:"status"`
		Services []struct {
			Code string `json:"code"`
			Name string `json:"name"`
		} `json:"services"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("解析服务列表失败: %w", err)
	}
	out := make(map[string]string, len(resp.Services))
	for _, s := range resp.Services {
		if s.Code != "" {
			out[s.Code] = s.Name
		}
	}
	c.mu.Lock()
	c.services = out
	c.servicesAt = time.Now()
	c.mu.Unlock()
	return out, nil
}

// fetchRawPrices 拉取并缓存指定服务的原始报价 JSON（2 分钟 TTL，并发复用避免重复下载）。
func (c *Client) fetchRawPrices(ctx context.Context, service string) ([]byte, error) {
	c.mu.Lock()
	if c.rawPrices != nil {
		if at, ok := c.rawPricesAt[service]; ok && time.Since(at) < 2*time.Minute {
			if raw, ok2 := c.rawPrices[service]; ok2 && len(raw) > 0 {
				c.mu.Unlock()
				return raw, nil
			}
		}
	}
	c.mu.Unlock()

	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()

	// 二次检查，防止并发击穿
	c.mu.Lock()
	if c.rawPrices != nil {
		if at, ok := c.rawPricesAt[service]; ok && time.Since(at) < 2*time.Minute {
			if raw, ok2 := c.rawPrices[service]; ok2 && len(raw) > 0 {
				c.mu.Unlock()
				return raw, nil
			}
		}
	}
	c.mu.Unlock()

	raw, err := c.callStub(ctx, map[string]string{
		"action":  "getPricesV3",
		"service": service,
	})
	if err != nil {
		return nil, err
	}
	txt := strings.TrimSpace(string(raw))
	if strings.Contains(txt, "BAD_ACTION") {
		raw, err = c.callStub(ctx, map[string]string{
			"action":  "getPricesV2",
			"service": service,
		})
		if err != nil {
			return nil, err
		}
		txt = strings.TrimSpace(string(raw))
	}
	if strings.Contains(txt, "BAD_ACTION") {
		raw, err = c.callStub(ctx, map[string]string{
			"action":  "getPrices",
			"service": service,
		})
		if err != nil {
			return nil, err
		}
		txt = strings.TrimSpace(string(raw))
	}
	if strings.HasPrefix(txt, "BAD_KEY") {
		return nil, ErrBadKey
	}

	c.mu.Lock()
	if c.rawPrices == nil {
		c.rawPrices = make(map[string][]byte)
		c.rawPricesAt = make(map[string]time.Time)
	}
	c.rawPrices[service] = raw
	c.rawPricesAt[service] = time.Now()
	c.mu.Unlock()
	return raw, nil
}

// LoadProvidersV3 拉取指定服务（默认 dr）全部国家的卡商列表（2 分钟缓存）。
func (c *Client) LoadProvidersV3(ctx context.Context, service string) (map[string][]ProviderOffer, error) {
	if strings.TrimSpace(service) == "" {
		service = DefaultService
	}
	c.mu.Lock()
	if c.v3Cache != nil {
		if at, ok := c.v3CacheAt[service]; ok && time.Since(at) < 2*time.Minute {
			if cached, ok2 := c.v3Cache[service]; ok2 {
				c.mu.Unlock()
				return cached, nil
			}
		}
	}
	c.mu.Unlock()

	raw, err := c.fetchRawPrices(ctx, service)
	if err != nil {
		return nil, err
	}
	var rawPrices map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawPrices); err != nil {
		return nil, fmt.Errorf("解析 getPricesV3 失败: %w", err)
	}
	out := make(map[string][]ProviderOffer, len(rawPrices))
	for cid, svcMap := range rawPrices {
		entryRaw, ok := svcMap[service]
		if !ok {
			continue
		}
		var v3 map[string]struct {
			Count int     `json:"count"`
			Price float64 `json:"price"`
		}
		if json.Unmarshal(entryRaw, &v3) != nil {
			continue
		}
		list := make([]ProviderOffer, 0, len(v3))
		for pid, pinfo := range v3 {
			list = append(list, ProviderOffer{
				ProviderID: pid,
				Price:      pinfo.Price,
				Count:      pinfo.Count,
			})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Price != list[j].Price {
				return list[i].Price < list[j].Price
			}
			return list[i].Count > list[j].Count
		})
		out[cid] = list
	}
	c.mu.Lock()
	if c.v3Cache == nil {
		c.v3Cache = make(map[string]map[string][]ProviderOffer)
		c.v3CacheAt = make(map[string]time.Time)
	}
	c.v3Cache[service] = out
	c.v3CacheAt[service] = time.Now()
	c.mu.Unlock()
	return out, nil
}

// ListOffers 查询指定服务在 [minPrice, maxPrice] 价格区间内且有库存的国家列表，按价格升序、库存降序排列。
func (c *Client) ListOffers(ctx context.Context, service string, minPrice, maxPrice float64) ([]Offer, error) {
	if strings.TrimSpace(service) == "" {
		service = DefaultService
	}
	if minPrice < 0 {
		minPrice = 0
	}
	if maxPrice <= 0 {
		maxPrice = DefaultMaxPrice
	}

	raw, err := c.fetchRawPrices(ctx, service)
	if err != nil {
		return nil, err
	}
	txt := strings.TrimSpace(string(raw))

	var rawPrices map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawPrices); err != nil {
		return nil, fmt.Errorf("解析报价失败: %s", truncate(txt, 160))
	}

	countries, _ := c.LoadCountries(ctx)
	services, _ := c.LoadServices(ctx)
	svcName := services[service]
	if svcName == "" && service == "dr" {
		svcName = "OpenAI (ChatGPT)"
	}

	offers := make([]Offer, 0, 32)
	for cid, svcMap := range rawPrices {
		entryRaw, ok := svcMap[service]
		if !ok {
			continue
		}
		bestCost := -1.0
		totalCount := 0
		providerCount := 0
		bestProviderID := ""

		// 1. 优先按 getPricesV3 解析：{"2266": {"count": 13438, "price": 0.13, "provider_id": 2266}, ...}
		var v3 map[string]struct {
			Count      int             `json:"count"`
			Price      float64         `json:"price"`
			ProviderID json.RawMessage `json:"provider_id"`
		}
		if json.Unmarshal(entryRaw, &v3) == nil && len(v3) > 0 {
			matchedV3 := false
			for pid, pinfo := range v3 {
				if pinfo.Price > 0 || pinfo.Count > 0 || len(pinfo.ProviderID) > 0 {
					matchedV3 = true
				}
				if pinfo.Count <= 0 || pinfo.Price <= 0 {
					continue
				}
				if pinfo.Price+1e-9 < minPrice || pinfo.Price-1e-9 > maxPrice {
					continue
				}
				totalCount += pinfo.Count
				providerCount++
				if bestCost < 0 || pinfo.Price < bestCost {
					bestCost = pinfo.Price
					bestProviderID = pid
				}
			}
			if !matchedV3 {
				bestCost = -1.0
				totalCount = 0
			}
		}

		// 2. 兼容 getPricesV2 / getPrices
		if totalCount == 0 && bestCost < 0 {
			var v1 struct {
				Cost  *float64 `json:"cost"`
				Count int      `json:"count"`
			}
			if json.Unmarshal(entryRaw, &v1) == nil && v1.Cost != nil {
				if v1.Count > 0 && *v1.Cost+1e-9 >= minPrice && *v1.Cost-1e-9 <= maxPrice {
					bestCost = *v1.Cost
					totalCount = v1.Count
					providerCount = 1
				}
			} else {
				var tiers map[string]int
				if json.Unmarshal(entryRaw, &tiers) == nil {
					for priceStr, cnt := range tiers {
						if cnt <= 0 {
							continue
						}
						p, perr := strconv.ParseFloat(priceStr, 64)
						if perr != nil {
							continue
						}
						if p+1e-9 < minPrice || p-1e-9 > maxPrice {
							continue
						}
						totalCount += cnt
						providerCount++
						if bestCost < 0 || p < bestCost {
							bestCost = p
						}
					}
				}
			}
		}

		if totalCount <= 0 || bestCost < 0 {
			continue
		}
		ci := countries[cid]
		zh := strings.TrimSpace(ci.Chn)
		en := strings.TrimSpace(ci.Eng)
		if zh == "" {
			zh = en
		}
		if zh == "" {
			zh = "Country #" + cid
		}
		offers = append(offers, Offer{
			CountryID:      cid,
			CountryZh:      zh,
			CountryEn:      en,
			Service:        service,
			ServiceName:    svcName,
			Cost:           bestCost,
			Count:          totalCount,
			ProviderCount:  providerCount,
			BestProviderID: bestProviderID,
		})
	}
	sort.Slice(offers, func(i, j int) bool {
		if offers[i].Cost != offers[j].Cost {
			return offers[i].Cost < offers[j].Cost
		}
		if offers[i].Count != offers[j].Count {
			return offers[i].Count > offers[j].Count
		}
		return offers[i].CountryID < offers[j].CountryID
	})
	return offers, nil
}

// Acquire 从多选国家（逗号分隔，如 "31,25,16"）或按 [minPrice, maxPrice] 价格区间轮询取一个手机号。
// 每次调用会自动轮转起始国家，配合多次重试可均匀切换不同国家；并发调用不再互斥阻塞网络请求。
func (c *Client) Acquire(ctx context.Context, service, countryIDs string, minPrice, maxPrice float64) (*Number, error) {
	if strings.TrimSpace(service) == "" {
		service = DefaultService
	}
	if maxPrice <= 0 {
		maxPrice = DefaultMaxPrice
	}

	var wanted []string
	for _, part := range strings.Split(countryIDs, ",") {
		if id := strings.TrimSpace(part); id != "" {
			wanted = append(wanted, id)
		}
	}

	offers, offersErr := c.ListOffers(ctx, service, minPrice, maxPrice)
	offerByID := make(map[string]Offer, len(offers))
	for _, o := range offers {
		offerByID[o.CountryID] = o
	}

	var candidates []Offer
	if len(wanted) > 0 {
		for _, id := range wanted {
			if o, ok := offerByID[id]; ok {
				candidates = append(candidates, o)
			} else {
				candidates = append(candidates, Offer{CountryID: id, Service: service, Cost: maxPrice})
			}
		}
	} else {
		if offersErr != nil {
			return nil, offersErr
		}
		if len(offers) == 0 {
			return nil, fmt.Errorf("%w（service=%s, 价格 %.3f-%.3f）", ErrNoNumbers, service, minPrice, maxPrice)
		}
		candidates = offers
	}

	// 按轮询游标旋转起始位置，避免每次重试都打到同一个国家
	c.mu.Lock()
	start := c.rrCursor % len(candidates)
	c.rrCursor++
	c.mu.Unlock()
	if start > 0 {
		rotated := make([]Offer, 0, len(candidates))
		rotated = append(rotated, candidates[start:]...)
		rotated = append(rotated, candidates[:start]...)
		candidates = rotated
	}

	var cooled map[string]map[string]struct{}
	if c.CooldownFn != nil {
		cooled = c.CooldownFn(ctx)
	}
	v3Providers, _ := c.LoadProvidersV3(ctx, service)

	var lastErr error
	limit := len(candidates)
	if limit > 20 {
		limit = 20
	}
	for i := 0; i < limit; i++ {
		cand := candidates[i]
		// 过滤处于 24 小时冷却期的卡商：若该国区间内全部卡商均在冷却中，则直接跳过该国
		cooledSet := cooled[cand.CountryID]
		var availProviders []string
		var cooledList []string
		bestPID := cand.BestProviderID
		if plist := v3Providers[cand.CountryID]; len(plist) > 0 {
			for _, po := range plist {
				if po.Count <= 0 || po.Price+1e-9 < minPrice || po.Price-1e-9 > maxPrice {
					continue
				}
				if _, isCool := cooledSet[po.ProviderID]; isCool {
					cooledList = append(cooledList, po.ProviderID)
					continue
				}
				availProviders = append(availProviders, po.ProviderID)
			}
			if len(availProviders) == 0 && len(cooledList) > 0 {
				lastErr = fmt.Errorf("country=%s 区间内全部卡商(%d个)均在 24h 冷却中，已跳过", cand.CountryID, len(cooledList))
				continue
			}
			if len(availProviders) > 0 {
				bestPID = availProviders[0]
			}
		}

		// 优先使用 getNumberV2 获取真实扣费 activationCost，若超过 maxPrice 立即退费保护；同时透传 exceptProviderIds 排除冷却卡商
		params := map[string]string{
			"action":   "getNumberV2",
			"service":  service,
			"country":  cand.CountryID,
			"maxPrice": strconv.FormatFloat(maxPrice, 'f', 3, 64),
		}
		if len(cooledList) > 0 {
			params["exceptProviderIds"] = strings.Join(cooledList, ",")
		}
		raw, err := c.callStub(ctx, params)
		if err != nil {
			lastErr = err
			continue
		}
		txt := strings.TrimSpace(string(raw))
		if strings.HasPrefix(txt, "{") {
			var v2 struct {
				ActivationID   json.RawMessage `json:"activationId"`
				PhoneNumber    string          `json:"phoneNumber"`
				ActivationCost json.RawMessage `json:"activationCost"`
				ProviderID     json.RawMessage `json:"providerId"`
			}
			if json.Unmarshal(raw, &v2) == nil && v2.PhoneNumber != "" {
				aid := strings.Trim(string(v2.ActivationID), `" `)
				costVal := cand.Cost
				if cs := strings.Trim(string(v2.ActivationCost), `" `); cs != "" {
					if f, ferr := strconv.ParseFloat(cs, 64); ferr == nil && f > 0 {
						costVal = f
					}
				}
				pid := bestPID
				if ps := strings.Trim(string(v2.ProviderID), `" `); ps != "" && ps != "null" {
					pid = ps
				}
				// 价格二次硬校验：实际扣费超过上限立即 status=8 退费
				if costVal > maxPrice+1e-6 {
					c.Cancel(ctx, aid)
					lastErr = fmt.Errorf("country=%s 实际价格 $%.3f 超过上限 $%.3f，已自动退费", cand.CountryID, costVal, maxPrice)
					continue
				}
				phone := strings.TrimSpace(v2.PhoneNumber)
				if !strings.HasPrefix(phone, "+") {
					phone = "+" + phone
				}
				cname := cand.CountryZh
				if cname == "" {
					cname = cand.CountryID
				}
				return &Number{
					ActivationID: aid,
					Phone:        phone,
					CountryID:    cand.CountryID,
					CountryName:  cname,
					ProviderID:   pid,
					Service:      service,
					Cost:         costVal,
				}, nil
			}
		}
		// 若不支持 getNumberV2，回退 getNumber（仍带 maxPrice 参数）
		if strings.Contains(txt, "BAD_ACTION") {
			fb := map[string]string{
				"action":   "getNumber",
				"service":  service,
				"country":  cand.CountryID,
				"maxPrice": strconv.FormatFloat(maxPrice, 'f', 3, 64),
			}
			if len(cooledList) > 0 {
				fb["exceptProviderIds"] = strings.Join(cooledList, ",")
			}
			raw, err = c.callStub(ctx, fb)
			if err != nil {
				lastErr = err
				continue
			}
			txt = strings.TrimSpace(string(raw))
		}
		if strings.HasPrefix(txt, "ACCESS_NUMBER:") {
			parts := strings.SplitN(txt, ":", 3)
			if len(parts) == 3 && parts[1] != "" && parts[2] != "" {
				phone := strings.TrimSpace(parts[2])
				if !strings.HasPrefix(phone, "+") {
					phone = "+" + phone
				}
				cname := cand.CountryZh
				if cname == "" {
					cname = cand.CountryID
				}
				return &Number{
					ActivationID: parts[1],
					Phone:        phone,
					CountryID:    cand.CountryID,
					CountryName:  cname,
					ProviderID:   bestPID,
					Service:      service,
					Cost:         cand.Cost,
				}, nil
			}
		}
		if strings.Contains(txt, "BAD_KEY") {
			return nil, ErrBadKey
		}
		if strings.Contains(txt, "NO_BALANCE") {
			return nil, errors.New("smsbower 余额不足")
		}
		lastErr = fmt.Errorf("country=%s 返回 %s", cand.CountryID, truncate(txt, 80))
	}
	if lastErr == nil {
		lastErr = ErrNoNumbers
	}
	return nil, lastErr
}

// WaitCode 轮询短信验证码，超时返回空串。
func (c *Client) WaitCode(ctx context.Context, activationID string, timeout time.Duration) string {
	if activationID == "" {
		return ""
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := c.callStub(ctx, map[string]string{
			"action": "getStatus",
			"id":     activationID,
		})
		if err == nil {
			txt := strings.TrimSpace(string(raw))
			if strings.HasPrefix(txt, "STATUS_OK:") {
				codeRaw := strings.TrimPrefix(txt, "STATUS_OK:")
				if m := smsCodeRe.FindStringSubmatch(codeRaw); len(m) == 2 {
					return m[1]
				}
				if s := strings.TrimSpace(codeRaw); s != "" {
					return s
				}
			}
			if strings.HasPrefix(txt, "STATUS_CANCEL") {
				return ""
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

// Complete 标记取码完成 (status=6)。
func (c *Client) Complete(ctx context.Context, activationID string) {
	_, _ = c.callStub(ctx, map[string]string{"action": "setStatus", "id": activationID, "status": "6"})
}

// Cancel 取消订单并退费 (status=8)。若遇到 EARLY_CANCEL_DENIED（2 分钟内禁退），后台延迟补退避免白扣费。
func (c *Client) Cancel(ctx context.Context, activationID string) {
	if activationID == "" {
		return
	}
	raw, err := c.callStub(ctx, map[string]string{"action": "setStatus", "id": activationID, "status": "8"})
	if err != nil {
		return
	}
	txt := strings.TrimSpace(string(raw))
	if strings.Contains(txt, "EARLY_CANCEL_DENIED") || strings.Contains(txt, "CANT_CANCEL") {
		go func(aid string) {
			for _, wait := range []time.Duration{65 * time.Second, 65 * time.Second} {
				time.Sleep(wait)
				bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				r2, e2 := c.callStub(bgCtx, map[string]string{"action": "setStatus", "id": aid, "status": "8"})
				cancel()
				if e2 == nil {
					t2 := strings.TrimSpace(string(r2))
					if !strings.Contains(t2, "EARLY_CANCEL_DENIED") && !strings.Contains(t2, "CANT_CANCEL") {
						return
					}
				}
			}
		}(activationID)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
