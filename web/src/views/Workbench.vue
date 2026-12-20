<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'

import RegionSelect from '../components/RegionSelect.vue'
import { tf, regionLabel } from '../i18n'
import { ensureLive, loadBalance, useLive, clearLogs } from '../live'

type Region = { code: string; zh: string; en: string }

const form = ref({ count: 1, threads: 1, delay: 5, domain: 'icloud.com', auto_enqueue: true })
const addPhone = ref(false)
const customMails = ref(localStorage.getItem('harbor_custom_mails') || '')
const aliasEnabled = ref(localStorage.getItem('harbor_alias_enabled') === '1')
const customAvailStats = ref<{ orig: number; alias: number; total: number } | null>(null)
const customCleanInfo = ref('')
const customCleaning = ref(false)
let customCleanTimer: number | undefined
let customLivePollTimer: number | undefined
const { stat, items, logs, balance } = useLive()
const err = ref('')
const region = ref('RAND')
const regions = ref<Region[]>([])
const regionBusy = ref(false)

const isCustomDomain = computed(() => form.value.domain === 'custom')
const parsedCustomCount = computed(() => {
  const seen = new Set<string>()
  for (const rawLine of customMails.value.split('\n')) {
    const s = rawLine.trim()
    if (!s || s.startsWith('#')) continue
    let email = ''
    let url = ''
    if (s.includes('----')) {
      const idx = s.indexOf('----')
      email = s.slice(0, idx).trim()
      url = s.slice(idx + 4).trim()
    } else if (s.includes('|')) {
      const idx = s.indexOf('|')
      email = s.slice(0, idx).trim()
      url = s.slice(idx + 1).trim()
    } else if (/^https?:\/\//i.test(s)) {
      url = s
      const m = s.match(/[?&](?:e|email)=([^&]+)/i)
      if (m) email = decodeURIComponent(m[1]).split(':')[0].trim()
    } else {
      const parts = s.replace(/,/g, ' ').split(/\s+/).filter(Boolean)
      if (parts.length >= 2) {
        email = parts[0].trim()
        url = parts[1].trim()
      }
    }
    if (email.includes('@') && /^https?:\/\//i.test(url)) {
      seen.add(email.toLowerCase())
    }
  }
  return seen.size
})

async function cleanCustomMails(manual = false) {
  const raw = customMails.value
  if (!raw.trim()) {
    customCleanInfo.value = ''
    customAvailStats.value = null
    return
  }
  if (customCleaning.value) return
  customCleaning.value = true
  try {
    const r = await fetch('/api/run/custom-check', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ custom_mails: raw, alias_enabled: aliasEnabled.value }),
    })
    if (!r.ok) return
    const j = await r.json()
    const dup = Number(j.dup_removed || 0)
    const exist = Number(j.existing_removed || 0)
    const inv = Number(j.invalid_removed || 0)
    const rem = Number(j.remaining || 0)
    const orig = Number(j.orig_available ?? rem)
    const alias = Number(j.alias_available ?? 0)
    customAvailStats.value = { orig, alias, total: rem }
    if (dup > 0 || exist > 0 || inv > 0 || (typeof j.cleaned_text === 'string' && j.cleaned_text !== raw.trim())) {
      if (customMails.value === raw && typeof j.cleaned_text === 'string') {
        customMails.value = j.cleaned_text
        try {
          localStorage.setItem('harbor_custom_mails', j.cleaned_text)
        } catch {
          /* 忽略 */
        }
      }
    }
    const notes: string[] = []
    if (dup > 0) notes.push(`去重 ${dup}`)
    if (exist > 0) notes.push(`移除在库 ${exist}`)
    if (inv > 0) notes.push(`忽略无效 ${inv}`)
    if (notes.length) {
      customCleanInfo.value = '已自动' + notes.join(' · ')
    } else if (manual) {
      customCleanInfo.value = '无重复或在库账号'
    }
    if (rem > 0 && !stat.value.running && form.value.count > rem) {
      form.value.count = rem
    }
  } catch {
    /* 忽略 */
  } finally {
    customCleaning.value = false
  }
}

function scheduleCustomClean() {
  if (customCleanTimer) window.clearTimeout(customCleanTimer)
  customCleanTimer = window.setTimeout(() => {
    if (isCustomDomain.value) void cleanCustomMails(false)
  }, 450)
}

watch(customMails, (val) => {
  try {
    localStorage.setItem('harbor_custom_mails', val)
  } catch {
    /* 忽略 */
  }
  if (isCustomDomain.value) {
    scheduleCustomClean()
  }
})

watch(aliasEnabled, (val) => {
  try {
    localStorage.setItem('harbor_alias_enabled', val ? '1' : '0')
  } catch {
    /* 忽略 */
  }
  if (isCustomDomain.value && customMails.value.trim()) {
    void cleanCustomMails(false)
  } else {
    customAvailStats.value = null
  }
})

watch(
  () => form.value.domain,
  (d) => {
    if (d === 'custom' && customMails.value.trim()) {
      void cleanCustomMails(false)
    }
  },
)

watch(
  () => [stat.value.ok, stat.value.running] as const,
  ([ok, running], [prevOk, prevRunning]) => {
    if (!isCustomDomain.value || !customMails.value.trim()) return
    if (ok > (prevOk || 0) || (prevRunning && !running)) {
      void cleanCustomMails(false)
    }
  },
)

const canStart = computed(() => !stat.value.running)

let localLogSeq = 1000000
function addLog(t: string, m: string) {
  logs.value = [{ _id: ++localLogSeq, t, m }, ...logs.value].slice(0, 200)
}

async function refreshStat() {
  try {
    const r = await fetch('/api/run/stat', { cache: 'no-store' })
    if (r.ok) {
      const j = await r.json()
      const total = Number(j?.total || 0)
      const done = Number(j?.done || 0)
      const in_flight = Number(j?.in_flight || 0)
      const remaining = typeof j?.remaining === 'number' ? j.remaining : Math.max(0, total - done - in_flight)
      const ok = Number(j?.ok || 0)
      const pOk = Number(j?.phone_ok || 0)
      const pFail = Number(j?.phone_fail || 0)
      const pDone = pOk + pFail
      stat.value = {
        running: !!j?.running,
        mfa_running: !!j?.mfa_running,
        total,
        done,
        in_flight,
        remaining,
        ok,
        fail: Number(j?.fail || 0),
        rate: typeof j?.rate === 'number' ? j.rate : done > 0 ? (ok * 100) / done : 0,
        phone_ok: pOk,
        phone_fail: pFail,
        phone_done: pDone,
        phone_rate: typeof j?.phone_rate === 'number' ? j.phone_rate : pDone > 0 ? (pOk * 100) / pDone : 0,
      }
    }
  } catch {
    /* 忽略 */
  }
}

async function loadRegion() {
  try {
    const r = await fetch('/api/regions')
    if (r.ok) {
      const j = await r.json()
      if (Array.isArray(j.regions) && j.regions.length) regions.value = j.regions
    }
    const rs = await fetch('/api/settings')
    if (rs.ok) {
      const s = await rs.json()
      if (s.region) region.value = s.region
      addPhone.value = !!s.add_phone
    }
  } catch {
    /* 忽略 */
  }
}

// 切换地区即写回设置，代理串由后端改写
async function changeRegion(code?: string) {
  if (typeof code === 'string' && code) region.value = code
  regionBusy.value = true
  try {
    const rs = await fetch('/api/settings')
    const cur = rs.ok ? await rs.json() : {}
    await fetch('/api/settings', {
      method: 'PUT',
      body: JSON.stringify({
        region: region.value,
        domain: cur.domain,
        default_jobs: cur.default_jobs,
        default_wait: cur.default_wait,
        add_password: cur.add_password,
        add_mfa: cur.add_mfa,
      }),
    })
    const picked = regions.value.find((x) => x.code === region.value)
    const label = picked ? regionLabel(picked) : region.value
    addLog(new Date().toTimeString().slice(0, 8), tf('work.regionChanged', { region: label }))
    await loadBalance()
  } finally {
    regionBusy.value = false
  }
}

async function toggleAddPhone() {
  try {
    await fetch('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ add_phone: addPhone.value }),
    })
    addLog(
      new Date().toTimeString().slice(0, 8),
      addPhone.value ? '已开启异步 add-phone（Q6 绑定手机号）' : '已关闭异步 add-phone',
    )
  } catch {
    /* 忽略 */
  }
}

async function start() {
  err.value = ''
  if (isCustomDomain.value && parsedCustomCount.value === 0) {
    err.value = '请先在下方输入框中导入至少一条有效邮箱（格式：邮箱----取码链接）'
    return
  }
  clearLogs()
  const payload = isCustomDomain.value
    ? { ...form.value, custom_mails: customMails.value, alias_enabled: aliasEnabled.value }
    : form.value
  const r = await fetch('/api/run/start', { method: 'POST', body: JSON.stringify(payload) })
  if (!r.ok) {
    const j = await r.json().catch(() => ({}))
    err.value = j.error ?? tf('work.startFailed', {})
    return
  }
  await refreshStat()
}

async function stop() {
  await fetch('/api/run/stop', { method: 'POST' })
}

onMounted(() => {
  ensureLive()
  loadRegion()
  if (isCustomDomain.value && customMails.value.trim()) {
    void cleanCustomMails(false)
  }
  customLivePollTimer = window.setInterval(() => {
    if (isCustomDomain.value && stat.value.running && customMails.value.trim()) {
      void cleanCustomMails(false)
    }
  }, 2500)
})

onUnmounted(() => {
  if (customLivePollTimer) {
    window.clearInterval(customLivePollTimer)
    customLivePollTimer = undefined
  }
})
</script>

<template>
  <div class="head">
    <div>
      <h1>{{ tf('work.title', {}) }}</h1>
      <p>{{ tf('work.sub', {}) }}</p>
    </div>
    <div class="row">
      <button class="btn-primary" :disabled="!canStart" @click="start">{{ tf('work.start', {}) }}</button>
      <button class="btn-plain" :disabled="canStart" @click="stop">{{ tf('work.stop', {}) }}</button>
    </div>
  </div>

  <p v-if="err" class="hint" style="color: var(--danger)">{{ err }}</p>

  <div class="stats" style="grid-template-columns: repeat(5, minmax(0, 1fr))">
    <div class="stat">
      <span>{{ tf('work.balance', {}) }}</span>
      <b style="font-size: 22px">{{ balance }}</b>
    </div>
    <div class="stat">
      <span>邮箱进度（本批 {{ stat.total }}）</span>
      <div style="margin-top: 4px; font-size: 14px; line-height: 1.5">
        <div>正在使用 <b style="font-size: 18px; color: var(--accent)">{{ stat.in_flight }}</b> 个</div>
        <div>剩余未用 <b style="font-size: 18px">{{ stat.remaining }}</b> 个</div>
      </div>
    </div>
    <div class="stat ok">
      <span>成功（注册 / 接码）</span>
      <div style="margin-top: 4px; font-size: 14px; line-height: 1.5">
        <div>注册成功 <b style="font-size: 18px">{{ stat.ok }}</b> 个</div>
        <div>接码成功 <b style="font-size: 18px">{{ stat.phone_ok }}</b> 个</div>
      </div>
    </div>
    <div class="stat bad">
      <span>失败（注册 / 接码）</span>
      <div style="margin-top: 4px; font-size: 14px; line-height: 1.5">
        <div>注册失败 <b style="font-size: 18px">{{ stat.fail }}</b> 个</div>
        <div>接码失败 <b style="font-size: 18px">{{ stat.phone_fail }}</b> 个</div>
      </div>
    </div>
    <div class="stat">
      <span>成功率（按账号）</span>
      <div style="margin-top: 4px; font-size: 14px; line-height: 1.5">
        <div>注册 <b style="font-size: 18px">{{ (Number(stat.rate) || 0).toFixed(1) }}%</b></div>
        <div>接码 <b style="font-size: 18px">{{ (Number(stat.phone_rate) || 0).toFixed(1) }}%</b></div>
      </div>
    </div>
  </div>

  <div class="card">
    <h2>{{ tf('work.params', {}) }}</h2>
    <div class="grid cols-3">
      <div>
        <label class="f">{{ tf('work.count', {}) }}</label>
        <input v-model.number="form.count" type="number" min="1" />
      </div>
      <div>
        <label class="f">{{ tf('work.threads', {}) }}</label>
        <input v-model.number="form.threads" type="number" min="1" max="1000" />
      </div>
      <div>
        <label class="f">{{ tf('work.delay', {}) }}</label>
        <input v-model.number="form.delay" type="number" min="0" />
      </div>
    </div>
    <div class="grid cols-2">
      <div>
        <label class="f">{{ tf('work.domain', {}) }}</label>
        <select v-model="form.domain">
          <option value="icloud.com">icloud.com</option>
          <option value="gmail.com">gmail.com</option>
          <option value="outlook.com">outlook.com</option>
          <option value="custom">自定义邮箱</option>
        </select>
      </div>
      <div>
        <label class="f">
          {{ tf('work.region', {}) }}
          <span v-if="regionBusy" class="muted"> · {{ tf('work.regionBusy', {}) }}</span>
        </label>
        <RegionSelect
          v-model="region"
          :regions="regions"
          :disabled="regionBusy || stat.running"
          @select="changeRegion"
        />
      </div>
    </div>
    <div v-if="isCustomDomain" style="margin-top: 12px">
      <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; margin-bottom: 6px">
        <label class="f" style="margin: 0">
          自定义邮箱导入（不走 smsbower，每行一条：邮箱----取码链接）
          <span class="tag" :class="{ ok: (customAvailStats ? customAvailStats.total : parsedCustomCount) > 0 }" style="margin-left: 8px">
            <template v-if="aliasEnabled && customAvailStats">
              可用 {{ customAvailStats.total }} 条（原 {{ customAvailStats.orig }} + 别名 {{ customAvailStats.alias }}）
            </template>
            <template v-else-if="aliasEnabled">
              可用 {{ parsedCustomCount * 2 }} 条（原 {{ parsedCustomCount }} + 别名 {{ parsedCustomCount }}）
            </template>
            <template v-else>
              可用 {{ customAvailStats ? customAvailStats.total : parsedCustomCount }} 条
            </template>
          </span>
          <span v-if="stat.running || stat.in_flight > 0" class="tag ok" style="margin-left: 6px">
            正在使用 {{ stat.in_flight }} · 剩余未用 {{ stat.remaining }}
          </span>
          <span v-if="customCleanInfo" class="muted" style="margin-left: 8px; font-size: 12px">
            {{ customCleanInfo }}
          </span>
        </label>
        <div style="display: flex; align-items: center; gap: 6px">
          <button
            v-if="customMails"
            type="button"
            class="btn-plain"
            style="padding: 2px 10px; font-size: 12px"
            :disabled="stat.running || customCleaning"
            @click="cleanCustomMails(true)"
          >
            {{ customCleaning ? '过滤中…' : '去重/过滤在库' }}
          </button>
          <button
            v-if="customMails"
            type="button"
            class="btn-plain"
            style="padding: 2px 10px; font-size: 12px"
            :disabled="stat.running"
            @click="customMails = ''; customCleanInfo = ''"
          >
            清空
          </button>
        </div>
      </div>
      <textarea
        v-model="customMails"
        rows="4"
        :disabled="stat.running"
        placeholder="example@icloud.com----https://api.example.com/m?f=html&e=example@icloud.com:token"
        style="width: 100%; box-sizing: border-box; font-family: var(--mono, monospace); font-size: 12px; line-height: 1.5; padding: 10px 12px; border-radius: 8px; border: 1px solid var(--line, #2a2d35); background: var(--bg-2, #14161b); color: var(--fg, #e6e8ec); resize: vertical"
      ></textarea>
      <div class="check" style="margin-top: 8px">
        <label class="switch">
          <input v-model="aliasEnabled" type="checkbox" :disabled="stat.running" />
          <span class="track"></span>
          <span>开启邮箱裂变（自动为每个邮箱增加 1 个 +别名，同源邮箱自动串行收码防冲突）</span>
        </label>
      </div>
    </div>
    <div class="check">
      <label class="switch">
        <input v-model="form.auto_enqueue" type="checkbox" />
        <span class="track"></span>
        <span>{{ tf('work.autoEnqueue', {}) }}</span>
      </label>
    </div>
    <div class="check" style="margin-top: 8px">
      <label class="switch">
        <input v-model="addPhone" type="checkbox" :disabled="stat.running" @change="toggleAddPhone" />
        <span class="track"></span>
        <span>启用异步 add-phone（Q5 绑完双因子后自动进入 Q6 取号绑手机，失败自动退费换号重试）</span>
      </label>
    </div>
    <p class="hint">{{ tf('work.hint', {}) }}</p>
  </div>

  <div class="split" style="grid-template-columns: repeat(2, minmax(0, 1fr))">
    <div class="card" style="min-width: 0; overflow: hidden">
      <h2>
        {{ tf('work.logs', {}) }}
        <span class="muted" style="font-weight: 400; margin-left: 8px">{{ tf('work.newestFirst', {}) }}</span>
      </h2>
      <div class="log" style="height: 300px">
        <div v-for="l in logs" :key="l._id" v-memo="[l.t, l.m]" class="l">
          <span class="t">{{ l.t }}</span><span class="m">{{ l.m }}</span>
        </div>
        <p v-if="!logs.length" class="empty">{{ tf('work.logEmpty', {}) }}</p>
      </div>
    </div>

    <div class="card" style="min-width: 0; overflow: hidden">
      <h2>{{ tf('work.items', {}) }}</h2>
      <div class="items-scroll" style="overflow-x: hidden; overflow-y: auto">
        <table class="work-items-table">
          <thead>
            <tr>
              <th style="width: 36%">{{ tf('work.col.email', {}) }}</th>
              <th style="width: 23%">{{ tf('work.col.ip', {}) }}</th>
              <th style="width: 27%">{{ tf('work.col.stage', {}) }}</th>
              <th style="width: 14%; text-align: right">{{ tf('work.col.state', {}) }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(it, idx) in items" :key="it.email || ('row-' + idx)" v-memo="[it.stage, it.state, it.note, it.ip]">
              <td class="mono cell-clip" :title="it.email || ''">{{ it.email || '—' }}</td>
              <td class="mono cell-clip" :title="it.ip || ''">{{ it.ip || '—' }}</td>
              <td class="muted cell-clip" :title="it.note ? `${it.stage} · ${it.note}` : it.stage">
                {{ it.stage }}<span v-if="it.note"> · {{ it.note }}</span>
              </td>
              <td style="text-align: right; white-space: nowrap">
                <span class="tag" :class="{ ok: it.state === 'ok', bad: it.state === 'fail', run: it.state === 'running' }">
                  {{ it.state === 'ok' ? tf('work.state.ok', {}) : it.state === 'fail' ? tf('work.state.fail', {}) : tf('work.state.running', {}) }}
                </span>
              </td>
            </tr>
            <tr v-if="!items.length"><td colspan="4" class="empty">{{ tf('work.itemsEmpty', {}) }}</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<style scoped>
.work-items-table {
  width: 100%;
  table-layout: fixed;
  border-collapse: collapse;
}
.work-items-table .cell-clip {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
