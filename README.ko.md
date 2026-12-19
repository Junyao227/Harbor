<div align="center">

# ⚓ Harbor

**OpenAI / ChatGPT 일괄 계정 생성 · 프로토콜 재로그인 · OAuth 인증 · sub2api / CPA 내보내기 워크벤치**

[简体中文](README.md) · [English](README.en.md) · [日本語](README.ja.md) · **한국어**

[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![Vue 3](https://img.shields.io/badge/Vue-3%20%2B%20Vite-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white)](https://vuejs.org/)
[![Python](https://img.shields.io/badge/Sidecar-Python%203%20%2B%20curl__cffi-3776AB?style=flat-square&logo=python&logoColor=white)](https://github.com/lexiforest/curl_cffi)
[![SQLite](https://img.shields.io/badge/Storage-SQLite%20WAL-003B57?style=flat-square&logo=sqlite&logoColor=white)](https://sqlite.org/)

Go 단일 바이너리 백엔드 + Vue 3 프론트엔드 + Python 순수 프로토콜 OAuth / 재로그인 사이드카

<br />

<a href="https://api.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner.jpg" alt="스폰서 배너 - API 릴레이" width="100%" />
</a>

<br />

<a href="https://store.chixiaotao.cn/" target="_blank" rel="noopener noreferrer">
  <img src="docs/assets/sponsor-banner-faka.jpg" alt="스폰서 배너 - 스토어" width="100%" />
</a>

</div>

---

## ✨ 주요 기능

- **일괄 생성 및 비동기 2FA 큐**: 수량, 동시성, 간격, 도메인, 커스텀 메일 가져오기, 출구 국가(**11개국 랜덤 로테이션 `MULTI`**: US, MX, JP, VN, IN, AU, DE, FR, NL, BR, PH) 지원. 비밀번호/OTP 재인증 재시도를 포함한 자동 TOTP 바인딩.
- **인증/프로모션 국가 통계**: **SMS 국가 집계**와 **프로모션 국가 집계(`/promo-stats`)** 화면 분리. 프로모션율, 0원 체험율, Plus 무료율 전체 컬럼 정렬 및 11개국 필터 지원.
- **프록시 트래픽 절감**: 커스텀 메일 직접 연결 조회, 자동 가격 확인 24시간 주기 + 401/실패 20분 백오프, 프록시 탐침 최대 2회 및 `403 / 407` 즉시 중단.
- **프로모션 탭 AT 갱신 및 필터링**: **AT 갱신 및 프로모션 새로고침** / **프로모션 새로고침** 버튼 제공, `free` 외 플랜 자동 제외.
- **브라우저 없는 순수 HTTP OAuth 로그인**: `curl_cffi`(`chrome136` TLS 지문) 기반으로 **1 / 3 / 5 / 10 / 20 스레드** 병렬 인증 지원.
- **엄격한 1계정 1IP**: `-sid-XXXXXXXX` / `-session-` / `-region-XX` 자동 로테이션.
- **sub2api / CPA 내보내기 및 원클릭 연동**: `sub2api-data v1` JSON(`adm_sc_...` 스코프 키 지원) 및 `CPA (CLIProxyAPI)` JSON / ZIP 출력.
- **계정 페이지 병렬 프로토콜 재로그인**: 실시간 컬러 1/6~6/6 로그 및 프록시 `sid` 표시.

---

## 📸 WebUI 스크린샷

> 아래 스크린샷은 모두 익명화된 데모 데이터를 사용했습니다.

| LINUX DO OAuth 로그인 화면 | 워크벤치 (11개국 로테이션) |
| :---: | :---: |
| ![Login](docs/assets/screenshots/login.png) | ![Workbench](docs/assets/screenshots/workbench.png) |

| 계정 관리 (2FA / 프로모션 / 재로그인) | 프로모션 국가 통계 |
| :---: | :---: |
| ![Accounts](docs/assets/screenshots/accounts.png) | ![Promo Country Stats](docs/assets/screenshots/promo-stats.png) |

<p align="center">
  <b>OAuth 인증 로그인 및 sub2api / CPA 내보내기</b><br />
  <img src="docs/assets/screenshots/oauth.png" alt="OAuth Export" width="88%" />
</p>

---

## 🚀 빠른 시작

```bash
# 1) Go 백엔드 (127.0.0.1:1321)
go run ./cmd/harbor -data ./data

# 2) Python OAuth / 재로그인 사이드카 (127.0.0.1:1324)
pip install curl_cffi
HARBOR_DB=./data/harbor.db python3 sidecar/oauth_api.py

# 3) 프론트엔드 개발 서버 (5273)
cd web && npm install && npm run dev
```

### 프로덕션 빌드

```bash
(cd web && npm install && npm run build)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o harbor ./cmd/harbor
# 또는
VERSION=v1.3.0 bash deploy/build.sh
```

---

## 🧪 테스트

```bash
go test -race ./...
go vet ./... && gofmt -l .
python3 -m py_compile sidecar/oauth_api.py
(cd web && npm ci && npm run build)
```

---

## 📌 주의사항

- `data/harbor.db`, `data/config.toml.json`, 실제 계정 정보/토큰/프록시 자격 증명은 절대 공개 저장소에 커밋하지 마세요.
- 변경 내역은 [CHANGELOG.md](CHANGELOG.md), 기여 가이드는 [CONTRIBUTING.md](CONTRIBUTING.md)를 참고하세요.
