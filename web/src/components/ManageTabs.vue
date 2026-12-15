<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import AppIcon from '@/components/ui/AppIcon.vue'
import type { IconName } from '@/icons/material'

// “管理”下的四个页面：仓库、存储、通知、系统（docs/04 §2.2）。
// 桌面端是左侧导航卡片里的竖排（vertical），窄屏和手机是一排筛选胶囊。
// 数量和提示圆点在对应的接口做好之后接上。
withDefaults(defineProps<{ vertical?: boolean }>(), { vertical: false })

const { t } = useI18n()

interface Tab {
  name: string
  icon: IconName
  label: string
  count?: number
  alert: boolean
}

const tabs = computed<Tab[]>(() => [
  { name: 'repositories', icon: 'inventory_2', label: t('nav.repositories'), alert: false },
  { name: 'storages', icon: 'cloud', label: t('nav.storages'), alert: false },
  { name: 'notifications', icon: 'notifications', label: t('nav.notifications'), alert: false },
  { name: 'system', icon: 'settings', label: t('nav.system'), alert: false },
])
</script>

<template>
  <nav :class="vertical ? 'manage-rail' : 'eb-fpills'" :aria-label="t('nav.manage')">
    <RouterLink
      v-for="tab in tabs"
      :key="tab.name"
      :to="{ name: tab.name }"
      :class="[vertical ? 'rail-link' : 'eb-fpill', { alert: tab.alert }]"
      active-class="on"
      :data-test="`manage-${tab.name}`"
    >
      <AppIcon v-if="vertical" :name="tab.icon" :size="19" class="rail-icon" />
      <span class="rail-label">{{ tab.label }}</span>
      <span v-if="vertical && tab.count !== undefined" class="rail-count eb-tabular">{{ tab.count }}</span>
      <span v-if="vertical && tab.alert" class="eb-dot warning rail-alert" />
    </RouterLink>
  </nav>
</template>

<style scoped>
.manage-rail {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.rail-link {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  height: 42px;
  padding: 0 12px;
  font-size: 14px;
  font-weight: 500;
  color: var(--eb-muted);
  text-decoration: none;
  border-radius: var(--eb-r-md);
  transition:
    background-color 0.15s ease,
    color 0.15s ease;
}
.rail-link:hover {
  color: var(--eb-text);
  background: var(--eb-hover);
}
.rail-link.on {
  font-weight: 600;
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
}
.rail-link.on::before {
  content: '';
  position: absolute;
  left: 0;
  top: 10px;
  bottom: 10px;
  width: 3px;
  background: var(--eb-primary);
  border-radius: 0 3px 3px 0;
}
.rail-label {
  flex: 1;
  min-width: 0;
}
.rail-count {
  padding: 1px 7px;
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
  color: var(--eb-muted);
  background: var(--eb-field);
  border-radius: var(--eb-r-pill);
}
.rail-link.on .rail-count {
  color: var(--eb-primary-text);
  background: var(--eb-surface);
}
.rail-alert {
  width: 8px;
  height: 8px;
}
</style>
