import { createApp } from 'vue'
import { createRouter, createWebHistory } from 'vue-router'
import App from './App.vue'
import Workbench from './views/Workbench.vue'
import Settings from './views/Settings.vue'
import Accounts from './views/Accounts.vue'
import AsyncJobs from './views/AsyncJobs.vue'
import OAuthLogin from './views/OAuthLogin.vue'
import PhoneBatch from './views/PhoneBatch.vue'
import PhoneCountryStats from './views/PhoneCountryStats.vue'
import PromoCountryStats from './views/PromoCountryStats.vue'
import SessionWatch from './views/SessionWatch.vue'
import PriceWatch from './views/PriceWatch.vue'
import './style.css'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'work', component: Workbench, meta: { title: '工作台' } },
    { path: '/settings', name: 'settings', component: Settings, meta: { title: '设置' } },
    { path: '/accounts', name: 'accounts', component: Accounts, meta: { title: '账号' } },
    { path: '/phone', name: 'phone', component: PhoneBatch, meta: { title: '接码' } },
    { path: '/phone-stats', name: 'phone-stats', component: PhoneCountryStats, meta: { title: '接码国家计数' } },
    { path: '/promo-stats', name: 'promo-stats', component: PromoCountryStats, meta: { title: '优惠国家计数' } },
    { path: '/session-watch', name: 'session-watch', component: SessionWatch, meta: { title: '定时会话巡检' } },
    { path: '/price-watch', name: 'price-watch', component: PriceWatch, meta: { title: '自动查优惠价' } },
    { path: '/oauth', name: 'oauth', component: OAuthLogin, meta: { title: '授权登录' } },
    { path: '/async', name: 'async', component: AsyncJobs, meta: { title: '异步任务' } },
  ],
})

createApp(App).use(router).mount('#app')
