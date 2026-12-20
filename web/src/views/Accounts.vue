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
  promo_state: string
  promo_label: string
  plan_type: string
  session_at: number
  has_token?: boolean
  phone: string
  phone_country: string
  phone_state: string
  deleted: boolean
}

const kind = ref<'normal' | 'no_mfa' | 'no_phone' | 'no_both' | 'promo' | 'deleted'>('normal')
const promoFilter = ref('')
const sortBy = ref<'' | 'plan' | 'region' | 'promo' | 'state' | 'created'>('')
const sortDir = ref<'desc' | 'asc'>('desc')
const tabStats = ref({ normal: 0, no_mfa: 0, no_phone: 0, no_both: 0, promo: 0, deleted: 0 })
const promoCounts = ref<Record<string, number>>({
  eligible_both: 0,
  eligible: 0,
  team_free: 0,
  go_free: 0,
  team_1usd: 0,
  discount: 0,
})
const promoOptions = [
  { key: '', label: '全部优惠' },
  { key: 'eligible_both', label: 'Plus+Team 免费' },
  { key: 'eligible', label: 'Plus 首月免费' },
  { key: 'team_free', label: 'Team 首月免费' },
  { key: 'go_free', label: 'Go 免费' },
  { key: 'team_1usd', label: 'Team $1' },
  { key: 'discount', label: 'Plus 折扣' },
]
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

async function loadTabStats() {
  try {
    const r = await fetch('/api/accounts/stats')
    if (r.ok) {
      const j = await r.json()
      tabStats.value = {
        normal: Number(j.normal || 0),
        no_mfa: Number(j.no_mfa || 0),
        no_phone: Number(j.no_phone || 0),
        no_both: Number(j.no_both || 0),
        promo: Number(j.promo || 0),
        deleted: Number(j.deleted || 0),
      }
      if (j.promo_counts && typeof j.promo_counts === 'object') {
        promoCounts.value = { ...promoCounts.value, ...j.promo_counts }
      }
    }
  } catch {
    /* 忽略 */
  }
}

async function load() {
  void loadTabStats()
  const mine = ++seq
  const u = `/api/accounts?kind=${kind.value}&promo=${encodeURIComponent(kind.value === 'promo' ? promoFilter.value : '')}&sort=${encodeURIComponent(sortBy.value)}&dir=${sortDir.value}&page=${page.value}&size=${size.value}&q=${encodeURIComponent(q.value)}`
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

async function copyPlain(text: string, okText: string) {
  try {
    await navigator.clipboard.writeText(text)
    toast(okText)
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    document.body.appendChild(ta)
    ta.select()
    document.execCommand('copy')
    ta.remove()
    toast(okText)
  }
}

async function copyAT(r: Acc) {
  const resp = await fetch(`/api/accounts/${r.id}/session`)
  if (!resp.ok) {
    const j = await resp.json().catch(() => ({}))
    toast(j.error ?? '获取 AT 失败')
    return
  }
  const j = await resp.json()
  if (!j.at) {
    toast('该账号暂无 AT，请先刷新会话')
    return
  }
  await copyPlain(j.at, '已复制 AT')
}

async function copySession(r: Acc) {
  const resp = await fetch(`/api/accounts/${r.id}/session`)
  if (!resp.ok) {
    const j = await resp.json().catch(() => ({}))
    toast(j.error ?? '获取 Session 失败')
    return
  }
  const j = await resp.json()
  if (!j.session) {
    toast('该账号尚未刷新 Session')
    return
  }
  await copyPlain(j.session, '已复制 Session')
}

function copyAll(r: Acc) {
  const parts = [r.email, r.password]
  if (r.secret) parts.push(r.secret)
  if (r.phone) parts.push(r.phone)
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
    body: JSON.stringify({
      kind: kind.value,
      promo: kind.value === 'promo' ? promoFilter.value : '',
      q: q.value,
    }),
  })
  if (!r.ok) return
  const j = await r.json()
  picked.value = new Set<number>(j.ids ?? [])
  msg.value = tf('acc.selected', { n: j.total })
}

// 查优惠价：选中就查选中的，没选时二次确认防误触扫全库
async function checkPrice() {
  const ids = [...picked.value]
  if (ids.length === 0 && !window.confirm('未勾选任何账号，确定要对全库所有账号执行「查优惠价」吗？')) {
    return
  }
  busy.value = true
  try {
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
  const ids = [...picked.value]
  if (ids.length === 0 && !window.confirm('未勾选任何账号，确定要对全库所有账号执行「刷新会话」吗？')) {
    return
  }
  busy.value = true
  try {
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

// 价格/优惠资格显示：优先展示真实单号优惠资格，否则退回标价
function priceText(r: Acc) {
  if (r.promo_label) return r.promo_label
  if (!r.price_at) return ''
  const n = r.price_plus.toLocaleString(undefined, { maximumFractionDigits: 2 })
  return `${r.price_currency} ${n}`
}

function isPromoGood(state: string) {
  return ['eligible', 'eligible_both', 'team_free', 'go_free', 'team_1usd', 'discount'].includes(state)
}

function isPromoBad(state: string) {
  return ['no_session', 'banned', 'error'].includes(state)
}

function planLabel(p: string) {
  const s = (p || '').trim().toLowerCase()
  if (!s) return '—'
  return s.toUpperCase()
}

function isPaidPlan(p: string) {
  const s = (p || '').trim().toLowerCase()
  return s === 'plus' || s === 'team' || s === 'pro' || s === 'business'
}

function phoneText(r: Acc) {
  if (!r.phone) return '—'
  if (r.phone === 'verified') return '免验证/已绑'
  return r.phone_country ? `${r.phone_country} ${r.phone}` : r.phone
}

function clearPicked() {
  picked.value = new Set()
  msg.value = ''
}

async function exportTxt() {
  busy.value = true
  try {
    const ids = [...picked.value]
    const promo = kind.value === 'promo' ? promoFilter.value : ''
    const r = await fetch('/api/accounts/export', {
      method: 'POST',
      body: JSON.stringify({ kind: kind.value, promo, q: q.value, ids, all: ids.length === 0 }),
    })
    if (!r.ok) return
    const text = await r.text()
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = promo ? `accounts-promo-${promo}.txt` : `accounts-${kind.value}.txt`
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
const rlConcurrency = ref(Math.max(1, Math.min(1000, Math.floor(savedAccConc))))

let protoLogSeq = 0
let protoLogTimer: number | null = null
let protoLogInFlight = false

function setRlConcurrency(v: number) {
  const raw = Number(v)
  const n = Number.isFinite(raw) && raw > 0 ? Math.max(1, Math.min(1000, Math.floor(raw))) : 5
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
  if (protoLogInFlight) return
  if (!rlPanelOpen.value && !rlBatchRunning.value && Object.keys(reloginBusy.value).length === 0) return
  protoLogInFlight = true
  try {
    const resp = await fetch(`/api/oauth/logs?since=${protoLogSeq}`, { cache: 'no-store' })
    if (!resp.ok) return
    const j = await resp.json()
    if (typeof j.seq === 'number') {
      if (j.seq < protoLogSeq) {
        // 后端重启导致序号归零，重置游标并重新拉取
        protoLogSeq = 0
        protoLogs.value = []
        return
      }
      protoLogSeq = j.seq
    }
    if (Array.isArray(j.items) && j.items.length) {
      const byId = new Map<number, { i: number | string; at: string; text: string }>()
      for (const item of protoLogs.value) byId.set(Number(item.i), item)
      for (const item of j.items) byId.set(Number(item.i), item)
      protoLogs.value = Array.from(byId.values())
        .sort((a, b) => Number(b.i) - Number(a.i))
        .slice(0, 300)
    }
  } catch {} finally {
    protoLogInFlight = false
  }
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
        addRlLog(`[${name}] 协议重登成功（AT已更新）${extra}，正在刷新优惠状态…`, 'ok')
        let promoState = ''
        let promoLabel = ''
        try {
          const pr = await fetch('/api/accounts/price', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ ids: [id], all: false }),
          })
          if (pr.ok) {
            const pj = await pr.json().catch(() => ({}))
            const prow = Array.isArray(pj?.rows) && pj.rows[0] ? pj.rows[0] : null
            if (prow) {
              promoState = String(prow.promo_state || '')
              promoLabel = String(prow.promo_label || '')
              if (promoLabel) {
                addRlLog(`[${name}] 优惠状态已更新：${promoLabel}`, prow.error ? 'bad' : (isPromoGood(promoState) ? 'ok' : 'info'))
              }
            }
          }
        } catch {}
        pollProtoLogs()
        return { ok: true, error: '', promoState, promoLabel }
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
  const conc = Math.max(1, Math.min(1000, Number(rlConcurrency.value) || 5))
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

async function promoTargetIDs(): Promise<number[]> {
  if (picked.value.size > 0) return [...picked.value]
  const sr = await fetch('/api/accounts/select', {
    method: 'POST',
    body: JSON.stringify({
      kind: 'promo',
      promo: promoFilter.value,
      q: q.value,
    }),
  })
  if (!sr.ok) return rows.value.map((x) => x.id)
  const sj = await sr.json().catch(() => ({}))
  return Array.isArray(sj.ids) ? sj.ids : []
}

async function promoUpdateATAndRefresh() {
  if (rlBatchRunning.value) return
  const ids = await promoTargetIDs()
  if (!ids.length) return toast('当前优惠分类下没有可更新的账号')
  if (
    picked.value.size === 0 &&
    !window.confirm(`确定要对当前优惠分类下的 ${ids.length} 个账号执行「更新AT并刷新优惠」吗？`)
  ) {
    return
  }
  rlBatchRunning.value = true
  rlStopFlag.value = false
  rlPanelOpen.value = true
  rlProg.value = { done: 0, total: ids.length, ok: 0, fail: 0 }
  busy.value = true
  const conc = Math.max(1, Math.min(1000, Number(rlConcurrency.value) || 5))
  let stillGood = 0
  let gone = 0
  addRlLog(`开始更新AT并刷新优惠：共 ${ids.length} 个账号（并发 ${conc} 线程）`, 'info')
  let cursor = 0
  const workers = Array.from({ length: Math.min(conc, ids.length) }, async () => {
    while (cursor < ids.length && !rlStopFlag.value) {
      const id = ids[cursor++]
      const res: any = await reloginById(id)
      if (res.ok) {
        if (isPromoGood(res.promoState)) stillGood++
        else if (res.promoState === 'none') gone++
      }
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
    const tail = `仍在优惠 ${stillGood}，已无优惠 ${gone}`
    const summary = rlStopFlag.value
      ? `更新AT并刷新优惠已停止：${p.done}/${p.total}（成功 ${p.ok}，失败 ${p.fail}；${tail}）`
      : `更新AT并刷新优惠完成：共 ${p.total} 个（成功 ${p.ok}，失败 ${p.fail}；${tail}）`
    addRlLog(summary, p.ok > 0 ? 'ok' : 'bad')
    pushResult.value = { text: summary, bad: p.ok === 0 && p.fail > 0 }
    await load()
  } finally {
    rlBatchRunning.value = false
    rlStopFlag.value = false
    busy.value = false
  }
}

async function promoRefreshOnly() {
  if (busy.value || rlBatchRunning.value) return
  const ids = await promoTargetIDs()
  if (!ids.length) return toast('当前优惠分类下没有可刷新的账号')
  if (
    picked.value.size === 0 &&
    !window.confirm(`确定要对当前优惠分类下的 ${ids.length} 个账号直接「刷新优惠」吗？`)
  ) {
    return
  }
  busy.value = true
  rlPanelOpen.value = true
  rlLogTab.value = 'summary'
  addRlLog(`开始刷新优惠资格：共 ${ids.length} 个账号（直接复用现有 AT 查询）…`, 'info')
  try {
    const r = await fetch('/api/accounts/price', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids, all: false }),
    })
    if (!r.ok) {
      const j = await r.json().catch(() => ({}))
      const errText = j.error ?? t('acc.priceFailed')
      addRlLog(`刷新优惠失败：${errText}`, 'bad')
      toast(errText)
      return
    }
    const j = await r.json()
    const list: any[] = Array.isArray(j.rows) ? j.rows : []
    let stillGood = 0
    let gone = 0
    let expired = 0
    for (const row of list) {
      const st = String(row?.promo_state || '')
      if (isPromoGood(st)) stillGood++
      else if (st === 'none') {
        gone++
        addRlLog(`[${row.email || '#' + row.id}] 优惠已消失 → ${row.promo_label || '无优惠'}`, 'bad')
      } else if (st === 'no_session' || st === 'banned') {
        expired++
        addRlLog(`[${row.email || '#' + row.id}] 需要更新AT → ${row.promo_label || row.error || st}`, 'bad')
      }
    }
    const summary = `刷新优惠完成：共 ${ids.length} 个（成功 ${j.ok}，失败 ${j.failed}；仍在优惠 ${stillGood}，已无优惠 ${gone}，需更新AT ${expired}）`
    addRlLog(summary, j.ok > 0 ? 'ok' : 'bad')
    pushResult.value = { text: summary, bad: j.ok === 0 && j.failed > 0 }
    await load()
  } finally {
    busy.value = false
  }
}

onUnmounted(() => {
  if (protoLogTimer) clearInterval(protoLogTimer)
})

async function batchPhone() {
  const pickedIds = [...picked.value]
  let queueItems: { id: number; email: string }[] = []
  if (pickedIds.length > 0) {
    const byId = new Map(rows.value.map((r) => [r.id, r.email]))
    queueItems = pickedIds.map((id) => ({ id, email: byId.get(id) || `#${id}` }))
  } else {
    const r = await fetch('/api/accounts/select', {
      method: 'POST',
      body: JSON.stringify({ kind: 'no_phone', q: q.value }),
    })
    if (r.ok) {
      const j = await r.json()
      const ids: number[] = Array.isArray(j.ids) ? j.ids : []
      const byId = new Map(rows.value.map((row) => [row.id, row.email]))
      queueItems = ids.map((id) => ({ id, email: byId.get(id) || `#${id}` }))
    }
  }
  if (!queueItems.length) {
    pushResult.value = { text: '没有可加入待接码队列的未接码账号', bad: true }
    return
  }
  try {
    const existingRaw = window.localStorage.getItem('harbor_phone_pending_queue')
    const existing: { id: number; email: string }[] = existingRaw ? JSON.parse(existingRaw) : []
    const merged = new Map<number, { id: number; email: string }>()
    for (const it of existing) merged.set(it.id, it)
    for (const it of queueItems) merged.set(it.id, it)
    window.localStorage.setItem('harbor_phone_pending_queue', JSON.stringify([...merged.values()]))
  } catch {
    /* 忽略 */
  }
  picked.value = new Set()
  router.push('/phone')
}

async function bindMFA(single?: Acc) {
  let ids: number[] = []
  if (single) {
    ids = [single.id]
  } else if (picked.value.size > 0) {
    ids = [...picked.value]
  } else {
    const sr = await fetch('/api/accounts/select', {
      method: 'POST',
      body: JSON.stringify({ kind: kind.value, q: q.value }),
    })
    if (sr.ok) {
      const sj = await sr.json()
      ids = Array.isArray(sj.ids) ? sj.ids : []
    }
  }
  if (!ids.length) {
    pushResult.value = { text: '当前页签下没有可绑定 2FA 的账号', bad: true }
    return
  }
  pushResult.value = null
  const r = await fetch('/api/mfa/start', {
    method: 'POST',
    body: JSON.stringify({ ids, all: false }),
  })
  if (!r.ok) {
    const j = await r.json().catch(() => ({}))
    pushResult.value = { text: j.error ?? t('acc.pushFailed'), bad: true }
    return
  }
  const j = await r.json()
  pushResult.value = {
    text: single ? `${single.email} 已投递至 2FA 绑定队列` : `已投递 ${j.queued ?? ids.length} 个账号至 2FA 绑定队列`,
    bad: false,
  }
  if (!single) clearPicked()
  await load()
}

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

function formatCreatedAt(ts: number): string {
  if (!ts) return '—'
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function formatCreatedAtFull(ts: number): string {
  if (!ts) return ''
  return new Date(ts * 1000).toLocaleString()
}

function toggleSort(col: 'plan' | 'region' | 'promo' | 'state' | 'created') {
  if (sortBy.value !== col) {
    sortBy.value = col
    sortDir.value = 'desc'
  } else if (sortDir.value === 'desc') {
    sortDir.value = 'asc'
  } else {
    sortBy.value = ''
    sortDir.value = 'desc'
  }
  page.value = 1
}

function sortArrow(col: 'plan' | 'region' | 'promo' | 'state' | 'created') {
  if (sortBy.value !== col) return '↕'
  return sortDir.value === 'desc' ? '↓' : '↑'
}

watch([kind, promoFilter, sortBy, sortDir, page, size], load)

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
  if (kind.value !== 'promo') promoFilter.value = ''
  clearPicked()
})
watch(promoFilter, () => {
  page.value = 1
  clearPicked()
})
let autoRefreshTimer: number | null = null

onMounted(() => {
  load()
  autoRefreshTimer = window.setInterval(() => {
    if (!busy.value && !rlBatchRunning.value && document.visibilityState === 'visible') {
      void load()
    }
  }, 5000)
})

onUnmounted(() => {
  if (autoRefreshTimer) clearInterval(autoRefreshTimer)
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
      <button v-if="kind === 'no_mfa' || kind === 'no_both'" class="btn-primary" :disabled="busy" @click="bindMFA()">
        {{ picked.size > 0 ? `绑定2FA (${picked.size})` : '绑定2FA' }}
      </button>
      <button v-if="kind === 'no_phone'" class="btn-primary" :disabled="busy" @click="batchPhone">
        {{ picked.size > 0 ? `批量接码 (${picked.size})` : '批量接码' }}
      </button>
      <button class="btn-plain" :disabled="kind === 'normal' || kind === 'deleted'" @click="pushToAsync">{{ t('acc.push') }}</button>
    </div>
  </div>

  <div v-if="pushResult" class="banner" :class="{ bad: pushResult.bad }">
    <span>{{ pushResult.text }}</span>
    <a v-if="!pushResult.bad" href="#" @click.prevent="router.push('/async')">{{ t('acc.goAsync') }}</a>
    <a v-else href="#" @click.prevent="pushResult = null">{{ t('acc.close') }}</a>
  </div>

  <div class="tabs">
    <button :class="{ on: kind === 'normal' }" @click="kind = 'normal'">
      正常账户（已绑定2FA+接码） <span class="muted" style="margin-left: 4px">{{ tabStats.normal }}</span>
    </button>
    <button :class="{ on: kind === 'no_mfa' }" @click="kind = 'no_mfa'">
      未绑定2FA <span class="muted" style="margin-left: 4px">{{ tabStats.no_mfa }}</span>
    </button>
    <button :class="{ on: kind === 'no_phone' }" @click="kind = 'no_phone'">
      未接码 <span class="muted" style="margin-left: 4px">{{ tabStats.no_phone }}</span>
    </button>
    <button :class="{ on: kind === 'no_both' }" @click="kind = 'no_both'">
      未绑定2FA+接码 <span class="muted" style="margin-left: 4px">{{ tabStats.no_both }}</span>
    </button>
    <button :class="{ on: kind === 'promo' }" @click="kind = 'promo'">
      优惠 <span class="muted" style="margin-left: 4px">{{ tabStats.promo }}</span>
    </button>
    <button :class="{ on: kind === 'deleted' }" @click="kind = 'deleted'">
      已删除 <span class="muted" style="margin-left: 4px">{{ tabStats.deleted }}</span>
    </button>
  </div>

  <div v-if="kind === 'promo'" class="card" style="padding: 10px 14px; margin-bottom: 12px">
    <div class="row" style="gap: 8px; flex-wrap: wrap; justify-content: space-between; align-items: center">
      <div class="row" style="gap: 8px; flex-wrap: wrap">
        <span class="muted" style="font-size: 12px">优惠分类：</span>
        <button
          v-for="opt in promoOptions"
          :key="opt.key || 'all'"
          type="button"
          :class="promoFilter === opt.key ? 'btn-primary' : 'btn-ghost'"
          style="padding: 4px 10px; font-size: 12px"
          @click="promoFilter = opt.key"
        >
          {{ opt.label }}
          <span style="margin-left: 4px; opacity: 0.8">
            {{ opt.key === '' ? tabStats.promo : (promoCounts[opt.key] || 0) }}
          </span>
        </button>
      </div>
      <div class="row" style="gap: 6px; flex-wrap: wrap">
        <button
          type="button"
          class="btn-primary"
          style="padding: 5px 12px; font-size: 12px"
          :disabled="busy || rlBatchRunning"
          title="重新登录更新 AT 后立即复查优惠是否还在"
          @click="promoUpdateATAndRefresh"
        >
          {{ rlBatchRunning ? `更新中 (${rlProg.done}/${rlProg.total})` : (picked.size > 0 ? `更新AT并刷新优惠 (${picked.size})` : '更新AT并刷新优惠') }}
        </button>
        <button
          type="button"
          class="btn-plain"
          style="padding: 5px 12px; font-size: 12px"
          :disabled="busy || rlBatchRunning"
          title="复用当前 AT 直接复查优惠是否还在"
          @click="promoRefreshOnly"
        >
          {{ picked.size > 0 ? `刷新优惠 (${picked.size})` : '刷新优惠' }}
        </button>
        <button
          v-if="rlBatchRunning"
          type="button"
          class="btn-danger"
          style="padding: 5px 10px; font-size: 12px"
          @click="stopRelogin"
        >
          停止
        </button>
      </div>
    </div>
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
      <label class="row" style="gap: 4px; align-items: center" title="协议重登并发线程数（1–1000）">
        <span class="muted" style="font-size: 12px; white-space: nowrap">并发</span>
        <input
          type="number"
          min="1"
          max="1000"
          step="1"
          :value="rlConcurrency"
          :disabled="rlBatchRunning"
          style="width: 78px; text-align: center"
          @change="setRlConcurrency(Number(($event.target as HTMLInputElement).value))"
        />
      </label>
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
            <th style="cursor: pointer; user-select: none" title="点击按套餐排序" @click="toggleSort('plan')">
              套餐 <span class="muted">{{ sortArrow('plan') }}</span>
            </th>
            <th>凭据</th>
            <th v-if="kind === 'normal'">手机号</th>
            <th>{{ t('acc.col.password') }}</th>
            <th v-if="kind === 'normal' || kind === 'no_phone' || kind === 'promo'">{{ t('acc.col.secret') }}</th>
            <th v-if="kind === 'normal' || kind === 'no_phone' || kind === 'promo'">AT / Session</th>
            <th class="col-region" style="cursor: pointer; user-select: none" title="点击按地区排序" @click="toggleSort('region')">
              {{ t('acc.col.region') }} <span class="muted">{{ sortArrow('region') }}</span>
            </th>
            <th class="col-price" style="cursor: pointer; user-select: none" title="点击按优惠价排序" @click="toggleSort('promo')">
              {{ t('acc.col.price') }} <span class="muted">{{ sortArrow('promo') }}</span>
            </th>
            <th style="cursor: pointer; user-select: none" title="点击按状态排序" @click="toggleSort('state')">
              {{ t('acc.col.state') }} <span class="muted">{{ sortArrow('state') }}</span>
            </th>
            <th style="cursor: pointer; user-select: none; white-space: nowrap" title="点击按注册时间排序" @click="toggleSort('created')">
              注册时间 <span class="muted">{{ sortArrow('created') }}</span>
            </th>
            <th class="col-actions">{{ t('acc.col.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in rows" :key="r.id">
            <td><label class="sw"><input type="checkbox" :checked="picked.has(r.id)" @change="toggle(r.id)" /><span class="t2"></span></label></td>
            <td class="mono">
              <a href="#" class="cp" @click.prevent="copy(r.email, 'acc.copiedEmail')">{{ r.email }}</a>
            </td>
            <td>
              <span
                v-if="r.plan_type"
                class="tag"
                :class="{ ok: isPaidPlan(r.plan_type) }"
                style="font-size: 11px; padding: 2px 7px; text-transform: uppercase"
              >
                {{ planLabel(r.plan_type) }}
              </span>
              <span v-else class="muted">—</span>
            </td>
            <td>
              <div style="display: flex; align-items: center; gap: 4px; flex-wrap: wrap">
                <span v-if="r.password" class="tag" style="font-size: 11px; padding: 2px 7px">密码</span>
                <span v-if="r.secret" class="tag ok" style="font-size: 11px; padding: 2px 7px">2FA</span>
                <span
                  v-if="r.session_at"
                  class="tag ok"
                  style="font-size: 11px; padding: 2px 7px"
                  :title="`会话刷新于 ${new Date(r.session_at * 1000).toLocaleString()}`"
                >
                  Session
                </span>
                <span
                  v-else
                  class="tag"
                  style="font-size: 11px; padding: 2px 7px; opacity: 0.65"
                  title="会话尚未刷新，定时巡检会自动处理"
                >
                  未刷新
                </span>
                <span
                  v-if="r.phone"
                  class="tag ok"
                  style="font-size: 11px; padding: 2px 7px"
                  :title="`${r.phone}${r.phone_country ? ' · ' + r.phone_country : ''}`"
                >
                  已接码
                </span>
                <span v-if="!r.password && !r.secret && !r.session_at && !r.phone" class="muted">—</span>
              </div>
            </td>
            <td v-if="kind === 'normal'" class="mono">
              <a
                v-if="r.phone && r.phone !== 'verified'"
                href="#"
                class="cp"
                @click.prevent="copy(r.phone, 'acc.copiedRow')"
              >
                {{ phoneText(r) }}
              </a>
              <span v-else-if="r.phone === 'verified'" class="muted">免验证/已绑</span>
              <span v-else class="muted">—</span>
            </td>
            <td class="mono">
              <a v-if="r.password" href="#" class="cp" @click.prevent="copy(r.password, 'acc.copiedPassword')">
                {{ r.password }}
              </a>
              <span v-else>—</span>
            </td>
            <td v-if="kind === 'normal' || kind === 'no_phone' || kind === 'promo'" class="mono">
              <a
                v-if="r.secret"
                href="#"
                class="cp"
                title="点击自动复制当前 6 位动态码"
                @click.prevent="copyCode(r)"
              >
                {{ r.secret }}
              </a>
              <span v-else>—</span>
            </td>
            <td v-if="kind === 'normal' || kind === 'no_phone' || kind === 'promo'">
              <div style="display: flex; align-items: center; gap: 6px; flex-wrap: nowrap">
                <button
                  class="btn-plain"
                  style="padding: 4px 10px; font-size: 12px; white-space: nowrap"
                  title="点击复制 AT (accessToken)"
                  :disabled="!r.has_token && !r.session_at"
                  @click="copyAT(r)"
                >
                  AT
                </button>
                <button
                  class="btn-plain"
                  style="padding: 4px 10px; font-size: 12px; white-space: nowrap"
                  title="点击复制完整 Session JSON"
                  :disabled="!r.session_at"
                  @click="copySession(r)"
                >
                  Session
                </button>
              </div>
            </td>
            <td class="mono col-region">{{ r.price_country || '—' }}</td>
            <td class="mono col-price">
              <span
                v-if="r.promo_label || r.price_at"
                :class="r.promo_state ? ['tag', { ok: isPromoGood(r.promo_state), bad: isPromoBad(r.promo_state) }] : []"
              >
                {{ priceText(r) }}
              </span>
              <span v-else class="muted">{{ t('acc.priceNone') }}</span>
            </td>
            <td>
              <span
                class="tag"
                :class="{
                  ok: !r.deleted && r.mfa_state === 'ok',
                  bad: r.deleted || r.mfa_state === 'fail',
                }"
                :title="r.error || ''"
              >
                {{
                  r.deleted
                    ? '已删除'
                    : r.mfa_state === 'ok'
                      ? t('acc.state.bound')
                      : r.mfa_state === 'fail'
                        ? t('acc.state.fail')
                        : r.mfa_state
                }}
              </span>
            </td>
            <td class="mono muted" style="white-space: nowrap; font-size: 12px" :title="formatCreatedAtFull(r.created_at)">
              {{ formatCreatedAt(r.created_at) }}
            </td>
            <td class="col-actions">
              <button
                v-if="(kind === 'no_mfa' || kind === 'no_both') && !r.secret && !r.deleted"
                class="btn-plain"
                style="padding: 4px 6px; font-size: 12px"
                :disabled="busy"
                @click="bindMFA(r)"
              >
                绑定2FA
              </button>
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
          <tr v-if="!rows.length"><td colspan="13" class="empty">{{ t('acc.emptyPage') }}</td></tr>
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
