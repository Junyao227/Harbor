<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'

import { useRouter } from 'vue-router'

import { t, tf } from '../i18n'

type Acc = {
  id: number
  email: string
  password: string
  secret: string
  mfa_state: string
  attempts: number
  error: string
  created_at: number
  price_country: string
  price_currency: string
  price_plus: number
  price_pro: number
  price_at: number
  session_at: number
}

const kind = ref<'mfa' | 'plain'>('mfa')
const page = ref(1)
const size = ref(20)
const q = ref('')
const router = useRouter()
const rows = ref<Acc[]>([])
const total = ref(0)
const pages = ref(1)
const picked = ref<Set<number>>(new Set())
const busy = ref(false)
const msg = ref('')

const allPicked = computed(
  () => rows.value.length > 0 && rows.value.every((r) => picked.value.has(r.id)),
)

// 请求序号，晚到的旧响应不覆盖新结果
let seq = 0

async function load() {
  const mine = ++seq
  const u = `/api/accounts?kind=${kind.value}&page=${page.value}&size=${size.value}&q=${encodeURIComponent(q.value)}`
  const r = await fetch(u)
  if (!r.ok || mine !== seq) return
  const j = await r.json()
  if (mine !== seq) return
  rows.value = j.items ?? []
  total.value = j.total ?? 0
  pages.value = j.pages ?? 1
  if (page.value > pages.value && pages.value > 0) page.value = pages.value
}

async function copy(text: string, labelKey: string) {
  if (!text) return
  const note = tf('acc.copied', { label: tf(labelKey, {}) })
  try {
    await navigator.clipboard.writeText(text)
    toast(note)
  } catch {
    // 非安全上下文时退回旧接口
    const ta = document.createElement('textarea')
    ta.value = text
    document.body.appendChild(ta)
    ta.select()
    document.execCommand('copy')
    ta.remove()
    toast(note)
  }
}

let toastTimer: number | null = null
function toast(text: string) {
  msg.value = text
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = window.setTimeout(() => (msg.value = ''), 1800)
}

// 动态码现算，点击即取即复制
async function copyCode(r: Acc) {
  const resp = await fetch(`/api/accounts/${r.id}/code`)
  if (!resp.ok) {
    const j = await resp.json().catch(() => ({}))
    toast(j.error ?? t('acc.codeFailed'))
    return
  }
  const j = await resp.json()
  await copy(j.code, 'acc.copiedCode')
}

function copyAll(r: Acc) {
  const parts = [r.email, r.password]
  if (kind.value === 'mfa' && r.secret) parts.push(r.secret)
  copy(parts.filter(Boolean).join('----'), 'acc.copiedRow')
}

function toggle(id: number) {
  const s = new Set(picked.value)
  s.has(id) ? s.delete(id) : s.add(id)
  picked.value = s
}

function toggleAll() {
  const s = new Set(picked.value)
  if (allPicked.value) rows.value.forEach((r) => s.delete(r.id))
  else rows.value.forEach((r) => s.add(r.id))
  picked.value = s
}

async function selectAllPages() {
  const r = await fetch('/api/accounts/select', {
    method: 'POST',
    body: JSON.stringify({ kind: kind.value, q: q.value }),
  })
  if (!r.ok) return
  const j = await r.json()
  picked.value = new Set<number>(j.ids ?? [])
  msg.value = tf('acc.selected', { n: j.total })
}

// 查优惠价：选中就查选中的，没选就查全部
async function checkPrice() {
  busy.value = true
  try {
    const ids = [...picked.value]
    const r = await fetch('/api/accounts/price', {
      method: 'POST',
      body: JSON.stringify({ ids, all: ids.length === 0 }),
    })
    if (!r.ok) {
      const j = await r.json().catch(() => ({}))
      toast(j.error ?? t('acc.priceFailed'))
      return
    }
    const j = await r.json()
    toast(tf('acc.priced', { n: j.ok }))
    await load()
  } finally {
    busy.value = false
  }
}

// 刷新会话：用账号自己的密码+双因子登录，取 /api/auth/session
async function refreshSession() {
  busy.value = true
  try {
    const ids = [...picked.value]
    const r = await fetch('/api/accounts/session', {
      method: 'POST',
      body: JSON.stringify({ ids, all: ids.length === 0 }),
    })
    if (!r.ok) {
      const j = await r.json().catch(() => ({}))
      toast(j.error ?? tf('acc.sessionDone', { n: 0, f: 0 }))
      return
    }
    const j = await r.json()
    toast(tf('acc.sessionDone', { n: j.ok, f: j.failed }))
    await load()
  } finally {
    busy.value = false
  }
}

// 价格显示：货币符号 + 金额，附优惠标记
function priceText(r: Acc) {
  if (!r.price_at) return ''
  const n = r.price_plus.toLocaleString(undefined, { maximumFractionDigits: 2 })
  return `${r.price_currency} ${n}`
}

function clearPicked() {
  picked.value = new Set()
  msg.value = ''
}

async function exportTxt() {
  busy.value = true
  try {
    const ids = [...picked.value]
    const r = await fetch('/api/accounts/export', {
      method: 'POST',
      body: JSON.stringify({ kind: kind.value, ids, all: ids.length === 0 }),
    })
    if (!r.ok) return
    const text = await r.text()
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = kind.value === 'mfa' ? 'accounts-mfa.txt' : 'accounts-plain.txt'
    a.click()
    URL.revokeObjectURL(a.href)
    msg.value = tf('acc.exported', { n: ids.length || total.value })
  } finally {
    busy.value = false
  }
}

const pushResult = ref<{ text: string; bad: boolean } | null>(null)

const reloginBusy = ref<Record<number, boolean>>({})
const rlLogs = ref<{ i: string; at: string; text: string; level: string }[]>([])
const protoLogs = ref<{ i: number | string; at: string; text: string }[]>([])
const rlLogTab = ref<'detail' | 'summary'>('detail')
const rlPanelOpen = ref(false)
const rlBatchRunning = ref(false)
const rlStopFlag = ref(false)
const rlProg = ref({ done: 0, total: 0, ok: 0, fail: 0 })
const savedAccConc = Number(window.localStorage.getItem('harbor_acc_conc')) || 5
const rlConcurrency = ref([1, 3, 5, 10, 20].includes(savedAccConc) ? savedAccConc : 5)

let protoLogSeq = 0
let protoLogTimer: number | null = null

function setRlConcurrency(v: number) {
  const n = Number(v) || 5
  rlConcurrency.value = n
  try {
    window.localStorage.setItem('harbor_acc_conc', String(n))
  } catch {}
}

function classifyRlLevel(text: string) {
  const s = String(text || '')
  if (/成功|完成|通过|ok|saved|eligible|免费/i.test(s)) return 'ok'
  if (/失败|异常|错误|401|403|409|429|timeout|eof|fail|error|invalid|触发/i.test(s)) return 'bad'
  if (/开始|正在|重试|复查|proxy|sid|1\/6|2\/6|3\/6|4\/6|5\/6|6\/6/i.test(s)) return 'info'
  return ''
}

async function pollProtoLogs() {
  if (!rlPanelOpen.value && !rlBatchRunning.value && Object.keys(reloginBusy.value).length === 0) return
  try {
    const resp = await fetch(`/api/oauth/logs?since=${protoLogSeq}`, { cache: 'no-store' })
    if (!resp.ok) return
    const j = await resp.json()
    if (typeof j.seq === 'number') protoLogSeq = j.seq
    if (Array.isArray(j.items) && j.items.length) {
      protoLogs.value = [...[...j.items].reverse(), ...protoLogs.value].slice(0, 300)
    }
  } catch {}
}

function ensureProtoPoller() {
  pollProtoLogs()
  if (!protoLogTimer) protoLogTimer = window.setInterval(pollProtoLogs, 1200)
}

function addRlLog(text: string, level = '') {
  const at = new Date().toTimeString().slice(0, 8)
  rlLogs.value = [{ i: `${Date.now()}-${Math.random()}`, at, text, level: level || classifyRlLevel(text) }, ...rlLogs.value].slice(0, 200)
  rlPanelOpen.value = true
  ensureProtoPoller()
}

async function reloginById(id: number, label?: string) {
  const hit = rows.value.find((x) => x.id === id)
  const name = label || (hit ? hit.email : `#${id}`)
  reloginBusy.value = { ...reloginBusy.value, [id]: true }
  addRlLog(`[${name}] 开始重新登录…`, 'info')
  try {
    let lastErr = ''
    for (let attempt = 0; attempt <= 2; attempt++) {
      if (attempt > 0) {
        addRlLog(`[${name}] 代理/409 波动，2 秒后第 ${attempt}/2 次重试…`, 'info')
        await new Promise((res) => setTimeout(res, 2000))
      }
      const resp = await fetch('/api/oauth/relogin-session', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id }),
      })
      const j = await resp.json().catch(() => ({}))
      if (resp.ok && j && Number(j.ok) > 0) {
        const rowInfo = Array.isArray(j.rows) && j.rows[0] ? j.rows[0] : null
        const extra = rowInfo?.sid ? ` [${rowInfo.region || ''} sid=${rowInfo.sid}]` : ''
        addRlLog(`[${name}] 协议重登成功${extra}`, 'ok')
        pollProtoLogs()
        return { ok: true, error: '' }
      }
      const rowErr = j?.rows?.[0]?.error
      const rawErr = rowErr || j?.error || (!resp.ok ? `HTTP ${resp.status}` : '未知失败')
      lastErr = String(rawErr).replace(/\s+/g, ' ').trim()
      const isTransient = /socks|proxy|代理|eof|timeout|timed out|deadline|reset|refused|409|invalid_state|sentinel/i.test(lastErr)
      if (!isTransient || attempt >= 2 || rlStopFlag.value) {
        addRlLog(`[${name}] 重新登录失败：${lastErr}`, 'bad')
        return { ok: false, error: lastErr }
      }
      addRlLog(`[${name}] 第 ${attempt + 1} 次失败（${lastErr.slice(0, 110)}），准备重试…`, 'bad')
    }
    addRlLog(`[${name}] 重新登录失败：${lastErr}`, 'bad')
    return { ok: false, error: lastErr }
  } catch (err: any) {
    const m = err?.message || '请求异常'
    addRlLog(`[${name}] 重新登录异常：${m}`, 'bad')
    return { ok: false, error: m }
  } finally {
    const next = { ...reloginBusy.value }
    delete next[id]
    reloginBusy.value = next
  }
}

async function reloginOne(r: Acc) {
  if (reloginBusy.value[r.id]) return
  toast(`${r.email} 正在重新登录…`)
  const res = await reloginById(r.id, r.email)
  if (res.ok) {
    pushResult.value = { text: `${r.email} 重新登录成功`, bad: false }
    await load()
  } else {
    pushResult.value = { text: `${r.email} 重新登录失败：${res.error}`, bad: true }
  }
}

function stopRelogin() {
  if (!rlBatchRunning.value) return
  rlStopFlag.value = true
  addRlLog('已请求停止批量重登，等待当前线程完成…', 'bad')
}

async function reloginBatch() {
  if (rlBatchRunning.value) return
  const ids = picked.value.size > 0 ? [...picked.value] : rows.value.map((x) => x.id)
  if (!ids.length) return toast('请先勾选需要重新登录的账号')
  rlBatchRunning.value = true
  rlStopFlag.value = false
  rlPanelOpen.value = true
  rlProg.value = { done: 0, total: ids.length, ok: 0, fail: 0 }
  busy.value = true
  const conc = Math.max(1, Math.min(20, Number(rlConcurrency.value) || 5))
  addRlLog(`开始批量重新登录：共 ${ids.length} 个账号（并发 ${conc} 线程）`, 'info')
  let cursor = 0
  const workers = Array.from({ length: Math.min(conc, ids.length) }, async () => {
    while (cursor < ids.length && !rlStopFlag.value) {
      const id = ids[cursor++]
      const res = await reloginById(id)
      rlProg.value = {
        done: rlProg.value.done + 1,
        total: ids.length,
        ok: rlProg.value.ok + (res.ok ? 1 : 0),
        fail: rlProg.value.fail + (res.ok ? 0 : 1),
      }
    }
  })
  try {
    await Promise.all(workers)
    const p = rlProg.value
    const summary = rlStopFlag.value
      ? `批量重登已停止：已完成 ${p.done}/${p.total}（成功 ${p.ok}，失败 ${p.fail}）`
      : `批量重登完成：共 ${p.total} 个（成功 ${p.ok}，失败 ${p.fail}）`
    addRlLog(summary, p.ok > 0 ? 'ok' : 'bad')
    pushResult.value = { text: summary, bad: p.ok === 0 && p.fail > 0 }
    await load()
  } finally {
    rlBatchRunning.value = false
    rlStopFlag.value = false
    busy.value = false
  }
}

onUnmounted(() => {
  if (protoLogTimer) clearInterval(protoLogTimer)
})

async function pushToAsync() {
  const ids = [...picked.value]
  pushResult.value = null
  const r = await fetch('/api/mfa/start', {
    method: 'POST',
    body: JSON.stringify({ ids, all: ids.length === 0 }),
  })
  if (!r.ok) {
    const j = await r.json().catch(() => ({}))
    pushResult.value = { text: j.error ?? t('acc.pushFailed'), bad: true }
    return
  }
  const j = await r.json()
  pushResult.value = { text: tf('acc.pushed', { n: j.queued }), bad: false }
  picked.value = new Set()
  setTimeout(() => {
    if (pushResult.value && !pushResult.value.bad) router.push('/async')
  }, 900)
}

watch([kind, page, size], load)

// 输入即搜：350ms 防抖，回到第一页并清掉勾选
let searchTimer: number | null = null
function onSearch() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => {
    page.value = 1
    clearPicked()
    load()
  }, 350)
}

watch(kind, () => {
  page.value = 1
  clearPicked()
})
onMounted(() => {
  load()
})
</script>

<template>
  <div class="head">
    <div>
      <h1>{{ t('acc.title') }}</h1>
      <p>{{ t('acc.sub') }}</p>
    </div>
    <div class="row">
      <button class="btn-primary" :disabled="busy" @click="exportTxt">{{ t('acc.export') }}</button>
      <button class="btn-plain" :disabled="kind === 'mfa'" @click="pushToAsync">{{ t('acc.push') }}</button>
    </div>
  </div>

  <div v-if="pushResult" class="banner" :class="{ bad: pushResult.bad }">
    <span>{{ pushResult.text }}</span>
    <a v-if="!pushResult.bad" href="#" @click.prevent="router.push('/async')">{{ t('acc.goAsync') }}</a>
    <a v-else href="#" @click.prevent="pushResult = null">{{ t('acc.close') }}</a>
  </div>

  <div class="tabs">
    <button :class="{ on: kind === 'mfa' }" @click="kind = 'mfa'">{{ t('acc.tab.mfa') }}</button>
    <button :class="{ on: kind === 'plain' }" @click="kind = 'plain'">{{ t('acc.tab.plain') }}</button>
  </div>

  <div class="card">
    <div class="row">
      <input v-model="q" :placeholder="t('acc.search')" style="max-width: 260px" @input="onSearch" />
      <select v-model.number="size" style="max-width: 140px">
        <option :value="10">{{ tf('acc.perPage', { n: 10 }) }}</option>
        <option :value="20">{{ tf('acc.perPage', { n: 20 }) }}</option>
        <option :value="50">{{ tf('acc.perPage', { n: 50 }) }}</option>
        <option :value="100">{{ tf('acc.perPage', { n: 100 }) }}</option>
      </select>
      <button class="btn-ghost" @click="selectAllPages">{{ tf('acc.selectAll', { n: total }) }}</button>
      <button class="btn-ghost" :disabled="busy" @click="checkPrice">{{ t('acc.checkPrice') }}</button>
      <button class="btn-ghost" :disabled="busy" @click="refreshSession">{{ t('acc.refreshSession') }}</button>
      <select
        :value="rlConcurrency"
        :disabled="rlBatchRunning"
        style="width: 110px"
        @change="setRlConcurrency(Number(($event.target as HTMLSelectElement).value))"
      >
        <option :value="1">并发 1 线程</option>
        <option :value="3">并发 3 线程</option>
        <option :value="5">并发 5 线程</option>
        <option :value="10">并发 10 线程</option>
        <option :value="20">并发 20 线程</option>
      </select>
      <button class="btn-plain" :disabled="busy" @click="reloginBatch">
        {{ rlBatchRunning ? `重登中 (${rlProg.done}/${rlProg.total})` : (picked.size > 0 ? `协议重登所选 (${picked.size})` : '协议重登当前页') }}
      </button>
      <button v-if="rlBatchRunning" class="btn-danger" @click="stopRelogin">停止重登</button>
      <button class="btn-ghost" @click="rlPanelOpen = !rlPanelOpen; if (rlPanelOpen) ensureProtoPoller()">
        {{ rlPanelOpen ? '收起重登日志' : `重登日志${protoLogs.length ? ` (${protoLogs.length})` : ''}` }}
      </button>
      <button class="btn-ghost" @click="clearPicked">{{ t('acc.clearPick') }}</button>
      <span class="muted">{{ tf('acc.selected', { n: picked.size }) }}</span>
      <span v-if="msg" class="muted">{{ msg }}</span>
    </div>
  </div>

  <div v-if="rlPanelOpen" class="card" style="margin-bottom: 14px">
    <div class="row" style="justify-content: space-between; margin-bottom: 8px">
      <div class="row" style="gap: 8px">
        <span class="oauth-log-dot" :class="{ active: rlBatchRunning }"></span>
        <strong>重新登录实时日志</strong>
        <span v-if="rlProg.total > 0" class="tag ok">
          进度 {{ rlProg.done }}/{{ rlProg.total }} · 成功 {{ rlProg.ok }} · 失败 {{ rlProg.fail }}
        </span>
      </div>
      <div class="row" style="gap: 6px">
        <button class="btn-ghost oauth-mini" :class="{ active: rlLogTab === 'detail' }" @click="rlLogTab = 'detail'; ensureProtoPoller()">
          详细协议日志 ({{ protoLogs.length }})
        </button>
        <button class="btn-ghost oauth-mini" :class="{ active: rlLogTab === 'summary' }" @click="rlLogTab = 'summary'">
          重登摘要 ({{ rlLogs.length }})
        </button>
        <button v-if="rlBatchRunning" class="btn-danger oauth-mini" @click="stopRelogin">停止</button>
        <button class="btn-ghost oauth-mini" @click="rlLogTab === 'detail' ? (protoLogs = []) : (rlLogs = [])">清空</button>
        <button class="btn-ghost oauth-mini" @click="rlPanelOpen = false">收起</button>
      </div>
    </div>
    <div v-if="rlLogTab === 'detail'" class="oauth-logs-box" style="height: 200px">
      <div v-for="l in protoLogs.slice(0, 200)" :key="l.i" class="oauth-log-line" :class="classifyRlLevel(l.text)">
        <span class="oauth-log-ts">{{ l.at }}</span>
        <span>{{ l.text }}</span>
      </div>
      <div v-if="!protoLogs.length" class="muted" style="font-size: 12px">暂无详细协议日志…</div>
    </div>
    <div v-else class="oauth-logs-box" style="height: 200px">
      <div v-for="l in rlLogs" :key="l.i" class="oauth-log-line" :class="l.level">
        <span class="oauth-log-ts">{{ l.at }}</span>
        <span>{{ l.text }}</span>
      </div>
      <div v-if="!rlLogs.length" class="muted" style="font-size: 12px">暂无重登摘要…</div>
    </div>
  </div>

  <div class="card">
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th style="width: 36px"><label class="sw"><input type="checkbox" :checked="allPicked" @change="toggleAll" /><span class="t2"></span></label></th>
            <th>{{ t('acc.col.email') }}</th>
            <th>{{ t('acc.col.password') }}</th>
            <th v-if="kind === 'mfa'">{{ t('acc.col.secret') }}</th>
            <th v-if="kind === 'mfa'">{{ t('acc.col.code') }}</th>
            <th class="col-region">{{ t('acc.col.region') }}</th>
            <th class="col-price">{{ t('acc.col.price') }}</th>
            <th>{{ t('acc.col.session') }}</th>
            <th>{{ t('acc.col.state') }}</th>
            <th class="col-actions">{{ t('acc.col.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in rows" :key="r.id">
            <td><label class="sw"><input type="checkbox" :checked="picked.has(r.id)" @change="toggle(r.id)" /><span class="t2"></span></label></td>
            <td class="mono">
              <a href="#" class="cp" @click.prevent="copy(r.email, 'acc.copiedEmail')">{{ r.email }}</a>
            </td>
            <td class="mono">
              <a v-if="r.password" href="#" class="cp" @click.prevent="copy(r.password, 'acc.copiedPassword')">
                {{ r.password }}
              </a>
              <span v-else>—</span>
            </td>
            <td v-if="kind === 'mfa'" class="mono">
              <a v-if="r.secret" href="#" class="cp" @click.prevent="copy(r.secret, 'acc.copiedSecret')">
                {{ r.secret }}
              </a>
              <span v-else>—</span>
            </td>
            <td v-if="kind === 'mfa'">
              <button v-if="r.secret" class="btn-plain" style="padding: 4px 10px; font-size: 12px" @click="copyCode(r)">
                {{ t('acc.getCode') }}
              </button>
              <span v-else class="muted">—</span>
            </td>
            <td class="mono col-region">{{ r.price_country || '—' }}</td>
            <td class="mono col-price">
              <span v-if="r.price_at">{{ priceText(r) }}</span>
              <span v-else class="muted">{{ t('acc.priceNone') }}</span>
            </td>
            <td>
              <span v-if="r.session_at" class="tag ok">{{ t('acc.sessionOk') }}</span>
              <span v-else class="muted">{{ t('acc.sessionNone') }}</span>
            </td>
            <td>
              <span class="tag" :class="{ ok: r.mfa_state === 'ok', bad: r.mfa_state === 'fail' }">
                {{ r.mfa_state === 'ok' ? t('acc.state.bound') : r.mfa_state === 'fail' ? t('acc.state.fail') : r.mfa_state }}
              </span>
            </td>
            <td class="col-actions">
              <button class="btn-ghost" style="padding: 4px 6px; font-size: 12px" @click="copyAll(r)">{{ t('acc.copyRow') }}</button>
              <button
                class="btn-ghost"
                style="padding: 4px 6px; font-size: 12px"
                :disabled="!!reloginBusy[r.id] || busy"
                @click="reloginOne(r)"
              >
                {{ reloginBusy[r.id] ? '登录中…' : '重新登录' }}
              </button>
            </td>
          </tr>
          <tr v-if="!rows.length"><td colspan="10" class="empty">{{ t('acc.emptyPage') }}</td></tr>
        </tbody>
      </table>
    </div>

    <div class="pager">
      <span>{{ tf('acc.pageInfo', { total, page, pages }) }}</span>
      <div class="row">
        <button class="btn-plain" :disabled="page <= 1" @click="page--">{{ t('acc.prev') }}</button>
        <button class="btn-plain" :disabled="page >= pages" @click="page++">{{ t('acc.next') }}</button>
      </div>
    </div>
  </div>
</template>
