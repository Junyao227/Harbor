# 更新日志

格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [Unreleased]

### 计划
- 一步到位：Q1 通过后直接换新登录态，省掉一次 401 往返
- 明细虚拟滚动，支撑大批量

## [1.5.9] - 2026-12-20

### 修复
- **修复多行代理池导致协议重登退化为服务器直连（HTTP 403）的问题**：`sidecar/oauth_api.py` 的 `get_proxy_config` 原先直接把多行 `settings.proxy` 拼成单行解析导致失败并静默回退 `direct`；现改为按行拆分代理池、随机挑选有效节点并同步轮换 `-sid-`/`-session-`/`-region-`/`-country-`。

## [1.5.8] - 2026-12-20

### 优化
- **自定义邮箱取码改用长连接池直连**：`internal/mailbox` 复用标准 `http.Transport` 长连接池（支持 HTTP/2 复用），避免高并发轮询时每秒重建数百次 TLS 连接。
- **扩展注册链路代理瞬时异常自动换 IP 重试**：遇到代理 `500/502/503`、`proxy responded with non 200`、`timeout`、`broken pipe`、`tls handshake` 等瞬时故障时自动换 `sid` 重试，显著降低高并发失败率。

## [1.5.7] - 2026-12-20

### 修复
- **修复「接码」页手动批量接码会悄悄永久打开工作台「启用异步 add-phone」开关的问题**：新增 `Engine.StartPhoneBatch` 仅对当次手动投递的账号执行 Q6 接码，不再回写 `settings.add_phone = true`。

## [1.5.6] - 2026-12-20

### 优化
- **工作台注册并发上限提升至 1000**：同步放宽前端工作台并发输入框（`max="1000"`）与后端 `runner` 并发上限（`300 -> 1000`）。

## [1.5.5] - 2026-12-20

### 优化
- **定时会话巡检并发上限提升至 1000**：同步放宽前后端配置校验（`1–1000`）并将巡检单批拉取上限由 `200` 提升至 `2000`，以充分跑满高并发巡检。

## [1.5.4] - 2026-12-20

### 优化
- **账号页「协议重登」并发改为数字输入框并放宽上限至 1000**：支持自由输入 `1–1000` 并发线程数（记忆本地设置），同步将 `sidecar/oauth_api.py` 监听队列 `request_queue_size` 提升至 `1024`。

## [1.5.3] - 2026-12-20

### 修复
- **修复账号页「重新登录实时日志」在并发重登时乱序/未置顶的问题**：为 `/api/oauth/logs` 轮询增加并发防重入锁、按日志序号 `i` 严格去重并降序排序（确保最新日志始终在最上方），同时兼容 sidecar 重启后日志序号归零自动重置。

## [1.5.2] - 2026-12-20

### 新增
- **账号页新增「注册时间」列并支持升降序排序**：表格展示每个账号的注册时间（悬停查看完整时间戳），点击表头支持按 `created_at` 降序/升序/默认切换排序。

## [1.5.1] - 2026-12-20

### 修复
- **修复标准密码注册流 `user/register` 报 `HTTP 400 授权步骤无效`**：密码注册前改用不带 `login_hint` 的 `BootstrapForPasswordSignup` 停在 `/log-in-or-create-account`，并在 `user/register` 200 后按真实浏览器顺序调用 `GET /api/accounts/email-otp/send` 触发首封验证码邮件。

## [1.5.0] - 2026-12-20

### 优化
- **注册流程升级为标准密码注册流**：当开启写入密码时，优先走 `authorize/continue -> user/register` 在建号阶段直接设密并触发单次邮箱验证码（无需建号后二次收码补设密码），若上游未命中则自动平滑回退到原免密发码流。
- **注册入口对齐活动落地页**：`Bootstrap` 首页访问、`Referer` 与 `callbackUrl` 统一携带 `/?promo_campaign=plus-1-month-free`。
- **更新桌面浏览器指纹至 Chrome 157–159**：`internal/fingerprint` 升级 UA、`sec-ch-ua` 版本并支持 macOS / Windows 桌面混跑对齐。

## [1.4.2] - 2026-12-19

### 优化
- **后台巡检跳过已确认无优惠（`promo_state = 'none'`）账号**：`DuePriceAccounts`（自动查优惠价）与 `DueSessionCheckAccounts`（定时会话巡检）均不再重复扫描已确认无优惠的旧号，大幅降低日常代理流量消耗（仍保留账号页手动点击重查能力）。

## [1.4.1] - 2026-12-19

### 优化
- **新增 Harbor 登录首页**：未登录打开网站时先展示品牌登录首页，点击 **「使用 LINUX DO 授权登录」** 按钮后再跳转 LINUX DO Connect 授权；退出登录也会回到登录首页而非直接重新跳转。

## [1.4.0] - 2026-12-19

### 新增
- **全站 Linux.do OAuth2 无密码登录门禁**：
  - 未登录访问任意页面自动 `302` 跳转至统一认证中心（`https://auth.chixiaotao.cn`）完成 Linux.do OAuth2 登录（要求信任等级 `>= 1` / 青春版 `>= 1`）；未登录访问 `/api/*` 返回 `401`。
  - 开源仓库仅内置 Ed25519 **公钥**验签一次性登录票据，不含任何私钥或 OAuth Client Secret。
  - **首次登录自动绑定站长（Owner Lock）**：每个新部署实例的第一个 Linux.do 登录者自动绑定为管理员（持久化于 SQLite `meta` 表），防止他人访问私有后台；支持通过环境变量 `HARBOR_ALLOWED_USERS`（逗号分隔）授权多名成员，或设置 `HARBOR_AUTH_DISABLED=1` 关闭门禁（仅限本地调试）。
  - 新增 `/auth/verify` 内部鉴权端点，配合 Nginx `auth_request` 一并保护 `/api/oauth/*` 边车接口。
  - 侧边栏底部展示当前登录的 Linux.do 用户名与 **退出** 按钮。

## [1.3.1] - 2026-12-19

### 修复
- **同步 `sidecar/oauth_api.py` 线上 3 处热修**：
  - 支持 `MULTI` 11 国随机轮换映射（`US / MX / JP / VN / IN / AU / DE / FR / NL / BR / PH`），正则同时兼容替换 `-region-MULTI-`。
  - 重登（`run_relogin_session`）与自动 OAuth 登录（`run_auto_login`）优先沿用账号的 `price_country` 作为出口地区。
  - Web 重登成功后同步将新 `accessToken` 写入 `accounts.token`。

### 优化
- **Release 自动读取更新说明**：推送 `v*` 标签时由 GitHub Actions 自动从 `CHANGELOG.md` 提取对应版本段落作为 Release 正文。
- **多国语言 README**：同步提供简体中文 / English / 日本語 / 한국어 四语版本与两张赞助横幅。

## [1.3.0] - 2026-12-19

### 新增
- **11 国随机轮换出口（`MULTI`）**：支持在 `US`、`MX`、`JP`、`VN`、`IN`、`AU`、`DE`、`FR`、`NL`、`BR`、`PH` 之间按请求随机切换出口国家，并补齐 `VN` / `PH` 时区与语言指纹配置。
- **优惠国家计数页（`/promo-stats`）**：与原「国家计数」拆分为独立导航（原页更名为「接码国家计数」），支持按总账号、优惠率、0 元试用率、Plus 免费率等全列排序及「仅看 11 国轮换」筛选，使用主服务 `/api/accounts/promo-country-stats` 接口。
- **账号页优惠刷新与 AT 更新**：在「优惠」子页签新增 **更新AT并刷新优惠** 与 **刷新优惠** 按钮，并汇总展示 `仍在优惠 / 已无优惠 / 需更新AT`。
- **接码绑号能力与统计**：新增 `internal/smsphone` 模块、`internal/flow/phone.go`、`internal/store/phone_stats.go` 与前端「接码」/「接码国家计数」页面。
- **多国语言文档**：新增英文（`README.en.md`）、日文（`README.ja.md`）、韩文（`README.ko.md`）文档与顶栏语言切换；README 补充「恶小梦发卡」广告横幅（跳转 `https://store.chixiaotao.cn/`）。

### 优化
- **大幅降低代理流量消耗**：
  - 自动查价巡检改为仅查未查过（`price_at = 0`）或超过 24 小时的账号，401/失败及会话刷新失败退避统一调整为 20 分钟。
  - 自定义邮箱取码请求改为直连，不再消耗住宅代理流量。
  - 代理探活重试上限由 6 轮降至 2 轮，遇到 `403 / 407` 配额或鉴权错误立即停止重试。
- **优惠页过滤非 Free 套餐**：`promo` 过滤与计数仅统计 `plan_type` 为空或 `free` 的账号，已开通 Plus 等套餐的账号不再混入优惠页。

### 修复
- **密码与 2FA 绑定稳定性**：
  - 注册流程 `SetPassword` 失败后自动重试 1 次；仍无密码时改用会话内重认证并重试 `EnableMFA`（支持密码登录或邮箱 OTP 重登兜底）。
  - 修正无密码且无 TOTP 密钥账号的状态判定，不再误标为 `queued`，明确归入失败状态与原因。
- **CI 与测试稳定性**：
  - 对 `internal/fingerprint/fingerprint.go` 执行 `gofmt` 格式化。
  - 修复 `internal/mailbox/custom_test.go` 中 `stage` 的并发读写数据竞争（改为 `atomic.Int32`）。
  - 修复 `internal/flow/flow_test.go` 中 `TestNamesAndPasswordsVary` 的生日悖论偶发撞名问题。
  - 同步清理线上表格样式、文档与测试中的敏感信息，排除本地 `data-test/`。

### 安全
- 全仓脱敏扫描通过，无硬编码真实服务器 IP、邮箱、JWT、代理账密或密钥。

## [1.0.0] - 2026-11-07

首个可用版本。

### 新增
- 主任务：取号 → 收码 → 校验 → 建档 → 登录态 → 写密码，单任务固定出口
- 异步任务 Q1–Q5：校验登录态 → 密码登录 → 登记 → 激活 → 固化，每步 3 次重试并换出口
- 401「需重新认证」自动转密码登录后重试，不再空耗重试
- 账号页：已绑 / 未绑两页签，独立分页、全选、勾选、导出 txt
- 点击账号 / 密码 / 密钥即复制；动态码现算现复制
- 工作台：余额、地区下拉改写代理、成功率、日志与明细左右分栏
- 放行凭据现场生成，逐号随机指纹
- 单二进制内嵌前端，systemd 部署，附安装 / 升级（带回滚）/ 备份脚本

### 修复
- 代理串含空格、换行、全角冒号导致 `unsupported proxy syntax`
- cookie 罐缺失导致发码 409
- 刷新丢任务与日志、切换页面卡顿
- 首屏白屏：静态资源长缓存、骨架屏撑到首帧数据

### 安全
- 仓库移除服务器 IP、接码 Key、代理账密，改占位并支持环境变量覆盖
