<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

type PromoCountryStat = {
  country: string
  country_name: string
  total: number
  free_count: number
  paid_count: number
  checked: number
  no_session: number
  unchecked: number
  eligible: number
  eligible_both: number
  team_free: number
  go_free: number
  team_1usd: number
  discount: number
  none_count: number
  zero_trial: number
  promo_count: number
  zero_trial_rate: number
  promo_rate: number
  plus_free_rate: number
}

type SortKey =
  | 'total'
  | 'free_count'
  | 'checked'
  | 'zero_trial'
  | 'zero_trial_rate'
  | 'promo_count'
  | 'promo_rate'
  | 'plus_free_rate'
  | 'eligible'
  | 'eligible_both'
  | 'team_free'
  | 'go_free'
  | 'team_1usd'
  | 'discount'
  | 'none_count'
  | 'no_session'

const MULTI_SET = new Set(['US', 'MX', 'JP', 'VN', 'IN', 'AU', 'DE', 'FR', 'NL', 'BR', 'PH'])

const rows = ref<PromoCountryStat[]>([])
const loading = ref(false)
const sortBy = ref<SortKey>('zero_trial_rate')
const sortDir = ref<'desc' | 'asc'>('desc')
const minChecked = ref(0)
const onlyMulti = ref(false)
let timer: number | null = null

const filteredRows = computed(() => {
  return rows.value.filter((r) => {
    if (onlyMulti.value && !MULTI_SET.has(r.country)) return false
    if (minChecked.value > 0 && r.checked < minChecked.value) return false
    return true
  })
})

const sortedRows = computed(() => {
  const list = filteredRows.value.slice()
  const dir = sortDir.value === 'desc' ? -1 : 1
  list.sort((a, b) => {
    const va = a[sortBy.value]
    const vb = b[sortBy.value]
    if (va !== vb) return (va - vb) * dir
    if (b.checked !== a.checked) return b.checked - a.checked
    return b.total - a.total
  })
  return list
})

const totals = computed(() => {
  let freeCount = 0
  let checked = 0
  let zeroTrial = 0
  let promoCount = 0
  let plusFree = 0
  for (const r of filteredRows.value) {
    freeCount += r.free_count
    checked += r.checked
    zeroTrial += r.zero_trial
    promoCount += r.promo_count
    plusFree += r.eligible + r.eligible_both
  }
  return {
    countries: filteredRows.value.length,
    freeCount,
    checked,
    zeroTrial,
    promoCount,
    plusFree,
    zeroTrialRate: checked > 0 ? (zeroTrial * 100) / checked : 0,
    promoRate: checked > 0 ? (promoCount * 100) / checked : 0,
  }
})

function setSort(field: SortKey) {
  if (sortBy.value === field) {
    sortDir.value = sortDir.value === 'desc' ? 'asc' : 'desc'
  } else {
    sortBy.value = field
    sortDir.value = 'desc'
  }
}

function sortArrow(field: SortKey) {
  if (sortBy.value !== field) return ' ↕'
  return sortDir.value === 'desc' ? ' ↓' : ' ↑'
}

function fmtPct(v: number, checked: number) {
  if (!checked) return '—'
  return `${v.toFixed(1)}%`
}

async function load() {
  loading.value = true
  try {
    const r = await fetch('/api/accounts/promo-country-stats', { cache: 'no-store' })
    if (!r.ok) return
    const j = await r.json()
    rows.value = Array.isArray(j.items) ? j.items : []
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
  timer = window.setInterval(load, 10000)
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="head">
    <div>
      <h1>优惠国家计数</h1>
      <p>按国家汇总 Free 注册账号的优惠资格分布、0 元试用率与总优惠率（点击表头即可升降序排序）</p>
    </div>
    <div class="row" style="gap: 8px; flex-wrap: wrap">
      <select v-model.number="minChecked" style="width: 120px">
        <option :value="0">全部国家</option>
        <option :value="5">已查 ≥ 5</option>
        <option :value="10">已查 ≥ 10</option>
        <option :value="30">已查 ≥ 30</option>
        <option :value="50">已查 ≥ 50</option>
      </select>
      <button
        type="button"
        :class="onlyMulti ? 'btn-primary' : 'btn-ghost'"
        @click="onlyMulti = !onlyMulti"
      >
        {{ onlyMulti ? '仅看11国轮换 ✓' : '仅看11国轮换' }}
      </button>
      <button class="btn-plain" :disabled="loading" @click="load">刷新</button>
    </div>
  </div>

  <div class="stats promo-kpi">
    <div class="stat">
      <div class="k">覆盖国家</div>
      <div class="v">{{ totals.countries }}</div>
    </div>
    <div class="stat">
      <div class="k">Free 总号 / 已查优惠</div>
      <div class="v kpi-line">
        <span>{{ totals.freeCount }}</span>
        <span class="muted kpi-sub">/ {{ totals.checked }}</span>
      </div>
    </div>
    <div class="stat">
      <div class="k">0 元试用总数 / 率</div>
      <div class="v kpi-line" style="color: var(--ok)">
        <span>{{ totals.zeroTrial }}</span>
        <span class="kpi-sub">({{ totals.zeroTrialRate.toFixed(1) }}%)</span>
      </div>
    </div>
    <div class="stat">
      <div class="k">全部优惠总数 / 率</div>
      <div class="v kpi-line">
        <span>{{ totals.promoCount }}</span>
        <span class="muted kpi-sub">({{ totals.promoRate.toFixed(1) }}%)</span>
      </div>
    </div>
  </div>

  <div class="card promo-table-card">
    <div class="table-wrap promo-table-wrap">
      <table class="promo-stats-table">
        <thead>
          <tr>
            <th class="col-country">国家</th>
            <th class="sortable" title="总账号数" @click="setSort('total')">总号{{ sortArrow('total') }}</th>
            <th class="sortable" title="Free账号数" @click="setSort('free_count')">Free{{ sortArrow('free_count') }}</th>
            <th class="sortable" title="已查优惠数" @click="setSort('checked')">已查{{ sortArrow('checked') }}</th>
            <th class="sortable" title="0元试用率" @click="setSort('zero_trial_rate')">0元率{{ sortArrow('zero_trial_rate') }}</th>
            <th class="sortable" title="0元试用数" @click="setSort('zero_trial')">0元数{{ sortArrow('zero_trial') }}</th>
            <th class="sortable" title="总优惠率" @click="setSort('promo_rate')">优惠率{{ sortArrow('promo_rate') }}</th>
            <th class="sortable" title="总优惠数" @click="setSort('promo_count')">总优惠{{ sortArrow('promo_count') }}</th>
            <th class="sortable" title="Plus首月免费率" @click="setSort('plus_free_rate')">Plus率{{ sortArrow('plus_free_rate') }}</th>
            <th class="sortable" title="Plus首月免费" @click="setSort('eligible')">Plus免{{ sortArrow('eligible') }}</th>
            <th class="sortable" title="Plus+Team免费" @click="setSort('eligible_both')">P+T{{ sortArrow('eligible_both') }}</th>
            <th class="sortable" title="Team首月免费" @click="setSort('team_free')">Team免{{ sortArrow('team_free') }}</th>
            <th class="sortable" title="Go免费" @click="setSort('go_free')">Go免{{ sortArrow('go_free') }}</th>
            <th class="sortable" title="Team $1" @click="setSort('team_1usd')">T$1{{ sortArrow('team_1usd') }}</th>
            <th class="sortable" title="Plus折扣" @click="setSort('discount')">折扣{{ sortArrow('discount') }}</th>
            <th class="sortable" title="无优惠" @click="setSort('none_count')">无优惠{{ sortArrow('none_count') }}</th>
            <th class="sortable" title="401/失效" @click="setSort('no_session')">401{{ sortArrow('no_session') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in sortedRows" :key="r.country">
            <td style="white-space: nowrap">
              <strong>{{ r.country_name }}</strong>
              <span class="muted mono" style="margin-left: 5px; font-size: 11px">{{ r.country }}</span>
            </td>
            <td class="mono">{{ r.total }}</td>
            <td class="mono">{{ r.free_count }}</td>
            <td class="mono">{{ r.checked }}</td>
            <td class="mono" :class="{ 'rate-ok': r.zero_trial_rate >= 10, 'rate-zero': r.checked > 0 && r.zero_trial === 0 }">
              {{ fmtPct(r.zero_trial_rate, r.checked) }}
            </td>
            <td class="mono">
              <span v-if="r.zero_trial > 0" class="tag ok">{{ r.zero_trial }}</span>
              <span v-else class="muted">0</span>
            </td>
            <td class="mono" :class="{ 'rate-ok': r.promo_rate >= 15, 'rate-zero': r.checked > 0 && r.promo_count === 0 }">
              {{ fmtPct(r.promo_rate, r.checked) }}
            </td>
            <td class="mono">{{ r.promo_count }}</td>
            <td class="mono">{{ fmtPct(r.plus_free_rate, r.checked) }}</td>
            <td class="mono">{{ r.eligible }}</td>
            <td class="mono">{{ r.eligible_both }}</td>
            <td class="mono">{{ r.team_free }}</td>
            <td class="mono">{{ r.go_free }}</td>
            <td class="mono">{{ r.team_1usd }}</td>
            <td class="mono">{{ r.discount }}</td>
            <td class="mono muted">{{ r.none_count }}</td>
            <td class="mono muted">{{ r.no_session }}</td>
          </tr>
          <tr v-if="!sortedRows.length">
            <td colspan="17" class="muted" style="text-align: center; padding: 24px">暂无统计数据</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<style scoped>
.promo-kpi .kpi-line {
  display: flex;
  align-items: baseline;
  gap: 6px;
  white-space: nowrap;
}
.promo-kpi .kpi-sub {
  font-size: 13px;
  font-weight: 500;
}
.promo-table-card {
  padding: 10px 12px;
}
.promo-table-wrap {
  overflow-x: auto;
}
.promo-stats-table {
  width: 100%;
  border-collapse: collapse;
  table-layout: auto;
}
.promo-stats-table th.col-country {
  min-width: 82px;
}
.promo-stats-table th.sortable {
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}
.promo-stats-table th.sortable:hover {
  color: var(--ink);
}
.promo-stats-table td,
.promo-stats-table th {
  font-size: 11.5px;
  padding: 7px 4px;
  text-align: center;
  white-space: nowrap;
}
.promo-stats-table th:first-child,
.promo-stats-table td:first-child {
  text-align: left;
  padding-left: 6px;
}
.promo-stats-table .tag {
  padding: 1px 6px;
  font-size: 11px;
}
.rate-ok {
  color: var(--ok);
  font-weight: 600;
}
.rate-zero {
  color: var(--muted);
}
</style>
