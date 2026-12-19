import { ref, shallowRef } from 'vue'

export type Stat = {
  running: boolean
  mfa_running: boolean
  total: number
  done: number
  in_flight: number
  remaining: number
  ok: number
  fail: number
  rate: number
  phone_ok: number
  phone_fail: number
  phone_done: number
  phone_rate: number
}
export type Item = { email: string; ip: string; stage: string; state: string; note: string }
export type Log = { _id: number; t: string; m: string }

const MAX_LOGS = 200
const MAX_ITEMS = 400
let logSeq = 0

function normalizeStat(raw: any): Stat {
  const total = Number(raw?.total || 0)
  const done = Number(raw?.done || 0)
  const in_flight = Number(raw?.in_flight || 0)
  const remaining =
    typeof raw?.remaining === 'number'
      ? raw.remaining
      : Math.max(0, total - done - in_flight)
  const ok = Number(raw?.ok || 0)
  const fail = Number(raw?.fail || 0)
  const rate = typeof raw?.rate === 'number' && !Number.isNaN(raw.rate) ? raw.rate : done > 0 ? (ok * 100) / done : 0
  const phone_ok = typeof raw?.phone_ok === 'number' ? raw.phone_ok : stat.value.phone_ok
  const phone_fail = typeof raw?.phone_fail === 'number' ? raw.phone_fail : stat.value.phone_fail
  const phone_done = phone_ok + phone_fail
  const phone_rate = typeof raw?.phone_rate === 'number' && !Number.isNaN(raw.phone_rate)
    ? raw.phone_rate
    : phone_done > 0 ? (phone_ok * 100) / phone_done : 0
  const mfa_running = typeof raw?.mfa_running === 'boolean' ? raw.mfa_running : stat.value.mfa_running
  return {
    running: !!raw?.running,
    mfa_running,
    total,
    done,
    in_flight,
    remaining,
    ok,
    fail,
    rate,
    phone_ok,
    phone_fail,
    phone_done,
    phone_rate,
  }
}

function statEqual(a: Stat, b: Stat): boolean {
  return (
    a.running === b.running &&
    a.mfa_running === b.mfa_running &&
    a.total === b.total &&
    a.done === b.done &&
    a.in_flight === b.in_flight &&
    a.remaining === b.remaining &&
    a.ok === b.ok &&
    a.fail === b.fail &&
    Math.abs(a.rate - b.rate) < 0.01 &&
    a.phone_ok === b.phone_ok &&
    a.phone_fail === b.phone_fail &&
    Math.abs(a.phone_rate - b.phone_rate) < 0.01
  )
}

function setStat(raw: any) {
  const next = normalizeStat(raw)
  if (!statEqual(stat.value, next)) {
    stat.value = next
  }
}

// 全局单例：切页面不重连 SSE，避免历史重复回放
const stat = ref<Stat>({
  running: false,
  mfa_running: false,
  total: 0,
  done: 0,
  in_flight: 0,
  remaining: 0,
  ok: 0,
  fail: 0,
  rate: 0,
  phone_ok: 0,
  phone_fail: 0,
  phone_done: 0,
  phone_rate: 0,
})
const items = shallowRef<Item[]>([])
const logs = shallowRef<Log[]>([])
const balance = ref('—')

let es: EventSource | null = null
let poll: number | null = null
let balTimer: number | null = null
let started = false

function addLog(t: string, m: string) {
  const cur = logs.value
  if (cur.length && cur[0].t === t && cur[0].m === m) return
  const next = [{ _id: ++logSeq, t, m }, ...cur]
  logs.value = next.length > MAX_LOGS ? next.slice(0, MAX_LOGS) : next
}

function upsertItem(it: Item) {
  const cur = items.value
  const i = cur.findIndex((x) => x.email && x.email === it.email)
  if (i >= 0) {
    if (cur[i].stage === it.stage && cur[i].state === it.state && cur[i].note === it.note) return
    const next = cur.slice()
    next[i] = it
    items.value = next
    return
  }
  const next = [it, ...cur]
  items.value = next.length > MAX_ITEMS ? next.slice(0, MAX_ITEMS) : next
}

async function refreshStat() {
  if (document.hidden) return
  try {
    const r = await fetch('/api/run/stat', { cache: 'no-store' })
    if (r.ok) setStat(await r.json())
  } catch {
    /* 忽略 */
  }
}

async function loadItems() {
  try {
    const r = await fetch('/api/run/items')
    if (!r.ok) return
    const list: Item[] = await r.json()
    items.value = list.slice().reverse().slice(0, MAX_ITEMS)
  } catch {
    /* 忽略 */
  }
}

async function loadHistory() {
  try {
    const r = await fetch('/api/events/history')
    if (!r.ok) return
    const list: { kind: string; at: string; text?: string }[] = await r.json()
    const only = list.filter((e) => e.kind === 'log' && e.text && e.text.trim())
    logs.value = only
      .slice(-MAX_LOGS)
      .reverse()
      .map((e) => ({ _id: ++logSeq, t: e.at, m: e.text as string }))
  } catch {
    /* 忽略 */
  }
}

export async function loadBalance() {
  if (document.hidden) return
  try {
    const r = await fetch('/api/balance', { cache: 'no-store' })
    if (!r.ok) return
    const j = await r.json()
    if (!j.ok) {
      balance.value = j.error === '还没填 API Key' ? '未设置 Key' : '查询失败'
      return
    }
    const n = String(j.raw).split(':').pop()
    const nextBal = isNaN(Number(n)) ? String(j.raw) : Number(n).toFixed(2)
    if (balance.value !== nextBal) balance.value = nextBal
  } catch {
    /* 忽略 */
  }
}

let lastBalAt = 0
function maybeRefreshBalance() {
  const now = Date.now()
  const active = stat.value.running || stat.value.mfa_running
  const interval = active ? 5000 : 25000
  if (now - lastBalAt >= interval) {
    lastBalAt = now
    void loadBalance()
  }
}

/** 首次进站时启动一次；之后切页面不会重复建连。 */
export function ensureLive() {
  if (started) return
  started = true

  refreshStat()
  loadItems()
  loadHistory()
  loadBalance()
  lastBalAt = Date.now()

  poll = window.setInterval(refreshStat, 2500)
  balTimer = window.setInterval(maybeRefreshBalance, 5000)

  es = new EventSource('/api/events')
  es.onmessage = (ev) => {
    try {
      const e = JSON.parse(ev.data)
      if (e.kind === 'log' && typeof e.text === 'string' && e.text.trim()) addLog(e.at, e.text)
      if (e.kind === 'stat') setStat(e.data)
      if (e.kind === 'item') upsertItem(e.data as Item)
    } catch {
      /* 忽略坏帧 */
    }
  }
  // 断流期间可能漏帧，重连后补一次
  es.onerror = () => {
    setTimeout(loadItems, 1200)
  }
}

export function clearLogs() {
  logs.value = []
}

export function useLive() {
  return { stat, items, logs, balance, loadBalance, clearLogs }
}
