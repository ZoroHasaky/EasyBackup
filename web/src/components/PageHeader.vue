<script setup lang="ts">
import InstancePill from './InstancePill.vue'

// 页面标题栏。桌面端外壳已有顶栏，这里按需呈现轻量的标题和工具条；
// 手机端作为页面顶部标题栏，并显示实例胶囊（compact 时隐藏以便给右侧操作腾出空间）。
defineProps<{
  title: string
  /** 手机上不显示实例名：右侧放了别的东西，放不下 */
  compact?: boolean
  /** 桌面端隐藏此标题栏（仅在手机端显示） */
  mobileOnly?: boolean
}>()
</script>

<template>
  <header class="page-head" :class="{ compact, 'mobile-only': mobileOnly }">
    <h1>{{ title }}</h1>
    <div v-if="$slots.default" class="lead"><slot /></div>
    <span class="eb-grow" />
    <slot name="actions" />
    <InstancePill class="server" />
  </header>
</template>

<style scoped>
.page-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--eb-s3);
  min-height: 56px;
  padding: 0 var(--eb-s6);
}
.page-head.mobile-only {
  display: none;
}
h1 {
  margin: 0 var(--eb-s2) 0 0;
  font-size: 20px;
  line-height: 28px;
  font-weight: 600;
  letter-spacing: -0.25px;
  white-space: nowrap;
}
.lead {
  display: flex;
  align-items: center;
  gap: var(--eb-s2);
  min-width: 0;
}
/* 桌面端顶栏已有实例胶囊，不重复展示 */
.server {
  display: none;
}
@media (max-width: 599px) {
  .page-head,
  .page-head.mobile-only {
    display: flex;
    flex-wrap: wrap;
    row-gap: 0;
    min-height: 56px;
    padding: 0 var(--eb-s4);
    background: var(--eb-surface);
    border-bottom: 1px solid var(--eb-line);
  }
  h1 {
    font-size: 20px;
    line-height: 56px;
  }
  .lead {
    order: 1;
    flex-basis: 100%;
    padding-bottom: 10px;
  }
  .server {
    display: inline-flex;
  }
  .compact .server {
    display: none;
  }
}
</style>
