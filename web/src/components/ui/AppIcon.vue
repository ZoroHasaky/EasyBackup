<script setup lang="ts">
import { ICONS, type IconName } from '@/icons/material'

// 图标：Material Icons 圆角版，与 EasyCam 是同一套（icons/material.ts）。颜色跟随文字颜色。
withDefaults(defineProps<{ name: IconName; size?: number }>(), { size: 20 })
</script>

<template>
  <svg class="app-icon" viewBox="0 0 24 24" :width="size" :height="size" aria-hidden="true" focusable="false">
    <path v-for="(d, i) in ICONS[name]" :key="i" :d="d" />
  </svg>
</template>

<style scoped>
.app-icon {
  flex: none;
  display: block;
  fill: currentcolor;
}
</style>
