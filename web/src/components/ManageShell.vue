<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import ManageTabs from '@/components/ManageTabs.vue'
import PageHeader from '@/components/PageHeader.vue'
import { useLiveStore } from '@/stores/live'
import { useSessionStore } from '@/stores/session'
import { useMediaQuery } from '@/utils/media'

// 管理工作区（仓库、存储、通知、系统，docs/04 §2.2）：
// 窗口宽度不小于 900px 时，左边是粘性的导航卡片和实例概况卡片，右边是内容区；
// 更窄时左边的导航变成标题下面的一排筛选胶囊。
defineProps<{
  title: string
  subtitle?: string
}>()

const { t } = useI18n()
const session = useSessionStore()
const live = useLiveStore()
const narrow = useMediaQuery('(max-width: 899px)')
</script>

<template>
  <div class="manage-shell">
    <PageHeader :title="t('nav.manage')" mobile-only>
      <ManageTabs />
    </PageHeader>
    <div class="eb-body manage-scroll">
      <div class="manage-frame">
        <!-- 桌面左侧管理导航栏 -->
        <aside v-if="!narrow" class="manage-aside">
          <div class="eb-card nav-card">
            <div class="eb-section-label nav-heading">{{ t('manage.console') }}</div>
            <ManageTabs vertical />
          </div>
          <div v-if="session.info" class="eb-card meta-card">
            <div class="eb-section-label">{{ t('manage.instanceSummary') }}</div>
            <div class="meta-name">
              <span class="eb-dot" :class="live.connected ? 'success' : 'warning'" />
              <span>{{ session.info.name }}</span>
            </div>
            <div class="meta-rows">
              <div class="meta-row">
                <span>{{ t('account.version') }}</span>
                <span class="eb-mono">{{ session.info.version }}</span>
              </div>
            </div>
          </div>
        </aside>

        <!-- 右侧内容工作台 -->
        <section class="manage-main">
          <div v-if="narrow" class="tablet-tabs">
            <ManageTabs />
          </div>
          <header class="ws-head">
            <div class="ws-titles">
              <h2>{{ title }}</h2>
              <p v-if="subtitle" class="ws-sub">{{ subtitle }}</p>
            </div>
            <div v-if="$slots.actions" class="ws-actions">
              <slot name="actions" />
            </div>
          </header>
          <slot />
        </section>
      </div>
    </div>
  </div>
</template>

<style scoped>
.manage-shell {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.manage-scroll {
  padding-top: var(--eb-s5);
}
.manage-frame {
  display: grid;
  grid-template-columns: 236px minmax(0, 1fr);
  gap: var(--eb-s6);
  align-items: start;
  max-width: 1360px;
  margin: 0 auto;
}
.manage-aside {
  position: sticky;
  top: 0;
  display: flex;
  flex-direction: column;
  gap: var(--eb-s4);
}
.nav-card {
  padding: 14px 10px 10px;
}
.nav-heading {
  padding: 0 10px 10px;
}
.meta-card {
  padding: 14px 16px;
}
.meta-name {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 8px 0 12px;
  font-size: 14px;
  font-weight: 600;
}
.meta-rows {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding-top: 10px;
  border-top: 1px solid var(--eb-line);
}
.meta-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
  color: var(--eb-muted);
}
.meta-row > :last-child {
  color: var(--eb-text);
  font-weight: 500;
}
.manage-main {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--eb-s4);
}
.tablet-tabs {
  display: none;
}
.ws-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--eb-s3);
}
.ws-titles {
  min-width: 0;
}
.ws-titles h2 {
  margin: 0;
  font-size: 22px;
  line-height: 30px;
  font-weight: 600;
  letter-spacing: -0.3px;
}
.ws-sub {
  margin: 2px 0 0;
  font-size: 13px;
  color: var(--eb-muted);
}
.ws-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--eb-s2);
}

@media (max-width: 899px) {
  .manage-frame {
    grid-template-columns: minmax(0, 1fr);
  }
  .tablet-tabs {
    display: flex;
  }
}
@media (max-width: 599px) {
  /* 手机端 PageHeader 已有 ManageTabs，隐藏这里避免重复 */
  .tablet-tabs {
    display: none;
  }
  .ws-titles h2 {
    font-size: 18px;
    line-height: 26px;
  }
}
</style>
