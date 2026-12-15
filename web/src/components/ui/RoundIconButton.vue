<script setup lang="ts">
import AppIcon from './AppIcon.vue'
import type { IconName } from '@/icons/material'

// 圆形图标按钮。label 是这个按钮的名称：鼠标悬停时显示，读屏软件也读它。
withDefaults(
  defineProps<{
    icon: IconName
    label: string
    /** outline：卡片底色加描边；plain：灰底；primary：填充主色 */
    variant?: 'outline' | 'plain' | 'primary'
    /** 直径 */
    size?: number
    iconSize?: number
    /** 开关类按钮处于打开状态 */
    active?: boolean
  }>(),
  { variant: 'outline', size: 36, iconSize: 18, active: undefined },
)
</script>

<template>
  <button
    type="button"
    class="round-btn"
    :class="[variant, { active }]"
    :style="{ width: `${size}px`, height: `${size}px` }"
    :title="label"
    :aria-label="label"
    :aria-pressed="active"
  >
    <AppIcon :name="icon" :size="iconSize" />
  </button>
</template>

<style scoped>
.round-btn {
  flex: none;
  display: inline-grid;
  place-items: center;
  padding: 0;
  color: var(--eb-text);
  background: var(--eb-surface);
  border: 1px solid var(--eb-line);
  border-radius: 50%;
  cursor: pointer;
}
.round-btn:hover {
  border-color: var(--eb-line-strong);
}
.round-btn.active {
  color: var(--eb-primary-text);
  border-color: var(--eb-primary);
}
.round-btn.plain {
  background: var(--eb-field);
  border-color: transparent;
}
.round-btn.plain:hover {
  background: var(--eb-line);
}
.round-btn.primary {
  color: var(--eb-on-primary);
  background: var(--eb-primary);
  border-color: transparent;
}
.round-btn.primary:hover {
  background: var(--eb-primary-hover);
}
.round-btn:disabled {
  color: var(--eb-muted);
  opacity: 0.45;
  cursor: default;
}
.round-btn.primary:disabled {
  color: var(--eb-on-primary);
  background: var(--eb-primary);
}
</style>
