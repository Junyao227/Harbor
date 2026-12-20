// Package mfa 跑双因子绑定的异步任务。
//
// 阶段：Q1 校验登录态 →（失败）Q2 账号密码登录 → Q3 登记 → Q4 激活 → Q5 固化。
// 每步先自动重试 3 次（退避 3/6/12 秒），重试会换出口；超限进失败页。
package mfa

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/chixi/harbor/internal/events"
	"github.com/chixi/harbor/internal/fingerprint"
	"github.com/chixi/harbor/internal/flow"
	"github.com/chixi/harbor/internal/netx"
	"github.com/chixi/harbor/internal/smsphone"
	"github.com/chixi/harbor/internal/store"
)

// 阶段编号。
const (
	Q1 = 1
	Q2 = 2
	Q3 = 3
	Q4 = 4
	Q5 = 5
	Q6 = 6
)

// 失败原因分类。
const (
	NeedPasswordLogin = "need_password_login"
	StageFailed       = "stage_failed"
)

var (
	// 重试次数与退避。
	MaxAttempts      = 3
	PhoneMaxAttempts = 50
	Backoff          = []time.Duration{3 * time.Second, 6 * time.Second, 12 * time.Second}
)

// Worker 绑一份账号，供测试替换。
type Worker interface {
	ProbeToken(ctx context.Context, token string) bool
	LoginWithPassword(ctx context.Context, email, password string) (string, error)
	Enroll(ctx context.Context, token string) (secret, sessionID string, err error)
	Activate(ctx context.Context, token, sessionID, code string) error
	Decide(ctx context.Context, token string) error
	RenewExit(ctx context.Context) error
}

// PhoneWorker 是可选接口，支持 Q6 通过 OAuth 授权会话绑定手机号（add-phone）。
type PhoneWorker interface {
	EnterAddPhone(ctx context.Context, email, password, totpSecret string, logf func(string, ...any)) error
	BindPhone(ctx context.Context, email, phone string, waitCode func(context.Context, time.Duration) string, logf func(string, ...any)) error
}

// PhoneProvider 抽象 smsbower 手机接码源，便于单元测试注入。
type PhoneProvider interface {
	Acquire(ctx context.Context, service, countryID string, minPrice, maxPrice float64) (*smsphone.Number, error)
	WaitCode(ctx context.Context, activationID string, timeout time.Duration) string
	Complete(ctx context.Context, activationID string)
	Cancel(ctx context.Context, activationID string)
}

// PhoneResultRow 记录批量接码的候选 / 成功 / 失败明细行。
type PhoneResultRow struct {
	ID      int64  `json:"id"`
	Email   string `json:"email"`
	Phone   string `json:"phone,omitempty"`
	Country string `json:"country,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Engine 驱动队列。
type Engine struct {
	Store  *store.Store
	Hub    *events.Hub
	New    func(ctx context.Context, proxy string) (Worker, error)
	Phone  PhoneProvider
	Marker *netx.Marker
	Proxy  string

	// IsMainRunning 可选回调：判断主开户队列是否仍在运行。
	// 若主队列仍在跑，异步队列临时排空时不刷「异步队列收工」，等全部主任务与异步任务彻底结束后再统一收工。
	IsMainRunning func() bool

	// OnMFABound 可选回调：Q5 绑完双因子后立刻触发，用账号固定设备指纹换取带 2FA 认证的 10 天长效会话。
	OnMFABound func(ctx context.Context, id int64)

	mu             sync.Mutex
	board          map[int]map[int64]string // q -> id -> email
	failed         map[int64]string         // id -> reason
	running        bool
	pending        int
	hadActivity    bool
	phoneOK        int
	phoneFail      int
	phoneQueued    []PhoneResultRow
	phoneOKList    []PhoneResultRow
	phoneFailList  []PhoneResultRow
	stopCtx        context.Context
	stopCancel     context.CancelFunc
	sharedPhone    *smsphone.Client
	sharedPhoneKey string
	wg             sync.WaitGroup
}

// Board 返回各列正在处理的账号。
func (e *Engine) Board() map[int][]BoardRow {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[int][]BoardRow{}
	for q := Q1; q <= Q6; q++ {
		rows := make([]BoardRow, 0, len(e.board[q]))
		for id, email := range e.board[q] {
			rows = append(rows, BoardRow{ID: id, Email: email, Q: q})
		}
		out[q] = rows
	}
	return out
}

// BoardRow 是看板一行。
type BoardRow struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
	Q     int    `json:"q"`
}

// Failed 返回失败页内容。
func (e *Engine) Failed() []FailedRow {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]FailedRow, 0, len(e.failed))
	for id, reason := range e.failed {
		out = append(out, FailedRow{ID: id, Reason: reason})
	}
	return out
}

// FailedRow 是失败页一行。
type FailedRow struct {
	ID     int64  `json:"id"`
	Email  string `json:"email"`
	Reason string `json:"reason"`
	Times  int    `json:"times"`
}

// Running 是否在跑。
func (e *Engine) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// PhoneStats 返回按账号维度统计的接码成功/失败数与成功率（50 次重试内成功记 1 次成功，全失败记 1 次失败）。
func (e *Engine) PhoneStats() (ok, fail int, rate float64) {
	e.mu.Lock()
	ok, fail = e.phoneOK, e.phoneFail
	e.mu.Unlock()
	if done := ok + fail; done > 0 {
		rate = float64(ok) * 100 / float64(done)
	}
	return ok, fail, rate
}

// ResetPhoneStats 重置本轮接码统计与明细列表。
func (e *Engine) ResetPhoneStats() {
	e.mu.Lock()
	e.phoneOK = 0
	e.phoneFail = 0
	e.phoneQueued = nil
	e.phoneOKList = nil
	e.phoneFailList = nil
	e.mu.Unlock()
}

// PhoneLists 返回候选、成功、失败三个列表的副本。
func (e *Engine) PhoneLists() (queued, okList, failList []PhoneResultRow) {
	e.mu.Lock()
	defer e.mu.Unlock()
	queued = append([]PhoneResultRow(nil), e.phoneQueued...)
	okList = append([]PhoneResultRow(nil), e.phoneOKList...)
	failList = append([]PhoneResultRow(nil), e.phoneFailList...)
	return
}

func (e *Engine) addPhoneQueued(id int64, email string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.phoneQueued {
		if r.ID == id {
			return
		}
	}
	e.phoneQueued = append(e.phoneQueued, PhoneResultRow{ID: id, Email: email})
}

func (e *Engine) removePhoneQueued(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, r := range e.phoneQueued {
		if r.ID == id {
			e.phoneQueued = append(e.phoneQueued[:i], e.phoneQueued[i+1:]...)
			return
		}
	}
}

func (e *Engine) markPhoneResult(id int64, email, phone, country, reason string, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 从候选中移除（兜底）
	for i, r := range e.phoneQueued {
		if r.ID == id {
			e.phoneQueued = append(e.phoneQueued[:i], e.phoneQueued[i+1:]...)
			break
		}
	}
	if ok {
		e.phoneOK++
		e.phoneOKList = append([]PhoneResultRow{{ID: id, Email: email, Phone: phone, Country: country}}, e.phoneOKList...)
		if len(e.phoneOKList) > 500 {
			e.phoneOKList = e.phoneOKList[:500]
		}
	} else {
		e.phoneFail++
		e.phoneFailList = append([]PhoneResultRow{{ID: id, Email: email, Reason: reason}}, e.phoneFailList...)
		if len(e.phoneFailList) > 500 {
			e.phoneFailList = e.phoneFailList[:500]
		}
	}
}

// Stop 立即停止正在运行的异步队列 / Q6 接码任务。
func (e *Engine) Stop() {
	e.mu.Lock()
	cancel := e.stopCancel
	e.stopCancel = nil
	e.stopCtx = nil
	e.phoneQueued = nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
		e.logf("收到停止指令，正在中断异步接码队列…")
	}
}

func (e *Engine) init() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.board == nil {
		e.board = map[int]map[int64]string{}
		for q := Q1; q <= Q6; q++ {
			e.board[q] = map[int64]string{}
		}
	}
	if e.failed == nil {
		e.failed = map[int64]string{}
	}
}

// move 把账号从任何旧列移到目标列。
func (e *Engine) move(id int64, _ int, to int, email string) {
	e.mu.Lock()
	for q := Q1; q <= Q6; q++ {
		delete(e.board[q], id)
	}
	e.board[to][id] = email
	e.mu.Unlock()
	e.publishBoard()
}

func (e *Engine) clear(id int64) {
	e.mu.Lock()
	for q := Q1; q <= Q6; q++ {
		delete(e.board[q], id)
	}
	e.mu.Unlock()
	e.publishBoard()
}

func (e *Engine) markDeleted(ctx context.Context, id int64, email, reason string) {
	_ = e.Store.MarkAccountDeleted(ctx, id, reason)
	e.clear(id)
	e.removePhoneQueued(id)
	e.logf("%s 账号已被删除/停用，自动停止并移入「已删除」页", email)
}

func (e *Engine) isDeleted(ctx context.Context, id int64) bool {
	a, err := e.Store.GetAccount(ctx, id)
	return err == nil && a.Deleted
}

func (e *Engine) publishBoard() {
	if e.Hub != nil {
		e.Hub.Publish(events.Event{Kind: events.KindBoard, Data: e.Board()})
	}
}

func (e *Engine) logf(f string, a ...any) {
	if e.Hub != nil {
		e.Hub.Logf(f, a...)
	}
}

// Start 把一批账号投入队列（默认并发上限 50）。
//
// 队列已在跑时允许追加，不报错（开户后自动投递需要）。
func (e *Engine) Start(ctx context.Context, ids []int64, proxy string) (int, error) {
	return e.StartWithConcurrency(ctx, ids, proxy, 50)
}

// StartWithConcurrency 把一批账号投入队列，并限制同时运行的并发数（1-50）。
func (e *Engine) StartWithConcurrency(ctx context.Context, ids []int64, proxy string, concurrency int) (int, error) {
	return e.startWithOptions(ctx, ids, proxy, concurrency, false)
}

// StartPhoneBatch 手动批量接码入口：仅对本批账号强制执行 Q6 接码，不修改全局 settings.add_phone 开关。
func (e *Engine) StartPhoneBatch(ctx context.Context, ids []int64, proxy string, concurrency int) (int, error) {
	return e.startWithOptions(ctx, ids, proxy, concurrency, true)
}

func (e *Engine) startWithOptions(ctx context.Context, ids []int64, proxy string, concurrency int, forcePhone bool) (int, error) {
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > 50 {
		concurrency = 50
	}
	e.init()
	e.mu.Lock()
	alreadyRunning := e.running
	if !alreadyRunning {
		e.running = true
		e.failed = map[int64]string{}
	}
	if e.stopCtx == nil || e.stopCtx.Err() != nil {
		e.stopCtx, e.stopCancel = context.WithCancel(context.Background())
	}
	runCtx := e.stopCtx
	e.mu.Unlock()

	if proxy != "" {
		e.mu.Lock()
		e.Proxy = proxy
		e.mu.Unlock()
	}
	stCfg, _ := e.Store.GetSettings(ctx)
	sem := make(chan struct{}, concurrency)
	queued := 0
	for _, id := range ids {
		acc, err := e.Store.GetAccount(ctx, id)
		if err != nil || acc.Deleted {
			continue
		}
		needMFA := acc.TotpSecret == ""
		needPhone := (forcePhone || stCfg.AddPhone) && acc.Phone == ""
		if !needMFA && !needPhone {
			continue
		}
		_ = e.Store.SetMFAState(ctx, id, "queued", "")
		if needPhone {
			e.addPhoneQueued(id, acc.Email)
		}
		e.wg.Add(1)
		e.mu.Lock()
		e.pending++
		e.hadActivity = true
		e.mu.Unlock()
		queued++
		go func(id int64, email string) {
			defer func() {
				e.clear(id)
				e.removePhoneQueued(id)
				e.logf("%s 异步任务收工", email)
				e.mu.Lock()
				e.pending--
				left := e.pending
				mainBusy := e.IsMainRunning != nil && e.IsMainRunning()
				shouldFinishLog := false
				if left == 0 {
					e.running = false
					if !mainBusy && e.hadActivity {
						e.hadActivity = false
						shouldFinishLog = true
					}
				}
				e.mu.Unlock()
				if left == 0 {
					e.publishBoard()
					if shouldFinishLog {
						e.logf("异步队列收工")
					}
				}
				e.wg.Done()
			}()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-runCtx.Done():
				return
			}
			e.runOne(runCtx, id, email, forcePhone)
		}(id, acc.Email)
	}
	// 队列本来就空着又有新活，才需要等它排空
	if !alreadyRunning && queued > 0 {
		go func() {
			e.wg.Wait()
		}()
	}
	return queued, nil
}

// Wait 等队列跑空，测试用。
func (e *Engine) Wait() { e.wg.Wait() }

// NotifyMainFinished 在主开户批次全部结束时由外部调用：
// 若此时异步队列已排空且本批有过异步任务，则统一打印一次「异步队列收工」。
func (e *Engine) NotifyMainFinished() {
	e.mu.Lock()
	shouldLog := e.pending == 0 && e.hadActivity
	if shouldLog {
		e.hadActivity = false
	}
	e.mu.Unlock()
	if shouldLog {
		e.publishBoard()
		e.logf("异步队列收工")
	}
}

func (e *Engine) runOne(ctx context.Context, id int64, email string, forcePhone bool) {
	acc, err := e.Store.GetAccount(ctx, id)
	if err != nil || acc.Deleted {
		return
	}
	stCfg, _ := e.Store.GetSettings(ctx)

	// 终身 1 号 1 固定设备指纹：Q1~Q6 全程复用该账号注册时绑定的同一台 Mac 指纹；老号首次进入队列时自动固化。
	fp, hasFP := fingerprint.Parse(acc.FPJSON)
	if !hasFP {
		reg := acc.PriceCountry
		if reg == "" || reg == netx.RandCode {
			reg = netx.RegionOf(acc.Proxy)
		}
		if reg == "" || reg == netx.RandCode {
			reg = stCfg.Region
		}
		fp = fingerprint.NewForRegion(reg)
		_ = e.Store.SetAccountFP(ctx, id, fp.Marshal())
	}
	ctx = flow.WithProfile(ctx, fp)
	if acc.TotpSecret != "" {
		if (forcePhone || stCfg.AddPhone) && acc.Phone == "" {
			e.runAddPhone(ctx, id, email, &acc, stCfg)
			e.clear(id)
		}
		return
	}

	// Q1 校验登录态
	if e.stepWithRetry(ctx, id, email, Q1, func(w Worker) error {
		if w.ProbeToken(ctx, acc.Token) {
			return nil
		}
		return errBadToken
	}) {
		// Q1 通过，跳到 Q3
	} else if !e.refreshToken(ctx, &acc, id, email, NeedPasswordLogin) {
		if e.isDeleted(ctx, id) {
			return
		}
		e.fail(ctx, id, email, Q1, NeedPasswordLogin, "登录态失效且无法用密码换新，需要人工补密码")
		return
	}

	// Q3 登记
	var secret, sessionID string
	enroll := func() error {
		s, sid, err := func() (string, string, error) {
			w, werr := e.worker(ctx)
			if werr != nil {
				return "", "", werr
			}
			return w.Enroll(ctx, acc.Token)
		}()
		if err != nil {
			return err
		}
		secret, sessionID = s, sid
		return nil
	}
	// Q3 登记。401 表示「必须重新认证」，直接换新 token 再来，不必干重试。
	if !e.stepWithRetry(ctx, id, email, Q3, func(Worker) error { return enroll() }, isAuthErr) {
		if e.isDeleted(ctx, id) {
			return
		}
		e.logf("%s 登记被要求重新认证，改用密码登录后重试", email)
		if !e.refreshToken(ctx, &acc, id, email, StageFailed) {
			if e.isDeleted(ctx, id) {
				return
			}
			e.fail(ctx, id, email, Q3, NeedPasswordLogin, "登记被拒且无法重新认证，需要人工处理")
			return
		}
		if !e.stepWithRetry(ctx, id, email, Q3, func(Worker) error { return enroll() }) {
			if e.isDeleted(ctx, id) {
				return
			}
			e.fail(ctx, id, email, Q3, StageFailed, "双因子登记失败")
			return
		}
	}

	// Q4 激活
	if !e.stepWithRetry(ctx, id, email, Q4, func(w Worker) error {
		code, err := flow.TOTPCode(secret)
		if err != nil {
			return err
		}
		return w.Activate(ctx, acc.Token, sessionID, code)
	}) {
		if e.isDeleted(ctx, id) {
			return
		}
		e.fail(ctx, id, email, Q4, StageFailed, "动态码激活失败")
		return
	}

	// Q5 固化
	if !e.stepWithRetry(ctx, id, email, Q5, func(w Worker) error {
		return w.Decide(ctx, acc.Token)
	}) {
		if e.isDeleted(ctx, id) {
			return
		}
		e.fail(ctx, id, email, Q5, StageFailed, "收尾确认失败")
		return
	}

	_ = e.Store.SetMFAState(ctx, id, "ok", "")
	_ = e.Store.SetSecret(ctx, id, secret)
	acc.TotpSecret = secret
	e.logf("%s 双因子已绑定", email)

	if e.OnMFABound != nil {
		e.OnMFABound(ctx, id)
	}

	if (forcePhone || stCfg.AddPhone) && acc.Phone == "" {
		e.runAddPhone(ctx, id, email, &acc, stCfg)
	}
	e.clear(id)
}

func (e *Engine) phoneProvider(apiKey string) PhoneProvider {
	if e.Phone != nil {
		return e.Phone
	}
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sharedPhone != nil && e.sharedPhoneKey == key {
		return e.sharedPhone
	}
	cl := smsphone.New(key)
	cl.CooldownFn = func(cctx context.Context) map[string]map[string]struct{} {
		m, _ := e.Store.ActiveCooldownProviders(cctx)
		return m
	}
	e.sharedPhone = cl
	e.sharedPhoneKey = key
	return cl
}

func (e *Engine) runAddPhone(ctx context.Context, id int64, email string, acc *store.Account, st store.Settings) {
	provider := e.phoneProvider(st.APIKey)
	if provider == nil {
		_ = e.Store.SetPhone(ctx, id, "", "", "fail")
		e.logf("%s Q6 跳过：未配置 smsbower API Key", email)
		return
	}
	svc := st.PhoneService
	if svc == "" {
		svc = smsphone.DefaultService
	}
	minP, maxP := st.PhoneMinPrice, st.PhoneMaxPrice
	if maxP <= 0 {
		minP, maxP = smsphone.DefaultMinPrice, smsphone.DefaultMaxPrice
	}

	e.removePhoneQueued(id)
	e.move(id, Q5, Q6, email)
	e.logf("%s 开始 Q6：绑定手机号（OAuth 授权触发 add-phone）", email)

	// 先建立一次 OAuth add-phone 会话；号码被拒时复用该会话快速换号重试，仅会话失效时重登
	var pw PhoneWorker
	ensureSession := func() error {
		w, err := e.worker(ctx)
		if err != nil {
			return err
		}
		p, ok := w.(PhoneWorker)
		if !ok {
			return errors.New("当前 worker 不支持 add-phone")
		}
		if err := p.EnterAddPhone(ctx, email, acc.Password, acc.TotpSecret, e.logf); err != nil {
			return err
		}
		pw = p
		return nil
	}

	if err := ensureSession(); err != nil {
		if errors.Is(err, flow.ErrPhoneAlreadyDone) {
			_ = e.Store.SetPhone(ctx, id, "verified", "", "ok")
			e.markPhoneResult(id, email, "免验证/已绑", "", "", true)
			e.logf("%s Q6 账号无需绑定手机号（已跳过 add-phone）", email)
			return
		}
		if store.IsAccountDeletedErr(err) {
			e.markDeleted(ctx, id, email, err.Error())
			e.markPhoneResult(id, email, "", "", "账号已删除/停用", false)
			return
		}
		e.logf("%s Q6 进入 add-phone 失败：%v", email, err)
		e.renew(ctx)
		if err2 := ensureSession(); err2 != nil {
			if errors.Is(err2, flow.ErrPhoneAlreadyDone) {
				_ = e.Store.SetPhone(ctx, id, "verified", "", "ok")
				e.markPhoneResult(id, email, "免验证/已绑", "", "", true)
				e.logf("%s Q6 账号无需绑定手机号（已跳过 add-phone）", email)
				return
			}
			if store.IsAccountDeletedErr(err2) {
				e.markDeleted(ctx, id, email, err2.Error())
				e.markPhoneResult(id, email, "", "", "账号已删除/停用", false)
				return
			}
			_ = e.Store.SetPhone(ctx, id, "", "", "fail")
			e.markPhoneResult(id, email, "", "", err2.Error(), false)
			e.logf("%s Q6 无法进入 add-phone 会话：%v", email, err2)
			return
		}
	}

	var boundNum *smsphone.Number
	var lastErrMsg string
	for attempt := 0; attempt < PhoneMaxAttempts; attempt++ {
		if ctx.Err() != nil {
			e.logf("%s Q6 已停止", email)
			return
		}
		if attempt > 0 {
			e.logf("%s Q6 第 %d/%d 次换号重试…", email, attempt, PhoneMaxAttempts-1)
			sleepFn(ctx, 300*time.Millisecond)
			if ctx.Err() != nil {
				e.logf("%s Q6 已停止", email)
				return
			}
		}
		num, err := provider.Acquire(ctx, svc, st.PhoneCountry, minP, maxP)
		if err != nil {
			lastErrMsg = err.Error()
			e.logf("%s Q6 smsbower 取号失败：%v", email, err)
			continue
		}
		e.logf("%s Q6 取到手机号 %s（%s · $%.3f）", email, num.Phone, num.CountryName, num.Cost)
		err = pw.BindPhone(ctx, email, num.Phone, func(wctx context.Context, timeout time.Duration) string {
			return provider.WaitCode(wctx, num.ActivationID, timeout)
		}, e.logf)
		if err == nil {
			provider.Complete(ctx, num.ActivationID)
			_, _ = e.Store.RecordPhoneCountry(ctx, num.CountryID, num.CountryName, num.ProviderID, true)
			boundNum = num
			break
		}
		lastErrMsg = err.Error()
		provider.Cancel(ctx, num.ActivationID)
		if store.IsAccountDeletedErr(err) {
			e.markDeleted(ctx, id, email, err.Error())
			e.markPhoneResult(id, email, "", "", "账号已删除/停用", false)
			return
		}
		enteredCool, _ := e.Store.RecordPhoneCountry(ctx, num.CountryID, num.CountryName, num.ProviderID, false)
		if enteredCool {
			e.logf("%s 卡商 %s（%s）连续失败 5 次，已自动冷却 24 小时", email, num.ProviderID, num.CountryName)
		}
		e.logf("%s Q6 失败（已退费 %s）：%v", email, num.Phone, err)

		// 若非纯号码被拒（如会话过期 401/403/409），换出口重建 add-phone 会话
		if !errors.Is(err, flow.ErrPhoneRejected) {
			e.renew(ctx)
			if e2 := ensureSession(); e2 != nil {
				if store.IsAccountDeletedErr(e2) {
					e.markDeleted(ctx, id, email, e2.Error())
					e.markPhoneResult(id, email, "", "", "账号已删除/停用", false)
					return
				}
				lastErrMsg = e2.Error()
				e.logf("%s Q6 重建 add-phone 会话失败：%v", email, e2)
			}
		}
	}

	if boundNum == nil {
		_ = e.Store.SetPhone(ctx, id, "", "", "fail")
		if lastErrMsg == "" {
			lastErrMsg = fmt.Sprintf("重试 %d 次未成功", PhoneMaxAttempts)
		}
		e.markPhoneResult(id, email, "", "", lastErrMsg, false)
		e.logf("%s Q6 绑定手机号失败（已重试 %d 次）", email, PhoneMaxAttempts)
		return
	}
	acc.Phone = boundNum.Phone
	_ = e.Store.SetPhone(ctx, id, boundNum.Phone, boundNum.CountryName, "ok")
	e.markPhoneResult(id, email, boundNum.Phone, boundNum.CountryName, "", true)
	e.logf("%s 手机号已绑定（%s · %s）", email, boundNum.Phone, boundNum.CountryName)
}

var errBadToken = errors.New("登录态无效")

// isAuthErr 判断是否「需要重新认证」，这类错重试无用，应换 token。
func isAuthErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "401") || strings.Contains(msg, "re-authenticate")
}

// refreshToken 用账号密码换一份新登录态并写回；无密码返回 false。
//
// 上游绑定双因子要求「近期认证」，光有可用 token 不够，
// 所以登记被 401 顶回来时也走这里。
func (e *Engine) refreshToken(ctx context.Context, acc *store.Account, id int64, email, failReason string) bool {
	if !acc.HasPassword || acc.Password == "" {
		e.logf("%s 没有密码，无法重新认证", email)
		return false
	}
	var fresh string
	ok := e.stepWithRetry(ctx, id, email, Q2, func(w Worker) error {
		tok, err := w.LoginWithPassword(ctx, email, acc.Password)
		if err != nil {
			return err
		}
		fresh = tok
		return nil
	})
	if !ok {
		e.logf("%s 密码登录失败（%s）", email, failReason)
		return false
	}
	acc.Token = fresh
	_ = e.Store.UpdateToken(ctx, id, fresh)
	return true
}

// stepWithRetry 跑一步，失败按退避重试，重试时换出口。
//
// stopOn 可传入判定函数：命中即不再重试，直接交回上层处理（如 401 需重新认证）。
func (e *Engine) stepWithRetry(ctx context.Context, id int64, email string, q int, fn func(Worker) error, stopOn ...func(error) bool) bool {
	return e.stepWithRetryMax(ctx, id, email, q, MaxAttempts, fn, stopOn...)
}

func (e *Engine) stepWithRetryMax(ctx context.Context, id int64, email string, q int, maxAttempts int, fn func(Worker) error, stopOn ...func(error) bool) bool {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	e.move(id, q-1, q, email)
	e.logf("%s 开始 Q%d：%s", email, q, stageName(q))

	shouldStop := func(error) bool { return false }
	if len(stopOn) > 0 && stopOn[0] != nil {
		shouldStop = stopOn[0]
	}

	var last error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			wait := Backoff[min(attempt-1, len(Backoff)-1)]
			if q == Q6 {
				wait = 2 * time.Second
			}
			e.logf("%s Q%d 第 %d/%d 次重试，等 %s 并换出口", email, q, attempt, maxAttempts-1, wait)
			sleepFn(ctx, wait)
			e.renew(ctx)
		}
		w, err := e.worker(ctx)
		if err != nil {
			last = err
			continue
		}
		err = fn(w)
		if err == nil {
			return true
		}
		last = err
		e.logf("%s Q%d 失败：%v", email, q, err)
		if store.IsAccountDeletedErr(err) {
			e.markDeleted(ctx, id, email, err.Error())
			break
		}
		if shouldStop(err) {
			e.logf("%s Q%d 命中不可重试错误，交给上层", email, q)
			break
		}
	}
	_ = last
	return false
}

func (e *Engine) worker(ctx context.Context) (Worker, error) {
	if e.New == nil {
		return nil, errors.New("未配置 worker")
	}
	return e.New(ctx, e.Proxy)
}

func (e *Engine) renew(ctx context.Context) bool {
	if e.Marker == nil || e.Proxy == "" {
		return false
	}
	exit, err := e.Marker.Acquire(ctx, e.Proxy)
	if err != nil {
		return false
	}
	e.mu.Lock()
	e.Proxy = exit.Proxy
	e.mu.Unlock()
	return true
}

func (e *Engine) fail(ctx context.Context, id int64, email string, q int, reason, note string) {
	times, _ := e.Store.BumpAttempts(ctx, id)
	_ = e.Store.SetMFAState(ctx, id, "fail", reason+": "+note)
	e.mu.Lock()
	e.failed[id] = reason + ": " + note
	_ = times
	e.mu.Unlock()
	e.clear(id)
	e.logf("%s 双因子失败（Q%d），已入失败页：%s", email, q, note)
}

// Retry 重新投失败页里的账号。
func (e *Engine) Retry(ctx context.Context, ids []int64) (int, error) {
	if len(ids) == 0 {
		e.mu.Lock()
		for id := range e.failed {
			ids = append(ids, id)
		}
		e.mu.Unlock()
	}
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return 0, errors.New("异步队列还在跑")
	}
	e.mu.Unlock()
	return e.Start(ctx, ids, "")
}

func stageName(q int) string {
	switch q {
	case Q1:
		return "校验登录态"
	case Q2:
		return "账号密码登录"
	case Q3:
		return "提交双因子登记"
	case Q4:
		return "动态码激活"
	case Q5:
		return "收尾确认"
	case Q6:
		return "绑定手机号"
	}
	return fmt.Sprintf("Q%d", q)
}

// sleep 可被测试替换。
var sleepFn = func(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// SetSleep 供测试替换退避等待。
func SetSleep(fn func(ctx context.Context, d time.Duration)) { sleepFn = fn }
