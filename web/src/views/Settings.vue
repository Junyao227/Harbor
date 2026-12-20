<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'

import RegionSelect from '../components/RegionSelect.vue'
import { tf, regionLabel } from '../i18n'

type Region = { code: string; zh: string; en: string }

type View = {
  api_key_masked: string
  proxy_masked: string
  has_api_key: boolean
  proxy_host: string
  proxy_count?: number
  region: string
  domain: string
  default_jobs: number
  default_wait: number
  add_password: boolean
  add_mfa: boolean
  auto_session_check: boolean
  session_check_hours: number
  session_watch_concurrency: number
  price_watch_concurrency: number
}

const v = ref<View>({
  api_key_masked: '',
  proxy_masked: '',
  has_api_key: false,
  proxy_host: '',
  region: 'RAND',
  domain: 'icloud.com',
  default_jobs: 1,
  default_wait: 5,
  add_password: true,
  add_mfa: true,
  auto_session_check: true,
  session_check_hours: 6,
  session_watch_concurrency: 5,
  price_watch_concurrency: 10,
})

const watchState = ref({
  enabled: true,
  interval_hours: 6,
  running: false,
  last_tick_at: 0,
  checked_total: 0,
  refreshed_ok: 0,
  deleted_found: 0,
  priced_ok: 0,
  failed_total: 0,
})
const watchTriggering = ref(false)

const key = ref('')
const proxy = ref('')
const msg = ref('')
const bad = ref(false)
const regions = ref<Region[]>([])

const sub2Url = ref('')
const sub2Key = ref('')
const sub2ShowKey = ref(false)
const sub2TestMsg = ref('')
const sub2TestBad = ref(false)
const sub2Testing = ref(false)

const regionHint = computed(() => {
  const r = regions.value.find((x) => x.code === v.value.region)
  return r ? regionLabel(r) : v.value.region
})

async function loadWatcher() {
  try {
    const r = await fetch('/api/accounts/session-watcher', { cache: 'no-store' })
    if (r.ok) watchState.value = await r.json()
  } catch {}
}

async function runWatcherNow() {
  watchTriggering.value = true
  try {
    await fetch('/api/accounts/session-watcher/run', { method: 'POST' })
    setTimeout(loadWatcher, 1200)
  } finally {
    watchTriggering.value = false
  }
}

async function load() {
  const r = await fetch('/api/settings')
  if (r.ok) v.value = await r.json()
  void loadWatcher()
  const rr = await fetch('/api/regions')
  if (rr.ok) {
    const j = await rr.json()
    if (Array.isArray(j.regions) && j.regions.length) regions.value = j.regions
  }
  try {
    const os = await fetch('/api/oauth/settings', { cache: 'no-store' })
    if (os.ok) {
      const oj = await os.json()
      if (oj?.settings) {
        if (oj.settings.sub2api_base_url) sub2Url.value = oj.settings.sub2api_base_url
        if (oj.settings.sub2api_api_key !== undefined) sub2Key.value = oj.settings.sub2api_api_key
      }
    }
  } catch {}
}

async function testSub2Api() {
  sub2TestMsg.value = ''
  sub2TestBad.value = false
  if (!sub2Key.value.trim()) {
    sub2TestBad.value = true
    sub2TestMsg.value = '请先输入 sub2api 后台 API Key'
    return
  }
  sub2Testing.value = true
  try {
    const r = await fetch('/api/oauth/sub2api-groups', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        base_url: sub2Url.value.trim(),
        api_key: sub2Key.value.trim(),
      }),
    })
    const j = await r.json().catch(() => ({}))
    if (!r.ok || !j.ok) {
      sub2TestBad.value = true
      sub2TestMsg.value = `连接失败：${j.error || r.status}`
    } else {
      const cnt = Array.isArray(j.groups) ? j.groups.length : 0
      sub2TestMsg.value = `连接成功 · 已获取到 ${cnt} 个分组`
    }
  } catch {
    sub2TestBad.value = true
    sub2TestMsg.value = '请求异常'
  } finally {
    sub2Testing.value = false
  }
}

async function save() {
  msg.value = ''
  bad.value = false
  const body = {
    api_key: key.value.trim(),
    proxy: proxy.value.trim(),
    region: v.value.region,
    domain: v.value.domain,
    default_jobs: v.value.default_jobs,
    default_wait: v.value.default_wait,
    add_password: v.value.add_password,
    add_mfa: v.value.add_mfa,
    auto_session_check: v.value.auto_session_check,
    session_check_hours: Number(v.value.session_check_hours) > 0 ? Number(v.value.session_check_hours) : 6,
    session_watch_concurrency: Math.min(1000, Math.max(1, Number(v.value.session_watch_concurrency) || 5)),
    price_watch_concurrency: Math.min(100, Math.max(1, Number(v.value.price_watch_concurrency) || 10)),
  }
  const r = await fetch('/api/settings', { method: 'PUT', body: JSON.stringify(body) })
  if (!r.ok) {
    bad.value = true
    const j = await r.json().catch(() => ({}))
    msg.value = j.error ?? tf('settings.saveFailed', {})
    return
  }
  v.value = await r.json()
  key.value = ''
  proxy.value = ''
  try {
    await fetch('/api/oauth/settings', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        sub2api_base_url: sub2Url.value.trim(),
        sub2api_api_key: sub2Key.value.trim(),
      }),
    })
  } catch {}
  msg.value = tf('settings.saved', {})
}

onMounted(async () => {
  await load()
  const k = localStorage.getItem('harbor_key')
  const p = localStorage.getItem('harbor_proxy')
  if (k && !k.includes('…')) key.value = k
  if (p && !p.includes('…')) proxy.value = p
})

function remember() {
  if (key.value.trim()) localStorage.setItem('harbor_key', key.value.trim())
  if (proxy.value.trim()) localStorage.setItem('harbor_proxy', proxy.value.trim())
}

function rememberSoon() {
  setTimeout(remember, 0)
}
</script>

<template>
  <div class="head">
    <div>
      <h1>{{ tf('settings.title', {}) }}</h1>
      <p>{{ tf('settings.sub', {}) }}</p>
    </div>
  </div>

  <div class="card">
    <h2>{{ tf('settings.sms', {}) }}</h2>
    <label class="f">{{ tf('settings.apiKey', {}) }}</label>
    <input
      v-model="key"
      :placeholder="v.has_api_key ? v.api_key_masked : tf('settings.apiKeyPh', {})"
      @paste="rememberSoon"
      @change="remember"
    />
    <p class="hint">{{ tf('settings.keepExisting', {}) }}</p>

    <label class="f">
      {{ tf('settings.proxy', {}) }}
      <span v-if="v.proxy_count" class="tag ok" style="margin-left: 6px; font-size: 11px">
        已配置 {{ v.proxy_count }} 个代理商轮询
      </span>
    </label>
    <textarea
      v-model="proxy"
      rows="3"
      style="width: 100%; font-family: var(--mono); font-size: 12px; resize: vertical"
      :placeholder="
        v.proxy_host
          ? `当前已保存（留空沿用）：${v.proxy_host}\n支持每行一个代理商模板自动轮询（Cliproxy / TNBProxy 等）`
          : '每行一个代理商模板，自动轮询分摊流量：\nhttp://user-region-JP-sid-abc12345-t-120:pass@us.arxlabs.io:3010\nsocks5://user-country-jp-session-abc12345:pass@gate.tnbproxy.com:12345'
      "
      @change="remember"
    ></textarea>
    <p class="hint">
      支持多代理商每行一条自动轮询，留空保存则沿用已保存代理；兼容 Cliproxy（-region-/-sid-）与 TNBProxy（-loc-/-sid-）及 -country-/-session- 等格式。
    </p>

    <label class="f">{{ tf('settings.region', {}) }}</label>
    <RegionSelect v-model="v.region" :regions="regions" />
    <p class="hint">{{ tf('settings.regionHint', {}) }} · {{ regionHint }}</p>
  </div>

  <div class="card">
    <h2>{{ tf('settings.defaults', {}) }}</h2>
    <div class="grid cols-3">
      <div>
        <label class="f">{{ tf('settings.defaultCount', {}) }}</label>
        <input v-model.number="v.default_jobs" type="number" min="1" />
      </div>
      <div>
        <label class="f">{{ tf('settings.defaultDelay', {}) }}</label>
        <input v-model.number="v.default_wait" type="number" min="0" />
      </div>
      <div>
        <label class="f">{{ tf('work.domain', {}) }}</label>
        <select v-model="v.domain">
          <option>icloud.com</option>
          <option>gmail.com</option>
          <option>outlook.com</option>
        </select>
      </div>
    </div>
    <div class="check">
      <label class="switch">
        <input v-model="v.add_password" type="checkbox" />
        <span class="track"></span><span>{{ tf('settings.addPassword', {}) }}</span>
      </label>
    </div>
    <div class="check">
      <label class="switch">
        <input v-model="v.add_mfa" type="checkbox" />
        <span class="track"></span><span>{{ tf('settings.addMFA', {}) }}</span>
      </label>
    </div>
  </div>

  <div class="card">
    <h2>sub2api 后台配置</h2>
    <label class="f">sub2api 地址</label>
    <input v-model="sub2Url" type="text" placeholder="https://your-sub2api.example.com" />

    <label class="f">sub2api 后台 API Key</label>
    <div class="row" style="gap: 8px">
      <input
        v-model="sub2Key"
        :type="sub2ShowKey ? 'text' : 'password'"
        placeholder="输入 Admin API Key"
        style="flex: 1"
      />
      <button class="btn-ghost" type="button" @click="sub2ShowKey = !sub2ShowKey">
        {{ sub2ShowKey ? '隐藏' : '显示' }}
      </button>
      <button class="btn-plain" type="button" :disabled="sub2Testing" @click="testSub2Api">
        {{ sub2Testing ? '测试中…' : '测试连接' }}
      </button>
    </div>
    <p
      v-if="sub2TestMsg"
      style="margin-top: 8px; font-size: 12px"
      :style="{ color: sub2TestBad ? 'var(--danger)' : 'var(--ok)' }"
    >
      {{ sub2TestMsg }}
    </p>
    <p class="hint">与「授权登录」页的导出设置共用，点击下方保存按钮一并保存。</p>
  </div>

  <div class="card">
    <div class="row" style="justify-content: space-between; margin-bottom: 6px">
      <h2 style="margin: 0">定时会话巡检与自动查优惠价</h2>
      <button class="btn-plain" type="button" :disabled="watchTriggering" @click="runWatcherNow">
        {{ watchTriggering || watchState.running ? '巡检中…' : '立即巡检一批' }}
      </button>
    </div>
    <div class="check" style="margin-top: 8px">
      <label class="switch">
        <input v-model="v.auto_session_check" type="checkbox" />
        <span class="track"></span>
        <span>开启后台自动定时检查账号会话（失效自动重登 · 命中已删除自动归类 · 刷新成功自动查优惠价）</span>
      </label>
    </div>
    <div class="grid cols-3" style="margin-top: 10px">
      <div>
        <label class="f">单账号自动检查间隔（小时）</label>
        <input v-model.number="v.session_check_hours" type="number" min="0.5" step="0.5" placeholder="6" />
      </div>
      <div>
        <label class="f">定时会话巡检并发（1–1000）</label>
        <input v-model.number="v.session_watch_concurrency" type="number" min="1" max="1000" placeholder="5" />
      </div>
      <div>
        <label class="f">自动查优惠价并发（1–100）</label>
        <input v-model.number="v.price_watch_concurrency" type="number" min="1" max="100" placeholder="10" />
      </div>
    </div>
    <p class="hint">
      每个账号独立计算上次检查/刷新时间，超过设定小时数（默认 6 小时）自动检查；若会话失效或未刷新则自动重登，遇到账号已删除自动移入「已删除」页，会话有效或刷新成功后自动查优惠价。
    </p>
    <div class="row" style="gap: 12px; margin-top: 8px; font-size: 12px; color: var(--muted)">
      <span>状态：{{ watchState.running ? '巡检运行中' : watchState.enabled ? '定时待命中' : '已关闭' }}</span>
      <span>已检：{{ watchState.checked_total }}</span>
      <span style="color: var(--ok)">刷新成功：{{ watchState.refreshed_ok }}</span>
      <span style="color: var(--ok)">查价更新：{{ watchState.priced_ok }}</span>
      <span style="color: var(--danger)">识别已删除：{{ watchState.deleted_found }}</span>
      <span>失败：{{ watchState.failed_total }}</span>
    </div>
  </div>

  <div class="row">
    <button class="btn-primary" @click="save">{{ tf('settings.save', {}) }}</button>
    <span v-if="msg" :style="{ color: bad ? 'var(--danger)' : 'var(--ok)' }">{{ msg }}</span>
  </div>
</template>
