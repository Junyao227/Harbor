<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

type ProviderStat = {
  country_id: string
  provider_id: string
  price: number
  stock: number
  ok: number
  fail: number
  total: number
  rate: number
  used: boolean
  consecutive_fails?: number
  cooldown_until?: number
  in_cooldown?: boolean
  updated_at: number
}

type CountryStat = {
  country_id: string
  country_name: string
  ok: number
  fail: number
  total: number
  rate: number
  updated_at: number
  providers?: ProviderStat[]
}

const rows = ref<CountryStat[]>([])
const loading = ref(false)
const sortBy = ref<'ok' | 'fail' | 'rate'>('ok')
const sortDir = ref<'desc' | 'asc'>('desc')
const expanded = ref<Record<string, boolean>>({})
const msg = ref('')
let timer: number | null = null

const sortedRows = computed(() => {
  const list = rows.value.slice()
  const dir = sortDir.value === 'desc' ? -1 : 1
  list.sort((a, b) => {
    const va = a[sortBy.value]
    const vb = b[sortBy.value]
    if (va !== vb) return (va - vb) * dir
    return b.total - a.total
  })
  return list
})

function sortedProviders(list?: ProviderStat[]) {
  const arr = (list || []).slice()
  const dir = sortDir.value === 'desc' ? -1 : 1
  arr.sort((a, b) => {
    // 已使用的卡商排在前面，未使用排后面；同组按当前排序字段排
    if (a.used !== b.used) return a.used ? -1 : 1
    const va = a[sortBy.value]
    const vb = b[sortBy.value]
    if (va !== vb) return (va - vb) * dir
    if (a.price !== b.price) return a.price - b.price
    return b.stock - a.stock
  })
  return arr
}

const totals = computed(() => {
  let ok = 0
  let fail = 0
  for (const r of rows.value) {
    ok += r.ok
    fail += r.fail
  }
  const total = ok + fail
  return { ok, fail, total, rate: total > 0 ? (ok * 100) / total : 0 }
})

function setSort(field: 'ok' | 'fail' | 'rate') {
  if (sortBy.value === field) {
    sortDir.value = sortDir.value === 'desc' ? 'asc' : 'desc'
  } else {
    sortBy.value = field
    sortDir.value = 'desc'
  }
}

function sortArrow(field: 'ok' | 'fail' | 'rate') {
  if (sortBy.value !== field) return ''
  return sortDir.value === 'desc' ? ' ↓' : ' ↑'
}

function toggleExpand(cid: string) {
  expanded.value = { ...expanded.value, [cid]: !expanded.value[cid] }
}

function expandAll(val: boolean) {
  const next: Record<string, boolean> = {}
  for (const r of rows.value) next[r.country_id] = val
  expanded.value = next
}

async function load() {
  loading.value = true
  try {
    const r = await fetch('/api/phone/country-stats', { cache: 'no-store' })
    if (!r.ok) return
    const j = await r.json()
    const items: CountryStat[] = Array.isArray(j.items) ? j.items : []
    rows.value = items
    // 新出现的用过国家默认展开卡商明细
    const nextExp = { ...expanded.value }
    for (const it of items) {
      if (nextExp[it.country_id] === undefined) nextExp[it.country_id] = true
    }
    expanded.value = nextExp
  } finally {
    loading.value = false
  }
}

function cooldownText(until?: number) {
  if (!until) return ''
  const left = Math.max(0, until - Math.floor(Date.now() / 1000))
  const h = Math.floor(left / 3600)
  const m = Math.floor((left % 3600) / 60)
  return `${h}h${m}m`
}

async function uncooldown(p: ProviderStat) {
  const r = await fetch('/api/phone/provider-uncooldown', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ country_id: p.country_id, provider_id: p.provider_id }),
  })
  if (r.ok) {
    msg.value = `已解除卡商 ${p.provider_id} 的 24h 冷却`
    await load()
  }
}

async function resetStats() {
  const r = await fetch('/api/phone/country-stats/reset', { method: 'POST' })
  if (r.ok) {
    rows.value = []
    expanded.value = {}
    msg.value = '已清空国家与卡商接码统计'
  }
}

onMounted(() => {
  load()
  timer = window.setInterval(load, 5000)
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="head">
    <div>
      <h1>接码国家计数（含全量卡商明细）</h1>
      <p>实时记录各用过国家及其全部卡商（含未使用卡商）的成功、失败、总尝试与成功率</p>
    </div>
    <div class="row">
      <button class="btn-ghost" :disabled="!rows.length" @click="expandAll(true)">全部展开</button>
      <button class="btn-ghost" :disabled="!rows.length" @click="expandAll(false)">全部收起</button>
      <button class="btn-plain" :disabled="loading" @click="load">刷新</button>
      <button class="btn-ghost" :disabled="!rows.length" @click="resetStats">清空统计</button>
    </div>
  </div>

  <p v-if="msg" class="hint">{{ msg }}</p>

  <div class="stats">
    <div class="stat">
      <span>已用国家数</span>
      <b>{{ rows.length }}</b>
    </div>
    <div class="stat ok">
      <span>号码成功总数</span>
      <b>{{ totals.ok }}</b>
    </div>
    <div class="stat bad">
      <span>号码失败总数</span>
      <b>{{ totals.fail }}</b>
    </div>
    <div class="stat">
      <span>综合号码通过率</span>
      <b>{{ totals.rate.toFixed(1) }}%</b>
    </div>
  </div>

  <div class="card">
    <div class="row" style="justify-content: space-between; align-items: center; margin-bottom: 10px">
      <h2 style="margin: 0">各国家与卡商接码排行</h2>
      <div class="row" style="gap: 6px">
        <button class="btn-ghost" :class="{ 'btn-plain': sortBy === 'ok' }" @click="setSort('ok')">
          按成功数量{{ sortArrow('ok') }}
        </button>
        <button class="btn-ghost" :class="{ 'btn-plain': sortBy === 'fail' }" @click="setSort('fail')">
          按失败数量{{ sortArrow('fail') }}
        </button>
        <button class="btn-ghost" :class="{ 'btn-plain': sortBy === 'rate' }" @click="setSort('rate')">
          按成功率{{ sortArrow('rate') }}
        </button>
      </div>
    </div>

    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th style="width: 36px"></th>
            <th>国家 ID</th>
            <th>国家名称</th>
            <th style="cursor: pointer" @click="setSort('ok')">成功数量{{ sortArrow('ok') }}</th>
            <th style="cursor: pointer" @click="setSort('fail')">失败数量{{ sortArrow('fail') }}</th>
            <th>总尝试</th>
            <th style="cursor: pointer" @click="setSort('rate')">成功率{{ sortArrow('rate') }}</th>
            <th>卡商数</th>
          </tr>
        </thead>
        <tbody>
          <template v-for="r in sortedRows" :key="r.country_id">
            <tr style="cursor: pointer; background: rgba(255,255,255,0.02)" @click="toggleExpand(r.country_id)">
              <td class="mono">{{ expanded[r.country_id] ? '▾' : '▸' }}</td>
              <td class="mono">{{ r.country_id }}</td>
              <td><strong>{{ r.country_name || 'Country #' + r.country_id }}</strong></td>
              <td class="mono" style="color: var(--ok, #4ade80)">{{ r.ok }}</td>
              <td class="mono" style="color: var(--danger, #f87171)">{{ r.fail }}</td>
              <td class="mono">{{ r.total }}</td>
              <td>
                <span class="tag" :class="{ ok: r.rate >= 30, bad: r.total >= 3 && r.rate === 0 }">
                  {{ r.rate.toFixed(1) }}%
                </span>
              </td>
              <td class="mono muted">{{ (r.providers || []).length }} 个</td>
            </tr>
            <tr v-if="expanded[r.country_id]">
              <td colspan="8" style="padding: 8px 14px 14px 36px; background: rgba(0,0,0,0.18)">
                <div v-if="r.providers && r.providers.length" style="max-height: 280px; overflow: auto">
                  <table>
                    <thead>
                      <tr>
                        <th>卡商 ID</th>
                        <th>状态</th>
                        <th>实时单价 ($)</th>
                        <th>实时库存</th>
                        <th>成功数量</th>
                        <th>失败数量</th>
                        <th>总尝试</th>
                        <th>成功率</th>
                      </tr>
                    </thead>
                    <tbody>
                      <tr v-for="p in sortedProviders(r.providers)" :key="r.country_id + '-' + p.provider_id">
                        <td class="mono">{{ p.provider_id }}</td>
                        <td>
                          <span v-if="p.in_cooldown" class="tag bad" style="font-size: 11px">
                            冷却中 ({{ cooldownText(p.cooldown_until) }})
                          </span>
                          <span v-else class="tag" :class="{ ok: p.used }" style="font-size: 11px">
                            {{ p.used ? '已使用' : '未使用' }}
                          </span>
                          <button
                            v-if="p.in_cooldown"
                            type="button"
                            class="btn-ghost"
                            style="padding: 1px 6px; font-size: 11px; margin-left: 4px"
                            @click.stop="uncooldown(p)"
                          >
                            解冻
                          </button>
                        </td>
                        <td class="mono">{{ p.price > 0 ? '$' + p.price.toFixed(3) : '—' }}</td>
                        <td class="mono">{{ p.stock }}</td>
                        <td class="mono" style="color: var(--ok, #4ade80)">{{ p.ok }}</td>
                        <td class="mono" style="color: var(--danger, #f87171)">{{ p.fail }}</td>
                        <td class="mono">{{ p.total }}</td>
                        <td>
                          <span class="tag" :class="{ ok: p.used && p.rate >= 30, bad: p.total >= 3 && p.rate === 0 }">
                            {{ p.rate.toFixed(1) }}%
                          </span>
                        </td>
                      </tr>
                    </tbody>
                  </table>
                </div>
                <div v-else class="muted" style="font-size: 12px">暂无该国家的卡商列表</div>
              </td>
            </tr>
          </template>
          <tr v-if="!sortedRows.length">
            <td colspan="8" class="empty">暂无国家接码记录（开始 Q6 接码后将自动展示各国家及其全部卡商统计）</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>
