<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, RouterView, useRoute } from 'vue-router'
import InstancePill from '@/components/InstancePill.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import type { IconName } from '@/icons/material'
import { useAlertsStore } from '@/stores/alerts'
import { useLiveStore } from '@/stores/live'
import { useProgressStore } from '@/stores/progress'
import { useSessionStore } from '@/stores/session'
import { THEME_MODES, useTheme } from '@/theme/mode'
import { LOGO_URL } from '@/utils/assets'

// 登录后的页面外壳（docs/04 §2.2）：
// 桌面端是顶栏：左边是标志、名称和实例胶囊，中间是主导航，右边是主题切换按钮和账号入口；
// 手机端（< 600px）顶栏移到底部，变成四个标签：概览、任务、记录、我的。“管理”从“我的”里进。
const { t } = useI18n()
const route = useRoute()
const session = useSessionStore()
const { mode, setMode } = useTheme()

interface NavItem {
  /** 点击后去的页面 */
  to: string
  /** 哪些页面算在这一项下面 */
  routes: string[]
  icon: IconName
  label: string
  /** 手机底部标签上的短名称 */
  short?: string
  /** 手机上不显示 */
  desktopOnly?: boolean
  /** 右上角的提示圆点：桌面在“管理”上，手机没有“管理”，在“我的”上。校验失败、没有下载恢复凭据时出现 */
  alert?: 'desktop' | 'phone'
}
const alerts = useAlertsStore()
const nav = computed<NavItem[]>(() => [
  { to: 'overview', routes: ['overview'], icon: 'dashboard', label: t('nav.overview') },
  {
    to: 'plans',
    routes: ['plans', 'plan'],
    icon: 'backup',
    label: t('nav.plans'),
    short: t('nav.plansShort'),
  },
  { to: 'runs', routes: ['runs', 'run'], icon: 'history', label: t('nav.runs'), short: t('nav.runsShort') },
  {
    to: 'repositories',
    routes: ['repositories', 'repository', 'storages', 'notifications', 'system'],
    icon: 'settings',
    label: t('nav.manage'),
    desktopOnly: true,
    alert: alerts.manage ? 'desktop' : undefined,
  },
  {
    to: 'account',
    routes: ['account'],
    icon: 'person',
    label: session.user?.username ?? t('nav.me'),
    short: t('nav.me'),
    alert: alerts.manage ? 'phone' : undefined,
  },
])
const isActive = (item: NavItem) => item.routes.includes(String(route.name))

const themeIcon = computed<IconName>(() =>
  mode.value === 'dark' ? 'dark_mode' : mode.value === 'light' ? 'light_mode' : 'brightness_auto',
)
const themeTooltip = computed(() => t('theme.quickSwitch', { mode: t(`theme.${mode.value}`) }))
function cycleTheme() {
  const idx = THEME_MODES.indexOf(mode.value)
  setMode(THEME_MODES[(idx + 1) % THEME_MODES.length]!)
}

// 实时推送：运行状态、进度、仓库统计
const live = useLiveStore()
const progress = useProgressStore()
onMounted(() => {
  progress.start()
  alerts.start()
  live.connect()
})
onBeforeUnmount(() => {
  alerts.stop()
  live.disconnect()
})
</script>

<template>
  <div class="shell">
    <header class="topbar">
      <div class="top-left">
        <RouterLink to="/" class="brand" :aria-label="t('app.name')">
          <img :src="LOGO_URL" alt="" width="30" height="30" />
          <span class="brand-name">{{ t('app.name') }}</span>
        </RouterLink>
        <span class="brand-sep" />
        <InstancePill class="top-server" />
      </div>

      <nav class="nav" :aria-label="t('app.name')">
        <RouterLink
          v-for="item in nav"
          :key="item.to"
          :to="{ name: item.to }"
          class="nav-item"
          :class="[
            { on: isActive(item), 'desktop-only': item.desktopOnly, 'nav-account': item.to === 'account' },
            item.alert && `alert-${item.alert}`,
          ]"
          :aria-current="isActive(item) ? 'page' : undefined"
          :data-test="`nav-${item.to}`"
        >
          <span class="ind"><AppIcon :name="item.icon" :size="19" /></span>
          <span class="nav-label">{{ item.label }}</span>
          <span v-if="item.short" class="nav-short">{{ item.short }}</span>
        </RouterLink>
      </nav>

      <div class="top-right">
        <button
          type="button"
          class="theme-btn"
          :title="themeTooltip"
          :aria-label="themeTooltip"
          @click="cycleTheme"
        >
          <AppIcon :name="themeIcon" :size="18" />
        </button>
      </div>
    </header>

    <main class="main">
      <RouterView />
    </main>
  </div>
</template>

<style scoped>
.shell {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-template-rows: 56px minmax(0, 1fr);
}
.topbar {
  display: flex;
  align-items: center;
  gap: 12px;
  height: 56px;
  padding: 0 var(--eb-s5);
  background: var(--eb-surface);
  border-bottom: 1px solid var(--eb-line);
  z-index: 10;
}
.top-left {
  flex: none;
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.brand {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  text-decoration: none;
}
.brand img {
  display: block;
  border-radius: 8px;
}
.brand-name {
  font-size: 16px;
  line-height: 22px;
  font-weight: 700;
  letter-spacing: -0.2px;
  color: var(--eb-text);
  white-space: nowrap;
}
.brand-sep {
  flex: none;
  width: 1px;
  height: 18px;
  background: var(--eb-line);
}
.nav {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 4px;
}
.nav-item {
  position: relative;
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 7px;
  height: 36px;
  padding: 0 14px;
  font-size: 14px;
  line-height: 20px;
  font-weight: 500;
  color: var(--eb-muted);
  text-decoration: none;
  border-radius: 10px;
  border: 1px solid transparent;
  transition:
    color 0.15s ease,
    background-color 0.15s ease,
    border-color 0.15s ease;
}
/* 主导航居中，账号入口贴右侧 */
.nav-item:first-child {
  margin-left: auto;
}
.nav-item.nav-account {
  margin-left: auto;
  padding: 0 13px 0 10px;
  background: var(--eb-field);
  border-color: var(--eb-line);
  border-radius: var(--eb-r-pill);
  color: var(--eb-text);
}
.nav-item:hover {
  color: var(--eb-text);
  background: var(--eb-hover);
}
.nav-item.nav-account:hover {
  border-color: var(--eb-line-strong);
  background: var(--eb-surface-subtle);
}
.nav-item.on {
  font-weight: 600;
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
}
.nav-item.nav-account.on {
  border-color: var(--eb-primary);
}
.ind {
  position: relative;
  display: inline-grid;
  place-items: center;
}
.nav-item.alert-desktop .ind::after,
.nav-item.alert-phone .ind::after {
  content: '';
  position: absolute;
  top: -3px;
  right: -4px;
  width: 8px;
  height: 8px;
  background: var(--eb-st-warning);
  border-radius: 50%;
  box-shadow: 0 0 0 2px var(--eb-surface);
}
.nav-item.alert-phone .ind::after {
  display: none;
}
.nav-short {
  display: none;
}
.nav-account .nav-label {
  max-width: 10em;
  overflow: hidden;
  text-overflow: ellipsis;
}
.top-right {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
}
.theme-btn {
  display: inline-grid;
  place-items: center;
  width: 36px;
  height: 36px;
  padding: 0;
  color: var(--eb-muted);
  background: var(--eb-field);
  border: 1px solid var(--eb-line);
  border-radius: 50%;
  cursor: pointer;
  transition:
    color 0.15s ease,
    border-color 0.15s ease,
    background-color 0.15s ease;
}
.theme-btn:hover {
  color: var(--eb-text);
  border-color: var(--eb-line-strong);
  background: var(--eb-surface-subtle);
}
.main {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

/* 中等宽度：去掉左侧的名称，避免拥挤 */
@media (max-width: 960px) {
  .brand-name,
  .brand-sep {
    display: none;
  }
}
@media (max-width: 720px) {
  .top-server {
    display: none;
  }
}

/* 手机：顶栏移到底部，变成四个标签 */
@media (max-width: 599px) {
  .shell {
    grid-template-rows: minmax(0, 1fr) auto;
  }
  .topbar {
    order: 1;
    height: auto;
    padding: 6px 8px calc(6px + env(safe-area-inset-bottom));
    border-bottom: 0;
    border-top: 1px solid var(--eb-line);
  }
  .top-left,
  .top-right,
  .nav-item.desktop-only {
    display: none;
  }
  .nav {
    gap: 0;
    justify-content: space-around;
  }
  .nav-item,
  .nav-item:first-child,
  .nav-item.nav-account {
    flex: 1;
    flex-direction: column;
    gap: 2px;
    height: auto;
    margin-left: 0;
    padding: 4px 0;
    font-size: var(--eb-fs-caption);
    line-height: var(--eb-lh-caption);
    background: none;
    border: 0;
    border-radius: 0;
    color: var(--eb-muted);
  }
  .nav-item:hover,
  .nav-item.nav-account:hover {
    background: none;
  }
  .nav-item.on,
  .nav-item.nav-account.on {
    color: var(--eb-primary-text);
    background: none;
  }
  /* 有短名称的项在手机上用短名称；“我的”在桌面上显示用户名 */
  .nav-item:has(.nav-short) .nav-label {
    display: none;
  }
  .nav-short {
    display: inline;
  }
  .ind {
    width: 56px;
    height: 30px;
    border-radius: var(--eb-r-pill);
  }
  .nav-item.on .ind {
    background: var(--eb-primary-soft);
  }
  .nav-item.alert-phone .ind::after {
    display: block;
    top: 3px;
    right: 14px;
  }
}
</style>
