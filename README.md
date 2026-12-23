<div align="center">

# ⚓ Harbor

**OpenAI / ChatGPT 批量开户、协议重登、OAuth 授权与 sub2api / CPA 导出工作台**

**简体中文** · [English](README.en.md) · [日本語](README.ja.md) · [한국어](README.ko.md)

[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![Vue 3](https://img.shields.io/badge/Vue-3%20%2B%20Vite-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white)](https://vuejs.org/)
[![Python](https://img.shields.io/badge/Sidecar-Python%203%20%2B%20curl__cffi-3776AB?style=flat-square&logo=python&logoColor=white)](https://github.com/lexiforest/curl_cffi)
[![SQLite](https://img.shields.io/badge/Storage-SQLite%20WAL-003B57?style=flat-square&logo=sqlite&logoColor=white)](https://sqlite.org/)
[![LINUX DO](https://img.shields.io/badge/Community-LINUX%20DO-1E88E5?style=flat-square)](https://linux.do)

Go 单二进制主服务 + Vue 3 前端 + Python 纯协议 OAuth/重登边车服务

<br />

<a href="https://api.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner.jpg" alt="恶小梦 API · OpenAI 接口中转 · 按量计费 · 自助接入" width="100%" />
</a>

<br />

<a href="https://store.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner-faka.jpg" alt="恶小梦 发卡 · ChatGPT · Antigravity · Claude · 24H 秒发 · 官方直连 · 0.28元起" width="100%" />
</a>

</div>

---

## ✨ 核心特性

- **批量开户与异步 2FA 队列**：支持自定义数量、并发槽位、间隔、邮箱域名、自定义邮箱导入与出口地区，支持 **11 国随机轮换（`MULTI`）**，开户成功后自动投递异步任务绑定 TOTP 双因子（内置失败重认证重试）。
- **接码与优惠国家统计**：独立拆分 **接码国家计数** 与 **优惠国家计数（`/promo-stats`）** 页面，支持按优惠率、0 元试用率、Plus 免费率等全列排序及 11 国轮换筛选。
- **低流量消耗与智能退避**：自定义邮箱直连取码、自动查价 24h 窗口 + 20 分钟失败退避、代理探活最多 2 轮且遇 `403 / 407` 立即熔断。
- **优惠页 AT 更新与状态过滤**：支持一键 **更新AT并刷新优惠** / **刷新优惠**，并自动排除非 `free` 套餐账号。
- **纯 HTTP 协议 OAuth 授权登录（无浏览器依赖）**：基于 `curl_cffi` (`chrome136` TLS 指纹) 直接完成 `auth.openai.com` 授权、Sentinel 校验、2FA 挑战、Workspace 选择与 `/oauth/token` 换取，轻量、稳定、支持 **1 / 3 / 5 / 10 / 20 线程**高并发。
- **严格一号一 IP**：自动读取 Harbor 设置中的代理配置，动态轮换 `-sid-XXXXXXXX`（与 `-session-` / `-region-XX`），每个账号从登录到换取 Token 全程独立出口 IP。
- **过期 / 封禁工作区三层防护**：自动过滤异常状态工作区、支持 `workspace/select` 失败时会话内即时切换、识别过期 Team（`plan=free`）并自动排除重试下一个有效工作区。
- **sub2api / CPA 双格式导出与一键直推**：
  - **sub2api**：支持导出 `sub2api-data v1` 格式 JSON，并支持通过后台 Admin API Key（兼容 `adm_sc_...` 作用域密钥）**一键导入 sub2api** 并绑定指定分组、代理与同步上游模型。
  - **CPA (CLIProxyAPI)**：单账号直接下载 `codex-<email>.json`，多账号自动打包为 ZIP。
- **弹出式高级导出设置**：默认全关，按需开启代理写入、上游模型自动拉取、自定义调度/倍率、自动透传、WS mode、长上下文计费、仅允许 Codex 官方客户端、指纹收敛、自动使用重置卡及 5h/7d 阈值。
- **账号页多线程纯协议重登**：支持单号与批量协议重登（刷新 ChatGPT Web 会话写入 `harbor.db`），配有实时彩色协议日志框，逐条展示 1/6～6/6 每步状态与出口 `sid`。

---

## 📸 界面预览（WebUI）

> 以下截图均使用脱敏演示数据生成。

| LINUX DO 统一授权登录页 | 工作台（11 国轮换 & 并发调度） |
| :---: | :---: |
| ![登录首页](docs/assets/screenshots/login.png) | ![工作台](docs/assets/screenshots/workbench.png) |

| 账号管理（2FA / 优惠分类 / 协议重登） | 优惠国家计数（0 元试用率 & 优惠率排序） |
| :---: | :---: |
| ![账号管理](docs/assets/screenshots/accounts.png) | ![优惠国家计数](docs/assets/screenshots/promo-stats.png) |

<p align="center">
  <b>OAuth 授权登录与 sub2api / CPA 导出</b><br />
  <img src="docs/assets/screenshots/oauth.png" alt="OAuth 授权登录与导出" width="88%" />
</p>

---

## 🏗 项目架构

```text
Harbor/
├── cmd/harbor/                 # Go 主服务入口（默认监听 :1321）
├── internal/
│   ├── api/                    # 主服务 HTTP 路由与 SSE 推送
│   ├── config/                 # 配置读写（data/config.toml.json）
│   ├── fingerprint/            # 指纹与放行凭据
│   ├── flow/                   # 上游注册与会话协议
│   ├── mailbox/                # 接码平台与收码逻辑
│   ├── mfa/                    # 异步 2FA 绑定状态机（Q1–Q5）
│   ├── netx/                   # 代理清洗、sid 轮换、出口探活
│   ├── runner/                 # 主任务并发调度队列
│   └── store/                  # SQLite（WAL 模式）持久化
├── sidecar/
│   └── oauth_api.py            # 纯协议 OAuth 授权、Web 重登与 JSON 导出边车（:1324）
├── web/                        # Vue 3 + TypeScript + Vite 前端源码
│   └── src/views/
│       ├── Workbench.vue       # 工作台
│       ├── Accounts.vue        # 账号管理与多线程协议重登
│       ├── OAuthLogin.vue      # 授权登录、高级导出设置与一键推 sub2api
│       ├── AsyncJobs.vue       # 异步 2FA 任务监控
│       └── Settings.vue        # 系统与 sub2api 后台配置
└── deploy/
    ├── harbor.service          # Go 主服务 systemd 单元
    ├── harbor-oauth.service    # OAuth 边车 systemd 单元
    ├── build.sh                # 交叉编译打包脚本
    ├── install.sh              # 一键安装脚本
    ├── upgrade.sh              # 备份 + 升级 + 自动回滚脚本
    └── backup.sh               # 数据库与配置定时备份脚本
```

---

## 🚀 快速开始

### 1. 本地开发

```bash
# 1) 启动 Go 主后端（127.0.0.1:1321）
go run ./cmd/harbor -data ./data

# 2) 启动 Python OAuth / 协议重登边车（127.0.0.1:1324）
pip install curl_cffi
HARBOR_DB=./data/harbor.db python3 sidecar/oauth_api.py

# 3) 启动前端开发服务（5273，自动代理 /api）
cd web && npm install && npm run dev
```

### 2. 生产构建

```bash
# 构建前端（产物输出到 web/dist，会被 Go 内嵌）
(cd web && npm install && npm run build)

# 交叉编译 Linux amd64 单二进制
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o harbor ./cmd/harbor

# 或使用打包脚本输出带版本号的发布包
VERSION=v1.1.0 bash deploy/build.sh
./harbor -version
```

### 3. Ubuntu 24.04 部署（含 OAuth 边车与 Nginx 反代）

#### 部署主服务

```bash
export HARBOR_HOST=root@192.0.2.1
bash deploy/install.sh          # 预检端口 → 编译 → 上传 → 自检 → 启动 harbor.service
bash deploy/upgrade.sh          # 备份 → 换版 → 重启 → 验活（失败自动回滚）
bash deploy/backup.sh           # 备份库与配置（默认保留 14 份）
```

#### 部署 OAuth / 协议重登边车（`harbor-oauth.service`）

```bash
pip3 install curl_cffi
cp sidecar/oauth_api.py /opt/harbor/sidecar/oauth_api.py
cp deploy/harbor-oauth.service /etc/systemd/system/harbor-oauth.service
systemctl daemon-reload
systemctl enable --now harbor-oauth.service
curl -s http://127.0.0.1:1324/api/oauth/health
```

#### Nginx 反向代理参考配置

```nginx
server {
    listen 80;
    server_name harbor.example.com;

    # OAuth 授权登录、协议重登与 JSON 导出边车
    location /api/oauth/ {
        proxy_pass http://127.0.0.1:1324;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_read_timeout 300s;
        proxy_buffering off;
    }

    # Harbor 主服务（含前端静态资源与 SSE）
    location / {
        proxy_pass http://127.0.0.1:1321;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
    }
}
```

---

## 📖 详细使用说明

### 1. 设置页（`/settings`）

所有密钥、代理与后台配置均保存在本机 `data/harbor.db`（或 `data/config.toml.json`），**绝不写入代码仓库**。

| 配置块 | 字段 | 说明 |
| --- | --- | --- |
| **接码平台** | `API Key` | 接码平台密钥，留空沿用已保存值 |
| **代理设置** | `代理串` | 例如 `socks5://user-region-US-sid-xxxx:pass@host:3010`；自动清洗空格/换行/全角冒号，自动按号轮换 `-sid-` |
| **出口地区** | `region` | 自动改写代理串中的 `-region-XX-` 段，工作台可直接切换 |
| **默认行为** | 数量 / 间隔 / 域名 / 密码 / 2FA | 控制工作台默认开户参数 |
| **sub2api 后台配置** | `sub2api 地址` + `后台 API Key` | 与「授权登录」弹窗共用，支持点击 **测试连接** 校验连通性与分组数量 |

> **提示（sub2api 作用域管理密钥）**：若使用 sub2api 作用域密钥（`adm_sc_...`），请至少开启 `accounts.create`、`accounts.read`、`accounts.groups`、`groups.read`、`proxies.read` 权限，即可直接使用「获取分组」与「一键导入 sub2api」。

---

### 2. 工作台（`/`）与异步任务（`/async`）

- **工作台**：配置开户数量、并发槽位、间隔、邮箱域名与出口地区后点击 **开工**；实时显示余额、成功/失败数、成功率、明细表与 SSE 日志流。
- **异步任务**：以 `Q1–Q5` 列实时追踪正在绑定 2FA 的账号进度，失败任务支持一键重投。

---

### 3. 账号页（`/accounts`）

- 分 **已绑双因子** / **未绑双因子** 两个页签，支持按邮箱搜索、分页、全选、一键复制（`邮箱----密码` 或 `邮箱----密码----2FA密钥`）、实时计算 6 位 TOTP 验证码及导出 `.txt`。
- **纯协议重新登录（解决会话过期 / 401）**：
  - 点击单行 **重新登录**，或在顶部选择 **并发线程数（1 / 3 / 5 / 10 / 20）** 后点击 **协议重登所选 / 协议重登当前页**。
  - 点击后在表格上方自动展开 **重新登录实时日志** 框，支持切换 **详细协议日志**（实时显示 `1/6 CSRF` → `2/6 邮箱` → `3/6 密码` → `4/6 2FA` → `5/6 回调` → `6/6 拉取 session` 与代理 `sid`）与 **重登摘要**，并支持随时点击 **停止重登**。

---

### 4. 授权登录与 JSON 导出页（`/oauth`）

面向 **sub2api** 与 **CPA (CLIProxyAPI)** 的 OpenAI Codex OAuth 一站式授权页面：

1. **选择目标格式**：点击顶部卡片切换 **sub2api 授权模式**（`sub2api-data v1`）或 **CPA 授权模式**（`codex-*.json`）。
2. **勾选账号并授权**（两种方式）：
   - **纯协议自动登录**：勾选单号或多号 → 选择并发线程（`1 / 3 / 5 / 10 / 20`）→ 点击 **自动登录授权**（单行也可点 **自动登录**），全程在顶部 **实时执行日志框** 查看进度。
   - **手动授权兜底**：点击 **生成链接** 生成标准 PKCE（S256）授权链接，界面同时展示邮箱、密码及**实时倒计时 6 位 2FA 验证码**（一键复制）；手动完成登录后将浏览器跳转的 `http://localhost:1455/auth/callback?code=...` 粘贴到输入框并点击 **提交回调并换取 Token**。
3. **高级导出设置（弹窗，默认全关）**：
   - 点击右上角 **导出设置** 打开弹窗，可按需开启：
     - 导出使用的代理 IP 到 JSON（`proxies` + `proxy_key`）
     - 自动获取上游模型并写入 `extra.upstream_model_metadata`
     - 自定义并发数（`concurrency`）、负载因子（`load_factor`）、优先级（`priority`）、账号计费倍率（`rate_multiplier`）
     - 自动透传（`openai_passthrough`）
     - WS mode（`ctx_pool` / `passthrough`）
     - API 长上下文计费（`openai_long_context_billing_enabled`）
     - 仅允许 Codex 官方客户端（`codex_cli_only`）
     - Codex 指纹收敛（`session` / `account` + 自动生成独立 UUID 种子）
     - 自动使用重置卡 + 5h / 7d 自动用卡阈值 (%)
     - sub2api 后台地址 / API Key + **获取分组** 多选绑定 `group_ids`
4. **导出或一键导入**：
   - **预览 JSON**：查看当前配置生成的完整 JSON，支持在 `sub2api` / `CPA` 格式间即时切换预览、复制或下载。
   - **导出 JSON**：sub2api 模式下载单个 `sub2api-openai-oauth-*.json`；CPA 模式单号下载 `codex-<email>.json`，多号自动打包 `cpa-codex-*.zip`。
   - **一键导入 sub2api**：直接调用 sub2api 后台 API 创建账号、匹配代理、绑定所选 `group_ids` 并触发上游模型同步。

---

## ⚙️ 环境变量（OAuth 边车）

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `HARBOR_DB` | `/opt/harbor/data/harbor.db` | Harbor SQLite 数据库路径 |
| `SUB2API_BASE_URL` | `https://your-sub2api.example.com` | sub2api 后台默认地址 |
| `CPA_BASE_URL` | `https://your-cpa.example.com` | CPA 后台默认地址 |

主服务环境变量模板见 [.env.example](.env.example)。

---

## 🧪 测试与代码检查

```bash
# Go 后端
go test ./...
go vet ./... && gofmt -l .

# Python OAuth 边车语法检查
python3 -m py_compile sidecar/oauth_api.py

# 前端 TypeScript 类型检查与构建
(cd web && npm ci && npm run build)
```

---

## 📌 注意事项

- 代理配置中的空格、换行、全角冒号会自动清洗；未写协议时自动补 `socks5h://`。
- 取码超时（240s）自动退号不占余额；出口遇 `403 / 429` 自动换 `sid` 重试。
- 请勿将包含真实密钥、代理账密或账号数据的 `data/harbor.db`、`data/config.toml.json` 提交到任何公开仓库。
- 版本规范与发布流程见 [CONTRIBUTING.md](CONTRIBUTING.md)，更新日志见 [CHANGELOG.md](CHANGELOG.md)。

---

## 🤝 社区与致谢

- 本项目完整开源并链接认可 [**LINUX DO**](https://linux.do) 社区，欢迎前往社区交流讨论、反馈问题或提交建议。
