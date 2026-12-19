<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ensureLive, useLive } from '../live'

type WatchRecord = {
  at: number
  email: string
  action: string
  ok: boolean
  country?: string
  currency?: string
  plus?: number
  detail?: string
}

type WatchRow = {
  id: number
  email: string
  session_at: number
  price_country: string
  price_currency: string
  price_plus: number
  price_pro: number
  price_at: number
  promo_state: string
  promo_label: string
}

const { logs } = useLive()

const state = ref({
  enabled: true,
  interval_hours: 6,
  price_watch_concurrency: 10,
  running: false,
  priced_ok: 0,
  overview: { total: 0, refreshed: 0, unrefreshed: 0, due: 0, priced: 0, unpriced: 0 },
  recent_prices: [] as WatchRecord[],
})

const priceConc = ref(10)
const savingConc = ref(false)

const filter = ref<'priced' | 'unpriced' | 'all'>('priced')
const q = ref('')
const page = ref(1)
const size = ref(20)
const rows = ref<WatchRow[]>([])
const total = ref(0)
const pages = ref(1)
const busy = ref(false)
const singleBusy = ref<number | null>(null)
const msg = ref('')

let timer: number | null = null
let searchTimer: number | null = null

const priceLogs = computed(() =>
  logs.value.filter((l) => /优惠价|查价/i.test(l.m)),
)

function fmtTime(ts: number) {
  if (!ts) return '—'
  return new Date(ts * 1000).toLocaleString()
}

function fmtPrice(cur: string, val: number) {
  if (!val) return '—'
  const n = val.toLocaleString(undefined, { maximumFractionDigits: 2 })
  return cur ? `${cur} ${n}` : n
}

function isPromoGood(st: string) {
  return ['eligible', 'eligible_both', 'team_free', 'go_free', 'team_1usd', 'discount'].includes(st)
}

function isPromoBad(st: string) {
  return ['no_session', 'banned', 'error'].includes(st)
}

async function loadState(syncCfg = false) {
  try {
    const r = await fetch('/api/accounts/session-watcher', { cache: 'no-store' })
    if (r.ok) {
      const j = await r.json()
      state.value = {
        ...state.value,
        ...j,
        overview: j.overview ?? state.value.overview,
        recent_prices: Array.isArray(j.recent_prices) ? j.recent_prices : [],
      }
      if (syncCfg) {
        priceConc.value = Number(j.price_watch_concurrency || 10)
      }
    }
  } catch {
    /* 忽略 */
  }
}

async function savePriceConc() {
  savingConc.value = true
  try {
    const conc = Math.min(100, Math.max(1, Number(priceConc.value) || 10))
    const r = await fetch('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ price_watch_concurrency: conc }),
    })
    if (r.ok) {
      priceConc.value = conc
      msg.value = `查价并发已保存为 ${conc} 线程`
      await loadState(true)
    }
  } finally {
    savingConc.value = false
  }
}

async function loadList() {
  const u = `/api/accounts/watch-list?filter=${filter.value}&page=${page.value}&size=${size.value}&q=${encodeURIComponent(q.value)}`
  const r = await fetch(u, { cache: 'no-store' })
  if (!r.ok) return
  const j = await r.json()
  rows.value = j.items ?? []
  total.value = j.total ?? 0
  pages.value = j.pages ?? 1
}

async function runBatch(ids?: number[]) {
  busy.value = true
  msg.value = ''
  try {
    const r = await fetch('/api/accounts/price-watch/run', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(ids && ids.length ? { ids } : { limit: 30 }),
    })
    const j = await r.json().catch(() => ({}))
    if (r.ok) {
      msg.value = `查价完成：${j.msg || `成功 ${j.ok || 0}`}`
      await loadState()
      await loadList()
    }
  } finally {
    busy.value = false
  }
}

async function runOne(row: WatchRow) {
  singleBusy.value = row.id
  try {
    await runBatch([row.id])
  } finally {
    singleBusy.value = null
  }
}

function onSearch() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => {
    page.value = 1
    void loadList()
  }, 300)
}

watch([filter, page, size], () => {
  void loadList()
})

onMounted(() => {
  ensureLive()
  void loadState(true)
  void loadList()
  timer = window.setInterval(() => {
    void loadState(false)
    void loadList()
  }, 6000)
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
  if (searchTimer) clearTimeout(searchTimer)
})
</script>

<template>
  <div class="head">
    <div>
      <h1>自动查优惠价</h1>
      <p>会话刷新成功后自动查询地区 Plus / Pro 优惠价并落库，也可在此一键补查未查价账号</p>
    </div>
    <div class="row" style="gap: 8px">
      <span class="muted" style="font-size: 12px">查价并发（1–100）</span>
      <input v-model.number="priceConc" type="number" min="1" max="100" style="width: 72px" />
      <button class="btn-ghost" :disabled="savingConc" @click="savePriceConc">
        {{ savingConc ? '保存中…' : '保存' }}
      </button>
      <button class="btn-plain" :disabled="busy || !rows.length" @click="runBatch(rows.map((x) => x.id))">
        重查当前页
      </button>
      <button class="btn-primary" :disabled="busy" @click="runBatch()">
        {{ busy ? '查价中…' : '补查未查价' }}
      </button>
    </div>
  </div>

  <div class="stats" style="grid-template-columns: repeat(4, minmax(0, 1fr))">
    <div class="stat">
      <div class="k">已查价账号</div>
      <div class="v" style="color: var(--ok)">{{ state.overview.priced }}</div>
    </div>
    <div class="stat">
      <div class="k">未查价账号</div>
      <div class="v">{{ state.overview.unpriced }}</div>
    </div>
    <div class="stat">
      <div class="k">覆盖率</div>
      <div class="v">
        {{ state.overview.total ? ((state.overview.priced * 100) / state.overview.total).toFixed(1) : '0.0' }}%
      </div>
    </div>
    <div class="stat">
      <div class="k">本轮自动/手动查价更新</div>
      <div class="v" style="color: var(--ok)">{{ state.priced_ok }}</div>
    </div>
  </div>

  <div v-if="msg" class="card" style="padding: 10px 16px; color: var(--ok); font-size: 13px">{{ msg }}</div>

  <div class="grid cols-2" style="grid-template-columns: repeat(2, minmax(0, 1fr)); margin-bottom: 14px">
    <div class="card" style="margin-bottom: 0; min-width: 0; overflow: hidden">
      <div class="row" style="justify-content: space-between; margin-bottom: 8px">
        <h2 style="margin: 0">最近查价记录</h2>
        <span class="muted" style="font-size: 12px">{{ state.recent_prices.length }} 条</span>
      </div>
      <div style="height: 220px; overflow-y: auto">
        <div
          v-for="(rec, idx) in state.recent_prices"
          :key="idx"
          style="display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 6px 0; border-bottom: 1px solid var(--line); font-size: 12px"
        >
          <span class="mono" style="flex: 0 0 auto; max-width: 48%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap" :title="rec.email">{{ rec.email }}</span>
          <span style="display: flex; align-items: center; gap: 6px; min-width: 0; overflow: hidden">
            <span class="tag" style="flex: 0 0 auto" :class="{ ok: rec.ok, bad: !rec.ok }">{{ rec.action }}</span>
            <span v-if="rec.country" class="mono" style="flex: 0 0 auto">{{ rec.country }}</span>
            <span v-if="rec.plus" class="mono" style="flex: 0 0 auto; color: var(--ok)">
              {{ fmtPrice(rec.currency || '', rec.plus) }}
            </span>
            <span
              v-if="rec.detail"
              class="muted"
              style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap"
              :title="rec.detail"
            >
              {{ rec.detail }}
            </span>
          </span>
        </div>
        <div v-if="!state.recent_prices.length" class="muted" style="padding: 16px 0; font-size: 12px">
          暂无查价记录，等待会话刷新后自动触发或点击右上角「补查未查价」
        </div>
      </div>
    </div>

    <div class="card" style="margin-bottom: 0; min-width: 0; overflow: hidden">
      <div class="row" style="justify-content: space-between; margin-bottom: 8px">
        <h2 style="margin: 0">查价实时日志</h2>
        <span class="muted" style="font-size: 12px">最新在上</span>
      </div>
      <div class="log" style="height: 220px">
        <div v-for="l in priceLogs.slice(0, 120)" :key="l._id" class="l">
          <span class="t">{{ l.t }}</span>
          <span class="m">{{ l.m }}</span>
        </div>
        <div v-if="!priceLogs.length" class="muted" style="font-size: 12px">等待查价日志…</div>
      </div>
    </div>
  </div>

  <div class="tabs">
    <button :class="{ on: filter === 'priced' }" @click="filter = 'priced'; page = 1">
      已查价 <span class="muted" style="margin-left: 4px">{{ state.overview.priced }}</span>
    </button>
    <button :class="{ on: filter === 'unpriced' }" @click="filter = 'unpriced'; page = 1">
      未查价 <span class="muted" style="margin-left: 4px">{{ state.overview.unpriced }}</span>
    </button>
    <button :class="{ on: filter === 'all' }" @click="filter = 'all'; page = 1">
      全部活跃账号 <span class="muted" style="margin-left: 4px">{{ state.overview.total }}</span>
    </button>
  </div>

  <div class="card">
    <div class="row" style="margin-bottom: 10px">
      <input v-model="q" placeholder="按邮箱搜索…" style="max-width: 260px" @input="onSearch" />
      <select v-model.number="size" style="max-width: 120px">
        <option :value="20">每页 20</option>
        <option :value="50">每页 50</option>
        <option :value="100">每页 100</option>
      </select>
    </div>

    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>账号</th>
            <th>地区</th>
            <th>真实优惠资格</th>
            <th>标价（Plus / Pro）</th>
            <th>查价时间</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in rows" :key="r.id">
            <td class="mono">{{ r.email }}</td>
            <td class="mono">{{ r.price_country || '—' }}</td>
            <td>
              <span
                v-if="r.promo_label"
                class="tag"
                :class="{ ok: isPromoGood(r.promo_state), bad: isPromoBad(r.promo_state) }"
              >
                {{ r.promo_label }}
              </span>
              <span v-else-if="r.price_at" class="muted">旧标价（待重查）</span>
              <span v-else class="muted">未查</span>
            </td>
            <td class="mono" style="font-size: 12px">
              {{ fmtPrice(r.price_currency, r.price_plus) }} / {{ fmtPrice(r.price_currency, r.price_pro) }}
            </td>
            <td class="mono" style="font-size: 12px">{{ fmtTime(r.price_at) }}</td>
            <td>
              <button
                class="btn-ghost"
                style="padding: 4px 8px; font-size: 12px"
                :disabled="singleBusy === r.id || busy"
                @click="runOne(r)"
              >
                {{ singleBusy === r.id ? '查询中…' : '查优惠' }}
              </button>
            </td>
          </tr>
          <tr v-if="!rows.length">
            <td colspan="6" class="empty">当前筛选下暂无账号</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="pager">
      <span>共 {{ total }} 条 · 第 {{ page }}/{{ pages }} 页</span>
      <div class="row">
        <button class="btn-plain" :disabled="page <= 1" @click="page--">上一页</button>
        <button class="btn-plain" :disabled="page >= pages" @click="page++">下一页</button>
      </div>
    </div>
  </div>
</template>
