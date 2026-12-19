<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

import { t, tf } from '../i18n'
import { ensureLive, useLive } from '../live'

type Row = { id: number; email: string; q: number }
type Failed = { id: number; email: string; reason: string; times: number }
type Offer = {
  country_id: string
  country_zh: string
  country_en: string
  service: string
  service_name: string
  cost: number
  count: number
}

const phases = [
  { q: 1, key: 'async.q1' },
  { q: 2, key: 'async.q2' },
  { q: 3, key: 'async.q3' },
  { q: 4, key: 'async.q4' },
  { q: 5, key: 'async.q5' },
  { q: 6, key: 'async.q6' },
]

const rows = ref<Row[]>([])
const failed = ref<Failed[]>([])
const running = ref(false)
const { logs, items } = useLive()
const msg = ref('')
const picked = ref<Set<number>>(new Set())
let timer: number | null = null

const phoneCfg = ref({
  add_phone: false,
  phone_service: 'dr',
  phone_min_price: 0.03,
  phone_max_price: 0.09,
  phone_country: '',
})
const offers = ref<Offer[]>([])
const offersLoading = ref(false)
const offersErr = ref('')
const phoneSaving = ref(false)

const selectedCountryIds = computed(() =>
  phoneCfg.value.phone_country
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean),
)

function isCountrySelected(cid: string) {
  return selectedCountryIds.value.includes(cid)
}

function toggleCountry(cid: string) {
  const set = new Set(selectedCountryIds.value)
  if (set.has(cid)) set.delete(cid)
  else set.add(cid)
  phoneCfg.value.phone_country = [...set].join(',')
  void savePhoneSettings()
}

function selectAllOffers() {
  phoneCfg.value.phone_country = offers.value.map((o) => o.country_id).join(',')
  void savePhoneSettings()
}

function clearCountries() {
  phoneCfg.value.phone_country = ''
  void savePhoneSettings()
}

async function loadPhoneSettings() {
  try {
    const r = await fetch('/api/settings')
    if (!r.ok) return
    const j = await r.json()
    phoneCfg.value = {
      add_phone: !!j.add_phone,
      phone_service: j.phone_service || 'dr',
      phone_min_price: typeof j.phone_min_price === 'number' ? j.phone_min_price : 0.03,
      phone_max_price: typeof j.phone_max_price === 'number' && j.phone_max_price > 0 ? j.phone_max_price : 0.09,
      phone_country: j.phone_country || '',
    }
  } catch {
    /* 忽略 */
  }
}

async function savePhoneSettings() {
  phoneSaving.value = true
  try {
    const r = await fetch('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(phoneCfg.value),
    })
    if (r.ok) {
      msg.value = `已保存 add-phone 配置（${phoneCfg.value.add_phone ? '已启用' : '已关闭'} · ${phoneCfg.value.phone_service} · $${phoneCfg.value.phone_min_price}-${phoneCfg.value.phone_max_price}）`
    } else {
      const j = await r.json().catch(() => ({}))
      msg.value = j.error ?? '保存失败'
    }
  } finally {
    phoneSaving.value = false
  }
}

async function fetchOffers() {
  offersLoading.value = true
  offersErr.value = ''
  try {
    const qs = new URLSearchParams({
      service: phoneCfg.value.phone_service || 'dr',
      min: String(phoneCfg.value.phone_min_price),
      max: String(phoneCfg.value.phone_max_price),
    })
    const r = await fetch(`/api/smsbower/offers?${qs.toString()}`)
    const j = await r.json().catch(() => ({}))
    if (!r.ok) {
      offersErr.value = j.error ?? `查询失败 (HTTP ${r.status})`
      offers.value = []
      return
    }
    offers.value = Array.isArray(j.offers) ? j.offers : []
  } catch (e: any) {
    offersErr.value = String(e?.message || e || '查询失败')
  } finally {
    offersLoading.value = false
  }
}

function byQ(q: number) {
  return rows.value.filter((r) => r.q === q)
}

const allPicked = computed(
  () => failed.value.length > 0 && failed.value.every((f) => picked.value.has(f.id)),
)

async function loadBoard() {
  try {
    const r = await fetch('/api/mfa/board')
    if (r.ok) {
      const j = await r.json()
      rows.value = j.rows ?? []
      running.value = !!j.running
    }
    const rf = await fetch('/api/mfa/failed')
    if (rf.ok) failed.value = await rf.json()
  } catch {
    /* 忽略 */
  }
}

function toggle(id: number) {
  const s = new Set(picked.value)
  s.has(id) ? s.delete(id) : s.add(id)
  picked.value = s
}

function toggleAll() {
  if (allPicked.value) picked.value = new Set()
  else picked.value = new Set(failed.value.map((f) => f.id))
}

async function retry(all: boolean) {
  const ids = all ? [] : [...picked.value]
  const r = await fetch('/api/mfa/retry', { method: 'POST', body: JSON.stringify({ ids, all }) })
  if (!r.ok) {
    const j = await r.json().catch(() => ({}))
    msg.value = j.error ?? t('acc.pushFailed')
    return
  }
  const j = await r.json()
  msg.value = tf('async.retried', { n: j.queued })
  picked.value = new Set()
  await loadBoard()
}

async function startAll() {
  const r = await fetch('/api/mfa/start', { method: 'POST', body: JSON.stringify({ all: true }) })
  const j = await r.json().catch(() => ({ queued: 0 }))
  msg.value = j.error ?? tf('async.queued', { n: j.queued })
  await loadBoard()
}

onMounted(() => {
  ensureLive()
  loadBoard()
  loadPhoneSettings()
  timer = window.setInterval(loadBoard, 3000)
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="head">
    <div>
      <h1>{{ t('async.title') }}</h1>
      <p>{{ t('async.sub') }}</p>
    </div>
    <div class="row">
      <button class="btn-primary" :disabled="running" @click="startAll">{{ t('async.pushAll') }}</button>
      <button class="btn-plain" :disabled="!failed.length" @click="retry(true)">{{ t('async.retryAll') }}</button>
    </div>
  </div>

  <p v-if="msg" class="hint">{{ msg }}</p>

  <div class="card" style="margin-bottom: 14px">
    <div class="row" style="justify-content: space-between; align-items: center; margin-bottom: 10px">
      <h2 style="margin: 0">
        Q6 · add-phone 接码配置（smsbower）
        <span class="tag" :class="{ ok: phoneCfg.add_phone }" style="margin-left: 8px">
          {{ phoneCfg.add_phone ? '已在工作台开启' : '未开启（在工作台开关）' }}
        </span>
      </h2>
      <div class="row">
        <button class="btn-plain" :disabled="offersLoading" @click="fetchOffers">
          {{ offersLoading ? '查询报价中…' : '获取 smsbower 国家与报价' }}
        </button>
        <button class="btn-primary" :disabled="phoneSaving" @click="savePhoneSettings">
          {{ phoneSaving ? '保存中…' : '保存配置' }}
        </button>
      </div>
    </div>
    <div class="grid cols-4" style="display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 10px">
      <div>
        <label class="f">服务代码（OpenAI = dr）</label>
        <input v-model.trim="phoneCfg.phone_service" type="text" placeholder="dr" />
      </div>
      <div>
        <label class="f">最低价 ($)</label>
        <input v-model.number="phoneCfg.phone_min_price" type="number" step="0.005" min="0" />
      </div>
      <div>
        <label class="f">最高价 ($)</label>
        <input v-model.number="phoneCfg.phone_max_price" type="number" step="0.005" min="0.01" />
      </div>
      <div>
        <label class="f">国家 ID（多选逗号分隔，留空自动轮选，Q6 支持 50 次换号重试）</label>
        <input v-model.trim="phoneCfg.phone_country" type="text" placeholder="如 31,25,16,15（留空 = 全部轮选）" />
      </div>
    </div>
    <div v-if="selectedCountryIds.length" class="row" style="margin-top: 8px; gap: 6px; flex-wrap: wrap; align-items: center">
      <span class="muted" style="font-size: 12px">已选 {{ selectedCountryIds.length }} 个国家：</span>
      <span
        v-for="cid in selectedCountryIds"
        :key="cid"
        class="tag ok"
        style="cursor: pointer"
        title="点击取消选择"
        @click="toggleCountry(cid)"
      >
        {{ offers.find((o) => o.country_id === cid)?.country_zh || 'ID' }} ({{ cid }}) ×
      </span>
      <button type="button" class="btn-ghost" style="padding: 2px 8px; font-size: 12px" @click="clearCountries">
        清空（自动全部轮选）
      </button>
    </div>
    <p v-if="offersErr" class="hint" style="color: var(--danger); margin-top: 8px">{{ offersErr }}</p>
    <div v-if="offers.length" style="margin-top: 10px">
      <div class="row" style="justify-content: space-between; margin-bottom: 6px; align-items: center">
        <span class="muted" style="font-size: 12px">共 {{ offers.length }} 个国家符合报价区间，勾选后将在 50 次重试中轮换取号</span>
        <div class="row" style="gap: 6px">
          <button type="button" class="btn-ghost" style="padding: 2px 8px; font-size: 12px" @click="selectAllOffers">全选当前 {{ offers.length }} 个</button>
          <button type="button" class="btn-ghost" style="padding: 2px 8px; font-size: 12px" @click="clearCountries">清空选择</button>
        </div>
      </div>
      <div style="max-height: 240px; overflow: auto">
        <table>
          <thead>
            <tr>
              <th style="width: 36px">选</th>
              <th>国家 ID</th>
              <th>国家</th>
              <th>项目</th>
              <th>单价 ($)</th>
              <th>库存</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="o in offers"
              :key="o.country_id"
              style="cursor: pointer"
              @click="toggleCountry(o.country_id)"
            >
              <td>
                <input
                  type="checkbox"
                  :checked="isCountrySelected(o.country_id)"
                  @click.stop
                  @change="toggleCountry(o.country_id)"
                />
              </td>
              <td class="mono">{{ o.country_id }}</td>
              <td>{{ o.country_zh }} <span v-if="o.country_en" class="muted">({{ o.country_en }})</span></td>
              <td class="mono">{{ o.service }} · {{ o.service_name }}</td>
              <td class="mono">${{ o.cost.toFixed(3) }}</td>
              <td class="mono">{{ o.count }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>

  <div class="board" style="grid-template-columns: repeat(6, minmax(0, 1fr))">
    <div v-for="p in phases" :key="p.q" class="phase">
      <h3>{{ t(p.key) }} <b>{{ byQ(p.q).length }}</b></h3>
      <div class="items">
        <div v-for="r in byQ(p.q)" :key="r.id" class="job">{{ r.email }}</div>
        <p v-if="!byQ(p.q).length" class="empty">{{ t('async.empty') }}</p>
      </div>
    </div>
  </div>

  <div class="split" style="margin-top: 14px">
    <div class="card">
      <h2>
        {{ t('async.logs') }}
        <span class="muted" style="font-weight: 400; margin-left: 8px">{{ t('work.newestFirst') }}</span>
      </h2>
      <div class="log" style="height: 300px">
        <div v-for="l in logs" :key="l._id" v-memo="[l.t, l.m]" class="l">
          <span class="t">{{ l.t }}</span><span class="m">{{ l.m }}</span>
        </div>
        <p v-if="!logs.length" class="empty">{{ t('async.logEmpty') }}</p>
      </div>
    </div>

    <div class="card">
      <h2>{{ t('async.items') }}</h2>
      <div class="items-scroll">
        <table>
          <thead>
            <tr>
              <th>{{ t('work.col.email') }}</th>
              <th>{{ t('work.col.ip') }}</th>
              <th>{{ t('work.col.stage') }}</th>
              <th>{{ t('work.col.state') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(it, idx) in items" :key="it.email || ('row-' + idx)" v-memo="[it.stage, it.state, it.note, it.ip]">
              <td class="mono">{{ it.email || '—' }}</td>
              <td class="mono">{{ it.ip || '—' }}</td>
              <td class="muted">{{ it.stage }}<span v-if="it.note"> · {{ it.note }}</span></td>
              <td>
                <span class="tag" :class="{ ok: it.state === 'ok', bad: it.state === 'fail', run: it.state === 'running' }">
                  {{ it.state === 'ok' ? t('work.state.ok') : it.state === 'fail' ? t('work.state.fail') : t('work.state.running') }}
                </span>
              </td>
            </tr>
            <tr v-if="!items.length"><td colspan="4" class="empty">{{ t('work.itemsEmpty') }}</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>

  <div class="card">
    <div class="row" style="justify-content: space-between">
      <h2 style="margin: 0">{{ tf('async.failed', { n: failed.length }) }}</h2>
      <div class="row">
        <button class="btn-ghost" @click="toggleAll">{{ allPicked ? t('async.unselectAll') : t('async.selectAll') }}</button>
        <button class="btn-plain" :disabled="!picked.size" @click="retry(false)">{{ t('async.retryPick') }}</button>
      </div>
    </div>
    <table>
      <thead>
        <tr>
          <th style="width: 36px"></th>
          <th>{{ t('async.col.email') }}</th>
          <th>{{ t('async.col.reason') }}</th>
          <th>{{ t('async.col.times') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="f in failed" :key="f.id">
          <td><label class="sw"><input type="checkbox" :checked="picked.has(f.id)" @change="toggle(f.id)" /><span class="t2"></span></label></td>
          <td class="mono">{{ f.email }}</td>
          <td class="muted">{{ f.reason }}</td>
          <td class="mono">{{ f.times }}</td>
        </tr>
        <tr v-if="!failed.length"><td colspan="4" class="empty">{{ t('async.noFail') }}</td></tr>
      </tbody>
    </table>
  </div>
</template>
