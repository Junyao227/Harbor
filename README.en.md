<div align="center">

# ⚓ Harbor

**OpenAI / ChatGPT Bulk Provisioning, Protocol Re-login, OAuth Authorization & sub2api / CPA Export Workbench**

[简体中文](README.md) · **English** · [日本語](README.ja.md) · [한국어](README.ko.md)

[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![Vue 3](https://img.shields.io/badge/Vue-3%20%2B%20Vite-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white)](https://vuejs.org/)
[![Python](https://img.shields.io/badge/Sidecar-Python%203%20%2B%20curl__cffi-3776AB?style=flat-square&logo=python&logoColor=white)](https://github.com/lexiforest/curl_cffi)
[![SQLite](https://img.shields.io/badge/Storage-SQLite%20WAL-003B57?style=flat-square&logo=sqlite&logoColor=white)](https://sqlite.org/)

Single-binary Go backend + Vue 3 frontend + Python pure-protocol OAuth & re-login sidecar

<br />

<a href="https://api.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner.jpg" alt="Sponsor Banner - API Relay" width="100%" />
</a>

<br />

<a href="https://store.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner-faka.jpg" alt="Sponsor Banner - Store" width="100%" />
</a>

</div>

---

## ✨ Key Features

- **Bulk Provisioning & Async 2FA Queue**: Configure batch count, concurrency slots, interval, email domain, custom mailbox import, and exit region — including **11-country random rotation (`MULTI`: US, MX, JP, VN, IN, AU, DE, FR, NL, BR, PH)**. Automatic async TOTP binding with password/OTP re-auth retry.
- **Phone & Promo Country Analytics**: Dedicated **Phone Country Stats** and **Promo Country Stats (`/promo-stats`)** views with full-column sorting (promo rate, $0 trial rate, Plus free rate, etc.) and an 11-country filter.
- **Proxy Traffic Optimization**: Direct fetch for custom mailboxes, 24h auto-price check window with 20m failure/401 backoff, and 2-round proxy probing with fast-stop on `403 / 407`.
- **Promo Tab AT Refresh & Filtering**: One-click **Update AT & Refresh Promo** / **Refresh Promo** buttons with status summary counts; non-`free` plans are automatically excluded from the promo tab.
- **Pure HTTP Protocol OAuth Login (Browserless)**: Powered by `curl_cffi` (`chrome136` TLS fingerprint) to complete `auth.openai.com` authorization, Sentinel verification, 2FA challenge, workspace selection, and `/oauth/token` exchange across **1 / 3 / 5 / 10 / 20 threads**.
- **Strict One-Account-Per-IP**: Reads proxy templates from Harbor settings and dynamically rotates `-sid-XXXXXXXX` / `-session-` / `-region-XX`.
- **sub2api / CPA Export & One-Click Push**: Exports `sub2api-data v1` JSON (with one-click Admin API push including `adm_sc_...` scoped keys) and `CPA (CLIProxyAPI)` single JSON or batched ZIP.
- **Multi-threaded Protocol Re-login**: Single or batched Web session refresh on the Accounts page with live colorized 1/6–6/6 protocol logs and proxy `sid` tracing.

---

## 📸 WebUI Screenshots

> All screenshots below use sanitized demo data.

| LINUX DO OAuth Login | Workbench (11-Country Rotation & Concurrency) |
| :---: | :---: |
| ![Login](docs/assets/screenshots/login.png) | ![Workbench](docs/assets/screenshots/workbench.png) |

| Accounts (2FA / Promos / Protocol Re-login) | Promo Country Analytics |
| :---: | :---: |
| ![Accounts](docs/assets/screenshots/accounts.png) | ![Promo Country Stats](docs/assets/screenshots/promo-stats.png) |

<p align="center">
  <b>OAuth Authorization & sub2api / CPA Export</b><br />
  <img src="docs/assets/screenshots/oauth.png" alt="OAuth Export" width="88%" />
</p>

---

## 🏗 Project Architecture

```text
Harbor/
├── cmd/harbor/                 # Go main server entry (:1321)
├── internal/
│   ├── api/                    # HTTP routes, SSE hub, session watcher, promo stats
│   ├── config/                 # Configuration loader (data/config.toml.json)
│   ├── fingerprint/            # Browser fingerprint, locale & timezone profiles
│   ├── flow/                   # Registration, 2FA re-auth, phone binding protocol
│   ├── mailbox/                # SMS/mailbox providers & custom direct mailbox source
│   ├── mfa/                    # Async 2FA binding state machine (Q1–Q5)
│   ├── netx/                   # Proxy sanitization, sid rotation, MULTI region picker
│   ├── pricing/                # Promo/pricing detection and parsing
│   ├── runner/                 # Concurrent task scheduler
│   ├── smsphone/               # Phone verification provider integration
│   └── store/                  # SQLite (WAL) persistence & stats queries
├── sidecar/
│   └── oauth_api.py            # Pure-protocol OAuth, Web re-login & export sidecar (:1324)
├── web/                        # Vue 3 + TypeScript + Vite frontend
└── deploy/                     # systemd units, build, install, upgrade & backup scripts
```

---

## 🚀 Quick Start

### 1. Local Development

```bash
# 1) Go backend (127.0.0.1:1321)
go run ./cmd/harbor -data ./data

# 2) Python OAuth / re-login sidecar (127.0.0.1:1324)
pip install curl_cffi
HARBOR_DB=./data/harbor.db python3 sidecar/oauth_api.py

# 3) Vue 3 dev server (5273, proxies /api automatically)
cd web && npm install && npm run dev
```

### 2. Production Build

```bash
# Build frontend (embedded into the Go binary via web/dist)
(cd web && npm install && npm run build)

# Cross-compile Linux amd64 single binary
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o harbor ./cmd/harbor

# Or package a versioned release artifact
VERSION=v1.3.0 bash deploy/build.sh
./harbor -version
```

### 3. Deployment (Ubuntu 24.04)

```bash
export HARBOR_HOST=root@192.0.2.1
bash deploy/install.sh          # Preflight -> build -> upload -> start harbor.service
bash deploy/upgrade.sh          # Backup -> swap -> restart -> healthcheck (auto-rollback)
bash deploy/backup.sh           # Backup DB and config (keeps 14 snapshots)
```

---

## ⚙️ Environment Variables (OAuth Sidecar)

| Variable | Default | Description |
| --- | --- | --- |
| `HARBOR_DB` | `/opt/harbor/data/harbor.db` | Path to Harbor SQLite database |
| `SUB2API_BASE_URL` | `https://your-sub2api.example.com` | Default sub2api server URL |
| `CPA_BASE_URL` | `https://your-cpa.example.com` | Default CPA server URL |

See [.env.example](.env.example) for main service variables.

---

## 🧪 Tests & Checks

```bash
go test -race ./...
go vet ./... && gofmt -l .
python3 -m py_compile sidecar/oauth_api.py
(cd web && npm ci && npm run build)
```

---

## 📌 Notes

- Proxy strings with spaces, newlines, or full-width colons are automatically sanitized; `socks5h://` is prepended if no scheme is given.
- Never commit `data/harbor.db`, `data/config.toml.json`, real credentials, tokens, or proxy auth strings to public repositories.
- See [CONTRIBUTING.md](CONTRIBUTING.md) for release guidelines and [CHANGELOG.md](CHANGELOG.md) for version history (Chinese).
