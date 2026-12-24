<script setup lang="ts">
import { NAlert, NButton, NProgress, NSpin, useDialog, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PageHeader from '@/components/PageHeader.vue'
import RunList from '@/components/RunList.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { useLiveStore } from '@/stores/live'
import { useProgressStore } from '@/stores/progress'
import { formatBytes, formatDateTime } from '@/utils/format'

type Overview = components['schemas']['Overview']
type Run = components['schemas']['Run']
type Repository = components['schemas']['Repository']
type Alert = components['schemas']['Alert']

// 概览（docs/04 §2.4）：统计、需要处理、正在运行、最近运行、仓库。
// 运行状态、提示、仓库有变化时重新拉取；进度从 stores/progress 读，随推送更新。
const { t, te } = useI18n()
const live = useLiveStore()
const progress = useProgressStore()
const dialog = useDialog()
const message = useMessage()

const overview = ref<Overview>()
const recent = ref<Run[]>([])
const repos = ref<Repository[]>([])
const names = ref<{ plans: Record<string, string>; repos: Record<string, string> }>({ plans: {}, repos: {} })
const loading = ref(true)
const loadError = ref('')

async function load() {
  loadError.value = ''
  try {
    const [o, r, rp, p] = await Promise.all([
      api.GET('/overview'),
      api.GET('/runs', { params: { query: { limit: 10 } } }),
      api.GET('/repositories'),
      api.GET('/plans'),
    ])
    if (o.error || !o.data) throw toApiError(o.error)
    overview.value = o.data
    recent.value = r.data ?? []
    repos.value = rp.data ?? []
    names.value = {
      plans: Object.fromEntries((p.data ?? []).map((x) => [x.id, x.name])),
      repos: Object.fromEntries(repos.value.map((x) => [x.id, x.name])),
    }
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}

// 推送来的事件多时合并成一次刷新
let timer: ReturnType<typeof setTimeout> | undefined
function reload() {
  if (timer) return
  timer = setTimeout(() => {
    timer = undefined
    void load()
  }, 300)
}
onMounted(() => void load())
const offEvents = live.on((e) => {
  if (e.type === 'run.updated' || e.type === 'alert.updated' || e.type === 'repository.updated') reload()
})
const offReconnect = live.onReconnect(() => void load())
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
  if (timer) clearTimeout(timer)
})

const empty = computed(
  () => overview.value && overview.value.plans.total === 0 && overview.value.repositories === 0,
)

function runTitle(r: Run): string {
  const plan = r.planId ? (names.value.plans[r.planId] ?? t('runs.deletedPlan')) : ''
  const repo = r.repositoryId ? (names.value.repos[r.repositoryId] ?? t('runs.deletedRepository')) : ''
  return [plan || t(`run.kind.${r.kind}`), repo].filter(Boolean).join(' → ')
}
function percentOf(r: Run) {
  return Math.floor((progress.byRun[r.id]?.percent ?? 0) * 100)
}
function cancel(r: Run) {
  dialog.warning({
    title: t('runs.cancel'),
    content: t('runs.cancelConfirm'),
    positiveText: t('runs.cancel'),
    negativeText: t('common.close'),
    onPositiveClick: async () => {
      const { error } = await api.POST('/runs/{id}/cancel', { params: { path: { id: r.id } } })
      if (error) message.error(errorMessage(toApiError(error), t, te))
      else message.info(t('plans.cancelRequested'))
    },
  })
}

// 源文件检查失败和有发现用不同的文案
const alertKey = (a: Alert) => (a.kind === 'scrub_found' && a.status === 'failed' ? 'scrub_failed' : a.kind)
function alertLink(a: Alert) {
  if (a.kind === 'plan_failed' || a.kind === 'scrub_found') return { name: 'plan', params: { id: a.id } }
  if (a.kind === 'kit_missing') return { name: 'repositories' }
  return { name: 'repository', params: { id: a.id } }
}
</script>

<template>
  <PageHeader :title="t('nav.overview')" mobile-only />
  <div class="eb-body">
    <div class="page">
      <h1 class="title">{{ t('nav.overview') }}</h1>
      <div v-if="loading" class="center"><NSpin /></div>
      <NAlert v-else-if="loadError" type="error" data-test="load-error">
        {{ loadError }}
        <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
      </NAlert>

      <div v-else-if="empty" class="eb-card empty" data-test="overview-empty">
        <span class="empty-icon"><AppIcon name="backup" :size="28" /></span>
        <div class="empty-title">{{ t('overview.empty') }}</div>
        <p class="eb-muted">{{ t('overview.emptyHelp') }}</p>
        <RouterLink :to="{ name: 'storages' }" class="eb-link">{{ t('nav.storages') }}</RouterLink>
      </div>

      <template v-else-if="overview">
        <!-- 统计 -->
        <div class="stats">
          <RouterLink :to="{ name: 'plans' }" class="eb-card stat" data-test="stat-plans">
            <span class="stat-label">{{ t('overview.plans') }}</span>
            <span class="stat-value eb-tabular"
              >{{ overview.plans.enabled }}<small> / {{ overview.plans.total }}</small></span
            >
            <span class="stat-sub eb-muted">{{ t('overview.plansSub') }}</span>
          </RouterLink>
          <RouterLink :to="{ name: 'runs' }" class="eb-card stat" data-test="stat-runs">
            <span class="stat-label">{{ t('overview.last24h') }}</span>
            <span class="stat-value runs eb-tabular">
              <span class="ok" :title="t('run.status.success')">{{ overview.last24h.success }}</span>
              <span class="warn" :title="t('run.status.warning')">{{ overview.last24h.warning }}</span>
              <span class="bad" :title="t('run.status.failed')">{{ overview.last24h.failed }}</span>
            </span>
            <span class="stat-sub eb-muted">{{ t('overview.last24hSub') }}</span>
          </RouterLink>
          <RouterLink :to="{ name: 'repositories' }" class="eb-card stat" data-test="stat-size">
            <span class="stat-label">{{ t('overview.size') }}</span>
            <span class="stat-value eb-tabular">{{ formatBytes(overview.totalSize) }}</span>
            <span class="stat-sub eb-muted">{{ t('overview.sizeSub', { n: overview.repositories }) }}</span>
          </RouterLink>
          <RouterLink
            v-if="overview.nextRun"
            :to="{ name: 'plan', params: { id: overview.nextRun.planId } }"
            class="eb-card stat"
            data-test="stat-next"
          >
            <span class="stat-label">{{ t('overview.next') }}</span>
            <span class="stat-value next eb-mono">{{ formatDateTime(overview.nextRun.at) }}</span>
            <span class="stat-sub eb-muted">{{ overview.nextRun.planName }}</span>
          </RouterLink>
          <div v-else class="eb-card stat" data-test="stat-next">
            <span class="stat-label">{{ t('overview.next') }}</span>
            <span class="stat-value next">—</span>
            <span class="stat-sub eb-muted">{{ t('overview.noSchedule') }}</span>
          </div>
        </div>

        <!-- 需要处理 -->
        <div v-if="overview.alerts.length" class="alerts" data-test="alerts">
          <NAlert
            v-for="a in overview.alerts"
            :key="`${a.kind}-${a.id}`"
            :type="a.kind === 'kit_missing' ? 'warning' : 'error'"
            :data-test="`alert-${a.kind}-${a.id}`"
          >
            {{
              t(`overview.alert.${alertKey(a)}`, {
                name: a.name,
                n: a.count ?? 0,
                at: a.at ? formatDateTime(a.at) : '',
              })
            }}
            <RouterLink :to="alertLink(a)" class="eb-link">{{ t('overview.handle') }}</RouterLink>
          </NAlert>
        </div>

        <!-- 正在运行 -->
        <section v-if="overview.active.length" class="eb-card section" data-test="active">
          <h2 class="card-title">{{ t('overview.active') }}</h2>
          <div v-for="r in overview.active" :key="r.id" class="active-row" :data-test="`active-${r.id}`">
            <div class="active-head">
              <RouterLink :to="{ name: 'run', params: { id: r.id } }" class="kind">{{
                runTitle(r)
              }}</RouterLink>
              <span class="eb-spill" :class="r.status === 'running' ? 'run' : ''">{{
                t(`run.status.${r.status}`)
              }}</span>
              <span class="eb-grow" />
              <NButton size="small" secondary :data-test="`cancel-${r.id}`" @click="cancel(r)">{{
                t('runs.cancel')
              }}</NButton>
            </div>
            <template v-if="r.status === 'running' && progress.byRun[r.id]">
              <NProgress type="line" :percentage="percentOf(r)" processing :data-test="`progress-${r.id}`" />
              <div class="active-meta eb-muted">
                <span v-if="progress.byRun[r.id]?.totalBytes" class="eb-tabular" :data-test="`bytes-${r.id}`">
                  {{ formatBytes(progress.byRun[r.id]?.bytesDone ?? 0) }} /
                  {{ formatBytes(progress.byRun[r.id]?.totalBytes ?? 0) }}
                </span>
                <span class="eb-mono file">{{ progress.byRun[r.id]?.currentFiles?.[0] }}</span>
              </div>
            </template>
          </div>
        </section>

        <!-- 最近运行 -->
        <section class="eb-card section flush" data-test="recent">
          <div class="section-head">
            <h2 class="card-title">{{ t('overview.recent') }}</h2>
            <RouterLink :to="{ name: 'runs' }" class="eb-link">{{ t('overview.all') }}</RouterLink>
          </div>
          <div v-if="recent.length === 0" class="eb-muted none">{{ t('runs.empty') }}</div>
          <RunList v-else :runs="recent" :names="names" />
        </section>

        <!-- 仓库 -->
        <section class="eb-card section flush" data-test="repos">
          <div class="section-head">
            <h2 class="card-title">{{ t('nav.repositories') }}</h2>
            <RouterLink :to="{ name: 'repositories' }" class="eb-link">{{ t('overview.all') }}</RouterLink>
          </div>
          <div v-if="repos.length === 0" class="eb-muted none">{{ t('overview.noRepos') }}</div>
          <RouterLink
            v-for="r in repos"
            :key="r.id"
            :to="{ name: 'repository', params: { id: r.id } }"
            class="repo-row"
            :data-test="`repo-${r.id}`"
          >
            <span class="obj">
              <span class="kind">{{ r.name }}</span>
              <span class="eb-muted sub">{{ r.storageName }}</span>
            </span>
            <span class="eb-tabular size">{{ r.stats ? formatBytes(r.stats.totalSize) : '—' }}</span>
            <span class="eb-muted eb-tabular count">{{
              t('overview.snapshots', { n: r.stats?.snapshotsCount ?? 0 })
            }}</span>
            <span class="check">
              <template v-if="r.lastCheckAt">
                <span class="eb-dot" :class="r.lastCheckStatus === 'failed' ? 'failed' : 'success'" />
                <span :class="r.lastCheckStatus === 'failed' ? 'bad' : 'eb-muted'">{{
                  t(r.lastCheckStatus === 'failed' ? 'overview.checkFailed' : 'overview.checkOk')
                }}</span>
              </template>
              <span v-else class="eb-muted">{{ t('overview.neverChecked') }}</span>
            </span>
          </RouterLink>
        </section>
      </template>
    </div>
  </div>
</template>

<style scoped>
.page {
  display: flex;
  flex-direction: column;
  gap: var(--eb-s4);
  max-width: 1360px;
  margin: 0 auto;
}
.title {
  margin: 0;
  font-size: var(--eb-fs-title);
  line-height: var(--eb-lh-title);
  font-weight: 600;
  letter-spacing: -0.3px;
}
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}

.stats {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--eb-s4);
}
.stat {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 16px 18px;
  color: inherit;
  text-decoration: none;
}
a.stat:hover {
  border-color: var(--eb-primary);
}
.stat-label {
  font-size: 13px;
  color: var(--eb-muted);
}
.stat-value {
  font-size: 26px;
  line-height: 34px;
  font-weight: 600;
}
.stat-value small {
  font-size: 15px;
  font-weight: 500;
  color: var(--eb-muted);
}
.stat-value.runs {
  display: flex;
  gap: 14px;
}
.stat-value.next {
  font-size: 18px;
  line-height: 34px;
}
.stat-sub {
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ok {
  color: var(--eb-success);
}
.warn {
  color: var(--eb-warning);
}
.bad {
  color: var(--eb-danger);
}

.alerts {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.alerts .eb-link {
  margin-left: 8px;
}

.section {
  padding: 16px 18px;
}
.section.flush {
  padding: 0;
  overflow: hidden;
}
.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 14px 18px;
  border-bottom: 1px solid var(--eb-line);
}
.card-title {
  margin: 0;
  font-size: var(--eb-fs-section);
  line-height: var(--eb-lh-section);
  font-weight: 600;
}
.section:not(.flush) .card-title {
  margin-bottom: 4px;
}
.none {
  padding: 24px 18px;
  text-align: center;
}

.active-row {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 0;
  border-top: 1px solid var(--eb-line);
}
.active-row:first-of-type {
  border-top: 0;
}
.active-head {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.active-meta {
  display: flex;
  gap: 16px;
  font-size: 12px;
  min-width: 0;
}
.file {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.kind {
  font-weight: 600;
  color: var(--eb-text);
  text-decoration: none;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.kind:hover {
  color: var(--eb-primary-text);
}
.repo-row {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) 110px 110px minmax(0, 1fr);
  align-items: center;
  gap: 12px;
  min-height: 56px;
  padding: 8px 18px;
  font-size: 13px;
  color: inherit;
  text-decoration: none;
  border-top: 1px solid var(--eb-line);
}
.repo-row:first-of-type {
  border-top: 0;
}
.repo-row:hover {
  background: var(--eb-surface-subtle);
}
.obj {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.sub {
  font-size: 12px;
}
.check {
  display: flex;
  align-items: center;
  gap: 6px;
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

@media (max-width: 1099px) {
  .stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 599px) {
  .title {
    display: none;
  }
  .stats {
    gap: var(--eb-s3);
  }
  .stat {
    padding: 12px 14px;
  }
  .stat-value {
    font-size: 22px;
    line-height: 28px;
  }
  .stat-value.next {
    font-size: 14px;
    line-height: 28px;
  }
  .repo-row {
    grid-template-columns: minmax(0, 1fr) auto;
    padding: 10px 14px;
  }
  .count {
    display: none;
  }
  .check {
    grid-column: 1 / -1;
    font-size: 12px;
  }
}
</style>
