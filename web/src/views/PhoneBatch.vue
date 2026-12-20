<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'

import { ensureLive, useLive } from '../live'

type BoardRow = { id: number; email: string; q: number }
type PhoneRow = { id: number; email: string; phone?: string; country?: string; reason?: string }
type Offer = {
  country_id: string
  country_zh: string
  country_en: string
  service: string
  service_name: string
  cost: number
  count: number
}

const router = useRouter()
const { stat, logs, balance } = useLive()
const q6Rows = ref<BoardRow[]>([])
const pendingQueue = ref<{ id: number; email: string }[]>([])
const backendQueued = ref<PhoneRow[]>([])
const phoneOKList = ref<PhoneRow[]>([])
const phoneFailList = ref<PhoneRow[]>([])
const mfaRunning = ref(false)

const candidateRows = computed(() => {
  const seen = new Set<number>()
  const out: { id: number; email: string; local?: boolean }[] = []
  for (const r of backendQueued.value) {
    if (!seen.has(r.id)) {
      seen.add(r.id)
      out.push({ id: r.id, email: r.email, local: false })
    }
  }
  for (const p of pendingQueue.value) {
    if (!seen.has(p.id)) {
      seen.add(p.id)
      out.push({ id: p.id, email: p.email, local: true })
    }
  }
  return out
})
const msg = ref('')
const busy = ref(false)
const savedConc = Number(window.localStorage.getItem('harbor_phone_conc')) || 5
const concurrency = ref([1, 3, 5, 10, 20, 50].includes(savedConc) ? savedConc : 5)
let timer: number | null = null

function setConcurrency(v: number) {
  const n = Number(v) || 5
  concurrency.value = n
  try {
    window.localStorage.setItem('harbor_phone_conc', String(n))
  } catch {
    /* 忽略 */
  }
}

function loadPendingQueue() {
  try {
    const raw = window.localStorage.getItem('harbor_phone_pending_queue')
    const arr = raw ? JSON.parse(raw) : []
    pendingQueue.value = Array.isArray(arr) ? arr : []
  } catch {
    pendingQueue.value = []
  }
}

function savePendingQueue() {
  try {
    window.localStorage.setItem('harbor_phone_pending_queue', JSON.stringify(pendingQueue.value))
  } catch {
    /* 忽略 */
  }
}

function removePending(id: number) {
  pendingQueue.value = pendingQueue.value.filter((x) => x.id !== id)
  savePendingQueue()
}

function clearPending() {
  pendingQueue.value = []
  savePendingQueue()
}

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

const phoneLogs = computed(() =>
  logs.value.filter((l) => /Q6|手机|add-phone|smsbower|退费|异步任务|冷却|已删除|停用/i.test(l.m)),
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

async function loadBoard() {
  try {
    const r = await fetch('/api/mfa/board', { cache: 'no-store' })
    if (!r.ok) return
    const j = await r.json()
    mfaRunning.value = !!j.running
    const allRows: BoardRow[] = j.rows ?? []
    q6Rows.value = allRows.filter((x) => x.q === 6)
    backendQueued.value = Array.isArray(j.phone_queued) ? j.phone_queued : []
    phoneOKList.value = Array.isArray(j.phone_ok_list) ? j.phone_ok_list : []
    phoneFailList.value = Array.isArray(j.phone_fail_list) ? j.phone_fail_list : []
  } catch {
    /* 忽略 */
  }
}

async function loadPhoneSettings() {
  try {
    const r = await fetch('/api/settings', { cache: 'no-store' })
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
      msg.value = `已保存接码配置（${phoneCfg.value.phone_service} · $${phoneCfg.value.phone_min_price}-${phoneCfg.value.phone_max_price}）`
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

async function stopQueue() {
  try {
    await fetch('/api/phone/stop', { method: 'POST' })
    msg.value = '已发送停止指令，正在中断 Q6 接码队列…'
    await loadBoard()
  } catch {
    /* 忽略 */
  }
}

async function startQueue() {
  busy.value = true
  try {
    const ids = pendingQueue.value.map((x) => x.id)
    const body = ids.length > 0
      ? { ids, all: false, concurrency: concurrency.value }
      : { all: true, concurrency: concurrency.value }
    const r = await fetch('/api/phone/start', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    const j = await r.json().catch(() => ({}))
    if (!r.ok) {
      msg.value = j.error ?? '启动批量接码失败'
      return
    }
    if (ids.length > 0) clearPending()
    msg.value = `已开始接码，共投递 ${j.queued ?? 0} 个账号进入 Q6`
    await loadBoard()
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  ensureLive()
  loadPendingQueue()
  loadBoard()
  loadPhoneSettings()
  timer = window.setInterval(loadBoard, 2000)
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="head">
    <div>
      <h1>批量接码（Q6 · add-phone）</h1>
      <p>对已绑 2FA 的未接码账号通过 OAuth 授权触发 add-phone，支持多选国家与 50 次自动退费换号重试</p>
    </div>
    <div class="row">
      <select
        :value="concurrency"
        :disabled="mfaRunning"
        style="width: 112px"
        @change="setConcurrency(Number(($event.target as HTMLSelectElement).value))"
      >
        <option :value="1">并发 1 线程</option>
        <option :value="3">并发 3 线程</option>
        <option :value="5">并发 5 线程</option>
        <option :value="10">并发 10 线程</option>
        <option :value="20">并发 20 线程</option>
        <option :value="50">并发 50 线程</option>
      </select>
      <button class="btn-ghost" @click="router.push('/phone-stats')">查看接码国家计数</button>
      <button class="btn-primary" :disabled="busy || mfaRunning" @click="startQueue">
        {{ pendingQueue.length ? `开始接码 (${pendingQueue.length})` : '开始接码（全部未接码）' }}
      </button>
      <button class="btn-plain" :disabled="!mfaRunning && !q6Rows.length" @click="stopQueue">停止</button>
    </div>
  </div>

  <p v-if="msg" class="hint">{{ msg }}</p>

  <div class="stats">
    <div class="stat">
      <span>smsbower 余额（实时）</span>
      <b style="font-size: 22px">{{ balance }}</b>
    </div>
    <div class="stat ok">
      <span>接码成功（按账号）</span>
      <b>{{ stat.phone_ok }}</b>
    </div>
    <div class="stat bad">
      <span>接码失败（按账号）</span>
      <b>{{ stat.phone_fail }}</b>
    </div>
    <div class="stat">
      <span>接码成功率</span>
      <b>{{ (Number(stat.phone_rate) || 0).toFixed(1) }}%</b>
    </div>
  </div>

  <div class="split" style="margin-bottom: 14px">
    <div class="card">
      <div class="row" style="justify-content: space-between; align-items: center; margin-bottom: 8px">
        <h2 style="margin: 0">
          接码队列（正在接码）
          <span class="tag ok" style="margin-left: 6px">{{ q6Rows.length }} 个运行中</span>
        </h2>
      </div>
      <div style="max-height: 260px; overflow: auto">
        <div v-for="r in q6Rows" :key="'run-' + r.id" class="job" style="margin-bottom: 6px; display: flex; justify-content: space-between; align-items: center">
          <span class="mono">{{ r.email }}</span>
          <span class="tag ok" style="font-size: 11px">接码中</span>
        </div>
        <p v-if="!q6Rows.length" class="empty">
          当前没有正在接码的账号（点击右上角「开始接码」后，候选账号会进入这里）
        </p>
      </div>
    </div>

    <div class="card">
      <h2>
        接码实时日志
        <span class="muted" style="font-weight: 400; margin-left: 8px">最新在上</span>
      </h2>
      <div class="log" style="height: 260px">
        <div v-for="l in phoneLogs" :key="l._id" v-memo="[l.t, l.m]" class="l">
          <span class="t">{{ l.t }}</span><span class="m">{{ l.m }}</span>
        </div>
        <p v-if="!phoneLogs.length" class="empty">暂无 Q6 接码日志</p>
      </div>
    </div>
  </div>

  <div class="grid cols-3" style="display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; margin-bottom: 14px">
    <div class="card">
      <div class="row" style="justify-content: space-between; align-items: center; margin-bottom: 8px">
        <h2 style="margin: 0">
          候选
          <span class="tag" style="margin-left: 6px">{{ candidateRows.length }}</span>
        </h2>
        <button v-if="pendingQueue.length" class="btn-ghost" style="padding: 2px 8px; font-size: 12px" @click="clearPending">
          清空待启动
        </button>
      </div>
      <div style="max-height: 240px; overflow: auto">
        <div
          v-for="c in candidateRows"
          :key="'cand-' + c.id"
          class="job"
          style="margin-bottom: 6px; display: flex; justify-content: space-between; align-items: center"
        >
          <span class="mono" style="font-size: 12px">{{ c.email }}</span>
          <div class="row" style="gap: 4px">
            <span class="tag" style="font-size: 11px">{{ c.local ? '待启动' : '排队中' }}</span>
            <button v-if="c.local" type="button" class="btn-ghost" style="padding: 0 5px; font-size: 12px" @click="removePending(c.id)">×</button>
          </div>
        </div>
        <p v-if="!candidateRows.length" class="empty">暂无候选账号</p>
      </div>
    </div>

    <div class="card">
      <h2 style="margin-bottom: 8px">
        成功
        <span class="tag ok" style="margin-left: 6px">{{ phoneOKList.length }}</span>
      </h2>
      <div style="max-height: 240px; overflow: auto">
        <div
          v-for="ok in phoneOKList"
          :key="'ok-' + ok.id"
          class="job"
          style="margin-bottom: 6px; display: flex; justify-content: space-between; align-items: center; gap: 6px"
        >
          <span class="mono" style="font-size: 12px">{{ ok.email }}</span>
          <span class="tag ok" style="font-size: 11px; white-space: nowrap">
            {{ ok.phone || '已绑定' }}{{ ok.country ? ' · ' + ok.country : '' }}
          </span>
        </div>
        <p v-if="!phoneOKList.length" class="empty">暂无接码成功账号</p>
      </div>
    </div>

    <div class="card">
      <h2 style="margin-bottom: 8px">
        失败
        <span class="tag bad" style="margin-left: 6px">{{ phoneFailList.length }}</span>
      </h2>
      <div style="max-height: 240px; overflow: auto">
        <div
          v-for="fl in phoneFailList"
          :key="'fail-' + fl.id"
          class="job"
          style="margin-bottom: 6px"
        >
          <div class="mono" style="font-size: 12px">{{ fl.email }}</div>
          <div v-if="fl.reason" class="muted" style="font-size: 11px; margin-top: 2px; word-break: break-all">
            {{ fl.reason.slice(0, 120) }}
          </div>
        </div>
        <p v-if="!phoneFailList.length" class="empty">暂无接码失败账号</p>
      </div>
    </div>
  </div>

  <div class="card">
    <div class="row" style="justify-content: space-between; align-items: center; margin-bottom: 10px">
      <h2 style="margin: 0">smsbower 接码参数与国家轮选</h2>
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
        <label class="f">国家 ID（多选逗号分隔，留空自动轮选）</label>
        <input v-model.trim="phoneCfg.phone_country" type="text" placeholder="如 15,16,132,29" />
      </div>
    </div>
    <div v-if="selectedCountryIds.length" class="row" style="margin-top: 8px; gap: 6px; flex-wrap: wrap; align-items: center">
      <span class="muted" style="font-size: 12px">已选 {{ selectedCountryIds.length }} 个国家：</span>
      <span
        v-for="cid in selectedCountryIds"
        :key="cid"
        class="tag ok"
        style="cursor: pointer"
        @click="toggleCountry(cid)"
      >
        {{ offers.find((o) => o.country_id === cid)?.country_zh || 'ID' }} ({{ cid }}) ×
      </span>
      <button type="button" class="btn-ghost" style="padding: 2px 8px; font-size: 12px" @click="clearCountries">清空</button>
    </div>
    <p v-if="offersErr" class="hint" style="color: var(--danger); margin-top: 8px">{{ offersErr }}</p>
    <div v-if="offers.length" style="margin-top: 10px">
      <div class="row" style="justify-content: space-between; margin-bottom: 6px; align-items: center">
        <span class="muted" style="font-size: 12px">共 {{ offers.length }} 个国家符合区间，勾选后将在 50 次重试中轮换取号</span>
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
            <tr v-for="o in offers" :key="o.country_id" style="cursor: pointer" @click="toggleCountry(o.country_id)">
              <td>
                <input type="checkbox" :checked="isCountrySelected(o.country_id)" @click.stop @change="toggleCountry(o.country_id)" />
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
</template>
