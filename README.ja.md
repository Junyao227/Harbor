<div align="center">

# ⚓ Harbor

**OpenAI / ChatGPT 一括アカウント作成・プロトコル再ログイン・OAuth 認証・sub2api / CPA エクスポートワークベンチ**

[简体中文](README.md) · [English](README.en.md) · **日本語** · [한국어](README.ko.md)

[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![Vue 3](https://img.shields.io/badge/Vue-3%20%2B%20Vite-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white)](https://vuejs.org/)
[![Python](https://img.shields.io/badge/Sidecar-Python%203%20%2B%20curl__cffi-3776AB?style=flat-square&logo=python&logoColor=white)](https://github.com/lexiforest/curl_cffi)
[![SQLite](https://img.shields.io/badge/Storage-SQLite%20WAL-003B57?style=flat-square&logo=sqlite&logoColor=white)](https://sqlite.org/)

Go 単一バイナリサーバー + Vue 3 フロントエンド + Python 純粋プロトコル OAuth / 再ログインサイドカー

<br />

<a href="https://api.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner.jpg" alt="スポンサーバナー - API リレー" width="100%" />
</a>

<br />

<a href="https://store.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner-faka.jpg" alt="スポンサーバナー - ストア" width="100%" />
</a>

</div>

---

## ✨ 主な機能

- **一括作成と非同期 2FA キュー**: 数量・同時実行数・間隔・ドメイン・カスタムメールインポート・出口リージョン（**11 か国ランダムローテーション `MULTI`**: US, MX, JP, VN, IN, AU, DE, FR, NL, BR, PH）に対応。パスワード・OTP 再認証リトライ付きで TOTP を自動設定。
- **SMS / プロモーション国別統計**: **SMS 国別集計** と **プロモーション国別集計（`/promo-stats`）** を分離。プロモ率・0 円トライアル率・Plus 無料率など全列ソートと 11 か国フィルタに対応。
- **プロキシ通信量の削減**: カスタムメール取得を直接接続化、価格自動チェックを 24 時間間隔 + 401/失敗時 20 分バックオフに変更、プロキシ疎通確認は最大 2 回かつ `403 / 407` で即停止。
- **プロモーション画面の AT 更新とフィルタ**: **AT 更新＋プロモ再取得** / **プロモ再取得** ボタンを追加し、`free` 以外のプランを自動除外。
- **ブラウザ不要の純粋 HTTP OAuth 認証**: `curl_cffi`（`chrome136` TLS フィンガープリント）で **1 / 3 / 5 / 10 / 20 スレッド**の並列認証を実現。
- **厳格な 1 アカウント 1 IP**: `-sid-XXXXXXXX` / `-session-` / `-region-XX` を自動ローテーション。
- **sub2api / CPA エクスポートとワンクリック送信**: `sub2api-data v1` JSON（`adm_sc_...` スコープキーでの一括登録対応）および `CPA (CLIProxyAPI)` JSON / ZIP 出力。
- **アカウント画面の並列プロトコル再ログイン**: リアルタイムの色付き 1/6～6/6 ログと `sid` 表示付き。

---

## 📸 WebUI スクリーンショット

> 以下の画像はすべて匿名化されたデモデータを使用しています。

| LINUX DO OAuth ログイン画面 | ワークベンチ（11 か国ローテーション） |
| :---: | :---: |
| ![Login](docs/assets/screenshots/login.png) | ![Workbench](docs/assets/screenshots/workbench.png) |

| アカウント管理（2FA・プロモ・再ログイン） | プロモーション国別集計 |
| :---: | :---: |
| ![Accounts](docs/assets/screenshots/accounts.png) | ![Promo Country Stats](docs/assets/screenshots/promo-stats.png) |

<p align="center">
  <b>OAuth 認証ログイン & sub2api / CPA エクスポート</b><br />
  <img src="docs/assets/screenshots/oauth.png" alt="OAuth Export" width="88%" />
</p>

---

## 🚀 クイックスタート

```bash
# 1) Go バックエンド (127.0.0.1:1321)
go run ./cmd/harbor -data ./data

# 2) Python OAuth / 再ログインサイドカー (127.0.0.1:1324)
pip install curl_cffi
HARBOR_DB=./data/harbor.db python3 sidecar/oauth_api.py

# 3) フロントエンド開発サーバー (5273)
cd web && npm install && npm run dev
```

### 本番ビルド

```bash
(cd web && npm install && npm run build)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o harbor ./cmd/harbor
# または
VERSION=v1.3.0 bash deploy/build.sh
```

---

## 🧪 テスト

```bash
go test -race ./...
go vet ./... && gofmt -l .
python3 -m py_compile sidecar/oauth_api.py
(cd web && npm ci && npm run build)
```

---

## 📌 注意事項

- `data/harbor.db`、`data/config.toml.json`、実際の認証情報・トークン・プロキシ情報を公開リポジトリにコミットしないでください。
- 変更履歴は [CHANGELOG.md](CHANGELOG.md)、貢献ガイドは [CONTRIBUTING.md](CONTRIBUTING.md) を参照してください。
