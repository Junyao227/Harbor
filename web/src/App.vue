<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'

import { lang, tf, toggleLang } from './i18n'

const counts = ref({ mfa: 0, plain: 0, no_phone: 0, normal: 0 })
const ready = ref(false)
const authUser = ref<{ enabled: boolean; username: string; trust_level: number }>({
  enabled: false,
  username: '',
  trust_level: 0,
})

async function loadAuthMe() {
  try {
    const r = await fetch('/auth/me', { cache: 'no-store' })
    if (r.status === 401) {
      window.location.href = '/auth/login'
      return
    }
    if (r.ok) {
      const j = await r.json().catch(() => null)
      if (j && j.enabled && j.authenticated) {
        authUser.value = { enabled: true, username: j.username || '', trust_level: j.trust_level || 0 }
      }
    }
  } catch {
    /* ignore */
  }
}

function logout() {
  window.location.href = '/auth/logout'
}

const verInfo = ref({
  current_version: '暴龙兽v1.3.0',
  current_commit: '',
  latest_display: '',
  latest_commit: '',
  commit_msg: '',
  release_url: '',
  has_update: false,
})
const verChecking = ref(false)
const verUpdating = ref(false)
const verNote = ref('')

let statsTimer: number | null = null
let verTimer: number | null = null
let noteTimer: number | null = null

function flashVerNote(txt: string) {
  verNote.value = txt
  if (noteTimer) clearTimeout(noteTimer)
  if (txt) noteTimer = window.setTimeout(() => (verNote.value = ''), 3200)
}

async function checkUpdate(force = false) {
  if (verChecking.value || verUpdating.value) return
  verChecking.value = true
  try {
    const r = await fetch(`/api/oauth/update/check?force=${force ? '1' : '0'}`, { cache: 'no-store' })
    const j = await r.json().catch(() => ({}))
    if (r.ok && j) {
      verInfo.value = { ...verInfo.value, ...j }
      if (force) {
        if (!j.ok) flashVerNote('检查失败')
        else if (!j.has_update) flashVerNote('已是最新')
      }
    }
  } catch {
    if (force) flashVerNote('检查失败')
  } finally {
    verChecking.value = false
  }
}

async function applyUpdate() {
  if (verUpdating.value) return
  verUpdating.value = true
  verNote.value = '更新中…'
  try {
    const r = await fetch('/api/oauth/update/apply', { method: 'POST' })
    if (!r.ok) {
      flashVerNote('触发更新失败')
      verUpdating.value = false
      return
    }
    for (let k = 0; k < 45; k++) {
      await new Promise((res) => setTimeout(res, 1500))
      try {
        const sr = await fetch('/api/oauth/update/status', { cache: 'no-store' })
        if (!sr.ok) continue
        const sj = await sr.json()
        const st = sj?.state
        if (!st) continue
        if (st.message) verNote.value = st.message
        if (!st.running) {
          if (st.ok) {
            verNote.value = '更新完成，即将刷新…'
            setTimeout(() => window.location.reload(), 2600)
          } else {
            flashVerNote(st.message || '更新失败')
            verUpdating.value = false
          }
          return
        }
      } catch {
        verNote.value = '服务重启中…'
        setTimeout(() => window.location.reload(), 3000)
        return
      }
    }
    verUpdating.value = false
  } catch {
    flashVerNote('更新异常')
    verUpdating.value = false
  }
}

async function refresh() {
  try {
    const r = await fetch('/api/accounts/stats')
    if (r.status === 401) {
      window.location.href = '/auth/login'
      return
    }
    if (r.ok) counts.value = await r.json()
  } catch {
    /* 后端没起也不用报错 */
  } finally {
    // 首帧数据到位才撤掉骨架，避免白屏
    ready.value = true
  }
}

onMounted(() => {
  loadAuthMe()
  refresh()
  statsTimer = window.setInterval(refresh, 5000)
  checkUpdate(false)
  verTimer = window.setInterval(() => checkUpdate(false), 1800000)
})

onUnmounted(() => {
  if (statsTimer) clearInterval(statsTimer)
  if (verTimer) clearInterval(verTimer)
  if (noteTimer) clearTimeout(noteTimer)
})
</script>

<template>
  <div v-if="!ready" id="boot">
    <div class="b-side"></div>
    <div class="b-main">
      <div class="b-bar s"></div>
      <div class="b-card"></div>
      <div class="b-card"></div>
    </div>
  </div>
  <div v-else class="shell">
    <aside class="sidebar">
      <div class="brand">
        <div class="brand-mark brand-mark-img">
          <img src="/logo-160.png" alt="恶小梦" />
        </div>
        <div class="brand-text">
          <div class="brand-name">恶小梦</div>
          <div class="brand-meta">{{ tf('app.subtitle', {}) }}</div>
          <div class="brand-ver-row">
            <button
              class="brand-ver-btn"
              type="button"
              :title="verInfo.has_update ? `发现新版本 ${verInfo.latest_display}，点击重新检查` : '点击检查 GitHub 更新'"
              :disabled="verChecking || verUpdating"
              @click="checkUpdate(true)"
            >
              {{ verChecking ? '检查中…' : verInfo.current_version || '暴龙兽v1.3.0' }}
            </button>
            <span v-if="verNote" class="brand-ver-note">{{ verNote }}</span>
            <button
              v-if="verInfo.has_update && !verUpdating"
              class="brand-upd-btn"
              type="button"
              :title="verInfo.commit_msg || `更新至 ${verInfo.latest_display}`"
              @click="applyUpdate"
            >
              一键更新
            </button>
          </div>
        </div>
      </div>
      <nav class="nav">
        <div class="nav-group">{{ tf('nav.group.run', {}) }}</div>
        <RouterLink to="/" exact-active-class="active">{{ tf('nav.workbench', {}) }}</RouterLink>
        <RouterLink to="/async" active-class="active">
          {{ tf('nav.async', {}) }}
          <span class="pill">Q1–Q6</span>
        </RouterLink>
        <div class="nav-group">{{ tf('nav.group.data', {}) }}</div>
        <RouterLink to="/accounts" active-class="active">
          {{ tf('nav.accounts', {}) }}
          <span class="pill">{{ counts.mfa + counts.plain }}</span>
        </RouterLink>
        <RouterLink to="/phone" active-class="active">
          接码
          <span v-if="counts.no_phone" class="pill">{{ counts.no_phone }}</span>
        </RouterLink>
        <RouterLink to="/phone-stats" active-class="active">接码国家计数</RouterLink>
        <RouterLink to="/promo-stats" active-class="active">优惠国家计数</RouterLink>
        <RouterLink to="/session-watch" active-class="active">定时会话巡检</RouterLink>
        <RouterLink to="/price-watch" active-class="active">自动查优惠价</RouterLink>
        <RouterLink to="/oauth" active-class="active">{{ tf('nav.oauth', {}) }}</RouterLink>
        <div class="nav-group">{{ tf('nav.group.config', {}) }}</div>
        <RouterLink to="/settings" active-class="active">{{ tf('nav.settings', {}) }}</RouterLink>
      </nav>
      <div v-if="authUser.enabled && authUser.username" class="side-foot" style="padding-bottom: 4px">
        <span :title="`Linux.do 信任等级 ${authUser.trust_level}`">@{{ authUser.username }}</span>
        <button class="lang-btn" type="button" @click="logout">退出</button>
      </div>
      <div class="side-foot">
        <button class="lang-btn" :title="tf('lang.title', {})" @click="toggleLang">
          {{ lang === 'zh' ? 'EN' : '中文' }}
        </button>
        <span>{{ tf('nav.foot', { mfa: counts.mfa, plain: counts.plain }) }}</span>
      </div>
    </aside>
    <main class="main">
      <RouterView />
    </main>
  </div>
</template>
