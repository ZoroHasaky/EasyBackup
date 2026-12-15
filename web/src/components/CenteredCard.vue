<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import AppIcon from '@/components/ui/AppIcon.vue'
import type { IconName } from '@/icons/material'
import { THEME_MODES, useTheme } from '@/theme/mode'
import { LOGO_URL } from '@/utils/assets'

// 登录、初始化向导（docs/04 §2.11）：
// 桌面端（>= 860px）为左侧主色渐变的品牌板 + 右侧表单的双栏卡片；
// 窄屏只剩表单；手机端（< 600px）去掉卡片边框，内容直接落在画布上。
withDefaults(defineProps<{ width?: number; badge?: string }>(), { width: 420, badge: undefined })

const { t } = useI18n()
const { mode, setMode } = useTheme()

const features = computed<{ icon: IconName; text: string }[]>(() => [
  { icon: 'lock', text: t('brand.featureEncrypt') },
  { icon: 'history', text: t('brand.featureVersions') },
  { icon: 'cloud_upload', text: t('brand.featureTargets') },
])
const themeIcon = computed<IconName>(() =>
  mode.value === 'dark' ? 'dark_mode' : mode.value === 'light' ? 'light_mode' : 'brightness_auto',
)
const themeTooltip = computed(() => t('theme.quickSwitch', { mode: t(`theme.${mode.value}`) }))
function cycleTheme() {
  const idx = THEME_MODES.indexOf(mode.value)
  setMode(THEME_MODES[(idx + 1) % THEME_MODES.length]!)
}
</script>

<template>
  <main class="auth-stage">
    <button
      type="button"
      class="corner-theme"
      :title="themeTooltip"
      :aria-label="themeTooltip"
      @click="cycleTheme"
    >
      <AppIcon :name="themeIcon" :size="18" />
    </button>

    <section class="auth-card" :style="{ '--w': `${width}px` }">
      <aside class="brand-pane" aria-hidden="true">
        <div class="brand-top">
          <div class="logo-wrap">
            <img :src="LOGO_URL" alt="" width="44" height="44" />
          </div>
          <div class="brand-title">
            <strong>{{ t('app.name') }}</strong>
          </div>
          <p class="tagline">{{ t('brand.tagline') }}</p>
          <div v-if="badge" class="server-badge">
            <span class="badge-dot" />
            <span>{{ badge }}</span>
          </div>
        </div>
        <ul class="highlights">
          <li v-for="f in features" :key="f.icon">
            <span class="hi-icon"><AppIcon :name="f.icon" :size="17" /></span>
            <span>{{ f.text }}</span>
          </li>
        </ul>
      </aside>

      <div class="form-pane">
        <slot />
      </div>
    </section>
  </main>
</template>

<style scoped>
.auth-stage {
  position: relative;
  flex: 1;
  min-height: 0;
  overflow: auto;
  display: flex;
  padding: 28px 20px;
  background: var(--eb-canvas);
}
.corner-theme {
  position: fixed;
  top: 16px;
  right: 16px;
  z-index: 5;
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  padding: 0;
  color: var(--eb-muted);
  background: var(--eb-surface);
  border: 1px solid var(--eb-line);
  border-radius: 50%;
  cursor: pointer;
}
.corner-theme:hover {
  color: var(--eb-text);
  border-color: var(--eb-line-strong);
}
.auth-card {
  width: 100%;
  max-width: calc(348px + var(--w) + 64px);
  margin: auto;
  display: grid;
  grid-template-columns: 348px minmax(0, 1fr);
  background: var(--eb-surface);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-xl);
  overflow: hidden;
}
/* 左侧品牌板：主色渐变 */
.brand-pane {
  position: relative;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 32px;
  padding: 36px 32px 32px;
  color: var(--eb-on-primary);
  background:
    radial-gradient(circle at 85% 15%, rgb(255 255 255 / 16%) 0%, transparent 52%),
    radial-gradient(circle at 12% 92%, rgb(255 255 255 / 10%) 0%, transparent 48%),
    linear-gradient(155deg, var(--eb-primary) 0%, var(--eb-primary-pressed) 100%);
}
.logo-wrap {
  display: inline-grid;
  place-items: center;
  width: 56px;
  height: 56px;
  margin-bottom: 18px;
  background: rgb(255 255 255 / 16%);
  border: 1px solid rgb(255 255 255 / 26%);
  border-radius: 16px;
}
.logo-wrap img {
  display: block;
  border-radius: 11px;
}
.brand-title {
  display: flex;
  align-items: baseline;
  gap: 8px;
}
.brand-title strong {
  font-size: 24px;
  line-height: 32px;
  font-weight: 700;
  letter-spacing: -0.3px;
}
.brand-title span {
  font-size: 13px;
  font-weight: 500;
  opacity: 0.8;
}
.tagline {
  margin: 8px 0 0;
  font-size: 14px;
  line-height: 22px;
  opacity: 0.9;
}
.server-badge {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  margin-top: 18px;
  padding: 5px 12px;
  font-size: 13px;
  font-weight: 500;
  background: rgb(255 255 255 / 14%);
  border: 1px solid rgb(255 255 255 / 22%);
  border-radius: var(--eb-r-pill);
}
.badge-dot {
  width: 7px;
  height: 7px;
  background: var(--eb-st-success);
  border-radius: 50%;
}
.highlights {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.highlights li {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 13px;
  line-height: 19px;
  opacity: 0.92;
}
.hi-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 30px;
  height: 30px;
  background: rgb(255 255 255 / 15%);
  border-radius: 9px;
}
.form-pane {
  display: flex;
  flex-direction: column;
  justify-content: center;
  padding: 36px 40px 32px;
  min-width: 0;
}

@media (max-width: 859px) {
  .auth-card {
    max-width: var(--w);
    grid-template-columns: minmax(0, 1fr);
  }
  .brand-pane {
    display: none;
  }
  .form-pane {
    padding: 28px 28px 24px;
  }
}

@media (max-width: 599px) {
  .auth-stage {
    padding: 0;
  }
  .auth-card {
    max-width: none;
    margin: 0;
    background: none;
    border: 0;
    border-radius: 0;
  }
  .form-pane {
    justify-content: flex-start;
    padding: 36px 20px 28px;
  }
}
</style>
