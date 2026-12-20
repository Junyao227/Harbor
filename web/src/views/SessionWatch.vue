<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ensureLive, useLive } from '../live'

type WatchRecord = {
  at: number
  email: string
  action: string
  ok: boolean
  country?: string
  detail?: string
}

type WatchRow = {
  id: number
  email: string
  has_2fa: boolean
  phone: string
  session_at: number
  session_checked_at: number
  next_check_at: number
  price_country: string
  error: string
}

const { logs } = useLive()

const state = ref({
  enabled: true,
  interval_hours: 6,
  session_watch_concurrency: 5,
  price_watch_concurrency: 10,
  running: false,
  last_tick_at: 0,
  checked_total: 0,
  refreshed_ok: 0,
  deleted_found: 0,
  priced_ok: 0,
  failed_total: 0,
  overview: { total: 0, refreshed: 0, unrefreshed: 0, due: 0, priced: 0, unpriced: 0 },
  recent_sessions: [] as WatchRecord[],
})

const autoCheck = ref(true)
const intervalHours = ref(6)
const watchConc = ref(5)
const savingCfg = ref(false)
const triggering = ref(false)
const msg = ref('')

const filter = ref<'due' | 'unrefreshed' | 'refreshed' | 'all'>('due')
const q = ref('')
const page = ref(1)
const size = ref(20)
const rows = ref<WatchRow[]>([])
const total = ref(0)
const pages = ref(1)
const refreshingId = ref<number | null>(null)

let timer: number | null = null
let searchTimer: number | null = null

const watchLogs = computed(() =>
  logs.value.filter((l) => /\[定时巡检\]|会话|重登|已删除/i.test(l.m)),
)

function fmtTime(ts: number) {
  if (!ts) return '—'
  return new Date(ts * 1000).toLocaleString()
}

function fmtNext(ts: number) {
  if (!ts) return '待立即巡检'
  const diff = ts - Math.floor(Date.now() / 1000)
  if (diff <= 0) return '已到期'
  const h = Math.floor(diff / 3600)
  const m = Math.floor((diff % 3600) / 60)
  return h > 0 ? `${h}h ${m}m 后` : `${m}m 后`
}

async function loadState(syncCfg = false) {
  try {
    const r = await fetch('/api/accounts/session-watcher', { cache: 'no-store' })
    if (!r.ok) return
    const j = await r.json()
    state.value = {
      ...state.value,
      ...j,
      overview: j.overview ?? state.value.overview,
      recent_sessions: Array.isArray(j.recent_sessions) ? j.recent_sessions : [],
    }
    if (syncCfg) {
      autoCheck.value = !!j.enabled
      intervalHours.value = Number(j.interval_hours || 6)
      watchConc.value = Number(j.session_watch_concurrency || 5)
    }
  } catch {
    /* 忽略 */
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

async function saveCfg() {
  savingCfg.value = true
  msg.value = ''
  try {
    const hrs = Number(intervalHours.value) > 0 ? Number(intervalHours.value) : 6
    const conc = Math.min(1000, Math.max(1, Number(watchConc.value) || 5))
    const r = await fetch('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        auto_session_check: autoCheck.value,
        session_check_hours: hrs,
        session_watch_concurrency: conc,
      }),
    })
    if (r.ok) {
      msg.value = '巡检配置已保存'
      await loadState(true)
      await loadList()
    }
  } finally {
    savingCfg.value = false
  }
}

async function runNow() {
  triggering.value = true
  msg.value = ''
  try {
    await fetch('/api/accounts/session-watcher/run', { method: 'POST' })
    msg.value = '已触发一批定时会话巡检'
    setTimeout(() => {
      void loadState(false)
      void loadList()
    }, 1000)
  } finally {
    triggering.value = false
  }
}

async function retryUnrefreshed() {
  triggering.value = true
  msg.value = ''
  try {
    const r = await fetch('/api/accounts/session-watcher/retry-unrefreshed', { method: 'POST' })
    const j = await r.json().catch(() => ({}))
    msg.value = `已重置 ${j.reset ?? 0} 个未刷新账号，正在立即重检…`
    setTimeout(() => {
      void loadState(false)
      void loadList()
    }, 1000)
  } finally {
    triggering.value = false
  }
}

async function refreshOne(row: WatchRow) {
  refreshingId.value = row.id
  try {
    const r = await fetch('/api/accounts/session', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids: [row.id] }),
    })
    if (r.ok) {
      const j = await r.json()
      msg.value = j.ok ? `${row.email} 会话刷新成功` : `${row.email} 刷新失败`
      await loadState(false)
      await loadList()
    }
  } finally {
    refreshingId.value = null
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
      <h1>定时会话巡检</h1>
      <p>按单账号周期自动检查会话有效性；失效自动重登刷新，命中已删除自动归类，刷新成功后自动查优惠价</p>
    </div>
    <div class="row">
      <button class="btn-plain" :disabled="triggering || state.overview.unrefreshed === 0" @click="retryUnrefreshed">
        重检全部未刷新 ({{ state.overview.unrefreshed }})
      </button>
      <button class="btn-primary" :disabled="triggering || state.running" @click="runNow">
        {{ state.running || triggering ? '巡检运行中…' : '立即巡检一批' }}
      </button>
    </div>
  </div>

  <div class="stats" style="grid-template-columns: repeat(5, minmax(0, 1fr))">
    <div class="stat">
      <div class="k">巡检状态</div>
      <div class="v" :style="{ color: state.running ? 'var(--ok)' : state.enabled ? 'var(--fg)' : 'var(--muted)' }">
        {{ state.running ? '运行中' : state.enabled ? '待命中' : '已关闭' }}
      </div>
    </div>
    <div class="stat">
      <div class="k">待巡检（已到期）</div>
      <div class="v">{{ state.overview.due }}</div>
    </div>
    <div class="stat">
      <div class="k">已刷新 / 未刷新</div>
      <div class="v">{{ state.overview.refreshed }} / {{ state.overview.unrefreshed }}</div>
    </div>
    <div class="stat">
      <div class="k">本轮刷新成功</div>
      <div class="v" style="color: var(--ok)">{{ state.refreshed_ok }}</div>
    </div>
    <div class="stat">
      <div class="k">识别已删除 / 失败</div>
      <div class="v" style="color: var(--danger)">{{ state.deleted_found }} / {{ state.failed_total }}</div>
    </div>
  </div>

  <div class="card">
    <div class="row" style="justify-content: space-between; flex-wrap: wrap; gap: 12px">
      <label class="switch">
        <input v-model="autoCheck" type="checkbox" />
        <span class="track"></span>
        <span>开启后台自动定时会话巡检</span>
      </label>
      <div class="row" style="gap: 8px">
        <span class="muted" style="font-size: 12px">单账号间隔（小时）</span>
        <input v-model.number="intervalHours" type="number" min="0.5" step="0.5" style="width: 80px" />
        <span class="muted" style="font-size: 12px">巡检并发（1–1000）</span>
        <input v-model.number="watchConc" type="number" min="1" max="1000" style="width: 82px" />
        <button class="btn-plain" :disabled="savingCfg" @click="saveCfg">
          {{ savingCfg ? '保存中…' : '保存设置' }}
        </button>
        <span v-if="msg" style="font-size: 12px; color: var(--ok)">{{ msg }}</span>
      </div>
    </div>
  </div>

  <div class="grid cols-2" style="grid-template-columns: repeat(2, minmax(0, 1fr)); margin-bottom: 14px">
    <div class="card" style="margin-bottom: 0; min-width: 0; overflow: hidden">
      <div class="row" style="justify-content: space-between; margin-bottom: 8px">
        <h2 style="margin: 0">最近巡检记录</h2>
        <span class="muted" style="font-size: 12px">{{ state.recent_sessions.length }} 条</span>
      </div>
      <div style="height: 220px; overflow-y: auto">
        <div
          v-for="(rec, idx) in state.recent_sessions"
          :key="idx"
          style="display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 6px 0; border-bottom: 1px solid var(--line); font-size: 12px"
        >
          <span class="mono" style="flex: 0 0 auto; max-width: 48%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap" :title="rec.email">{{ rec.email }}</span>
          <span style="display: flex; align-items: center; gap: 6px; min-width: 0; overflow: hidden">
            <span class="tag" style="flex: 0 0 auto" :class="{ ok: rec.ok, bad: !rec.ok }">{{ rec.action }}</span>
            <span v-if="rec.country" class="muted" style="flex: 0 0 auto">{{ rec.country }}</span>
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
        <div v-if="!state.recent_sessions.length" class="muted" style="padding: 16px 0; font-size: 12px">
          暂无巡检记录，等待后台定时触发或点击右上角「立即巡检一批」
        </div>
      </div>
    </div>

    <div class="card" style="margin-bottom: 0; min-width: 0; overflow: hidden">
      <div class="row" style="justify-content: space-between; margin-bottom: 8px">
        <h2 style="margin: 0">巡检实时日志</h2>
        <span class="muted" style="font-size: 12px">最新在上</span>
      </div>
      <div class="log" style="height: 220px">
        <div v-for="l in watchLogs.slice(0, 120)" :key="l._id" class="l">
          <span class="t">{{ l.t }}</span>
          <span class="m">{{ l.m }}</span>
        </div>
        <div v-if="!watchLogs.length" class="muted" style="font-size: 12px">等待巡检日志…</div>
      </div>
    </div>
  </div>

  <div class="tabs">
    <button :class="{ on: filter === 'due' }" @click="filter = 'due'; page = 1">
      待巡检（已到期） <span class="muted" style="margin-left: 4px">{{ state.overview.due }}</span>
    </button>
    <button :class="{ on: filter === 'unrefreshed' }" @click="filter = 'unrefreshed'; page = 1">
      未刷新 <span class="muted" style="margin-left: 4px">{{ state.overview.unrefreshed }}</span>
    </button>
    <button :class="{ on: filter === 'refreshed' }" @click="filter = 'refreshed'; page = 1">
      已刷新 <span class="muted" style="margin-left: 4px">{{ state.overview.refreshed }}</span>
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
            <th>会话状态</th>
            <th>地区</th>
            <th>上次刷新时间</th>
            <th>上次巡检时间</th>
            <th>下次自动巡检</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in rows" :key="r.id">
            <td class="mono">{{ r.email }}</td>
            <td>
              <span v-if="r.session_at" class="tag ok">已刷新</span>
              <span v-else class="tag">未刷新</span>
            </td>
            <td class="mono">{{ r.price_country || '—' }}</td>
            <td class="mono" style="font-size: 12px">{{ fmtTime(r.session_at) }}</td>
            <td class="mono" style="font-size: 12px">{{ fmtTime(r.session_checked_at) }}</td>
            <td class="mono" style="font-size: 12px">{{ fmtNext(r.next_check_at) }}</td>
            <td>
              <button
                class="btn-ghost"
                style="padding: 4px 8px; font-size: 12px"
                :disabled="refreshingId === r.id"
                @click="refreshOne(r)"
              >
                {{ refreshingId === r.id ? '刷新中…' : '立即刷新' }}
              </button>
            </td>
          </tr>
          <tr v-if="!rows.length">
            <td colspan="7" class="empty">当前筛选下暂无账号</td>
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
