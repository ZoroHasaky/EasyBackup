<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import ManageShell from '@/components/ManageShell.vue'
import PageHeader from '@/components/PageHeader.vue'

// 还没有做的页面。后续里程碑按 docs/05 的任务逐个替换成正式页面。
const { t } = useI18n()
const route = useRoute()
const titles: Record<string, string> = {
  plans: 'nav.plans',
  plan: 'nav.plans',
  runs: 'nav.runs',
  run: 'nav.runs',
  repositories: 'nav.repositories',
  repository: 'nav.repositories',
  storages: 'nav.storages',
  notifications: 'nav.notifications',
  system: 'nav.system',
}
const title = computed(() => t(titles[String(route.name)] ?? 'app.name'))
</script>

<template>
  <ManageShell v-if="route.meta.manage" :title="title">
    <div class="eb-card coming" data-test="placeholder">{{ t('common.comingSoon') }}</div>
  </ManageShell>
  <template v-else>
    <PageHeader :title="title" mobile-only />
    <div class="eb-body">
      <div class="page">
        <h1 class="title">{{ title }}</h1>
        <div class="eb-card coming" data-test="placeholder">{{ t('common.comingSoon') }}</div>
      </div>
    </div>
  </template>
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
}
.coming {
  padding: 48px var(--eb-s6);
  text-align: center;
  color: var(--eb-muted);
}
@media (max-width: 599px) {
  .title {
    display: none;
  }
}
</style>
