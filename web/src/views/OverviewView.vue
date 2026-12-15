<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import AppIcon from '@/components/ui/AppIcon.vue'

// 概览（docs/04 §2.4）。统计、需要处理、正在运行、最近运行和仓库在 M4-3 做；
// 在那之前还没有任何备份任务，只显示空状态，引导先去添加存储。
const { t } = useI18n()
</script>

<template>
  <PageHeader :title="t('nav.overview')" mobile-only />
  <div class="eb-body">
    <div class="page">
      <h1 class="title">{{ t('nav.overview') }}</h1>
      <div class="eb-card empty" data-test="overview-empty">
        <span class="empty-icon"><AppIcon name="backup" :size="28" /></span>
        <div class="empty-title">{{ t('overview.empty') }}</div>
        <p class="eb-muted">{{ t('overview.emptyHelp') }}</p>
        <RouterLink :to="{ name: 'storages' }" class="eb-link">{{ t('nav.storages') }}</RouterLink>
      </div>
    </div>
  </div>
</template>

<style scoped>
.page {
  max-width: 1360px;
  margin: 0 auto;
}
.title {
  margin: 0 0 var(--eb-s4);
  font-size: var(--eb-fs-title);
  line-height: var(--eb-lh-title);
  font-weight: 600;
  letter-spacing: -0.3px;
}
.empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--eb-s2);
  padding: 48px var(--eb-s6);
  text-align: center;
}
.empty-icon {
  display: grid;
  place-items: center;
  width: 56px;
  height: 56px;
  margin-bottom: var(--eb-s2);
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
  border-radius: var(--eb-r-lg);
}
.empty-title {
  font-size: var(--eb-fs-section);
  line-height: var(--eb-lh-section);
  font-weight: 600;
}
.empty p {
  margin: 0;
}
@media (max-width: 599px) {
  .title {
    display: none;
  }
}
</style>
