<script setup lang="ts">
import { NAlert, NButton, NSelect, NSpin } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PageHeader from '@/components/PageHeader.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { useLiveStore } from '@/stores/live'
import { formatBytes, formatDateTime } from '@/utils/format'
import { dotClass, groupStatus, runDuration, spillClass } from '@/utils/runs'

type Run = components['schemas']['Run']
type RunKind = components['schemas']['RunKind']
type RunStatus = components['schemas']['RunStatus']

// 运行记录（docs/04 §2.7）：标题旁是类型筛选胶囊，右边按状态筛选。每行是状态、类型和对象、触发方式、
// 开始时间、耗时、摘要。一次任务运行备份到多个目标时合成一组，可以展开。底部“加载更多”。
const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const live = useLiveStore()

const PAGE = 50
const runs = ref<Run[]>([])
const names = ref<{ plans: Record<string, string>; repos: Record<string, string> }>({ plans: {}, repos: {} })
const loading = ref(true)
const loadingMore = ref(false)
const hasMore = ref(false)
const loadError = ref('')
const expanded = ref<Set<string>>(new Set())

const kind = computed(() => (route.query.kind as RunKind | undefined) ?? undefined)
const status = computed(() => (route.query.status as RunStatus | undefined) ?? undefined)
const planId = computed(() => (route.query.planId as string | undefined) ?? undefined)
const repositoryId = computed(() => (route.query.repositoryId as string | undefined) ?? undefined)

const kinds = ['backup', 'restore', 'prune', 'check', 'selftest'] as const
const statusOptions = computed(() => [
  { value: '', label: t('runs.anyStatus') },
  ...(['running', 'queued', 'success', 'warning', 'failed', 'cancelled', 'interrupted'] as const).map(
    (s) => ({
      value: s,
      label: t(`run.status.${s}`),
    }),
  ),
])

function setQuery(q: Record<string, string | undefined>) {
  void router.replace({ query: { ...route.query, ...q } })
}

async function fetchPage(before?: string): Promise<Run[]> {
  const { data, error } = await api.GET('/runs', {
    params: {
      query: {
        kind: kind.value,
        status: status.value,
        planId: planId.value,
        repositoryId: repositoryId.value,
        before,
        limit: PAGE,
      },
    },
  })
  if (error || !data) throw toApiError(error)
  return data
}

async function loadNames() {
  const [p, r] = await Promise.all([api.GET('/plans'), api.GET('/repositories')])
  names.value = {
    plans: Object.fromEntries((p.data ?? []).map((x) => [x.id, x.name])),
    repos: Object.fromEntries((r.data ?? []).map((x) => [x.id, x.name])),
  }
}

async function load() {
  loadError.value = ''
  try {
    const page = await fetchPage()
    runs.value = page
    hasMore.value = page.length === PAGE
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}
async function more() {
  const last = runs.value.at(-1)
  if (!last) return
  loadingMore.value = true
  try {
    const page = await fetchPage(last.queuedAt)
    runs.value = [...runs.value, ...page]
    hasMore.value = page.length === PAGE
  } finally {
    loadingMore.value = false
  }
}
onMounted(() => {
  void loadNames()
  void load()
})
watch(
  () => route.query,
  () => void load(),
)

// 推送来的记录：已经在列表里的就地更新，新的插到最前面（符合当前筛选时）
const offEvents = live.on((e) => {
  if (e.type !== 'run.updated') return
  const r = e.data
  const i = runs.value.findIndex((x) => x.id === r.id)
  if (i >= 0) {
    runs.value = runs.value.map((x) => (x.id === r.id ? r : x))
    return
  }
  const match =
    (!kind.value || r.kind === kind.value) &&
    (!status.value || r.status === status.value) &&
    (!planId.value || r.planId === planId.value) &&
    (!repositoryId.value || r.repositoryId === repositoryId.value)
  if (match) runs.value = [r, ...runs.value].sort((a, b) => b.queuedAt.localeCompare(a.queuedAt))
  if (r.planId && !names.value.plans[r.planId]) void loadNames()
})
const offReconnect = live.onReconnect(() => void load())
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
})

interface Row {
  key: string
  runs: Run[]
  status: string
  head: Run
}
// 同一个 groupId 的记录合成一组（各目标按入队顺序）
const rows = computed<Row[]>(() => {
  const out: Row[] = []
  const byGroup = new Map<string, Row>()
  for (const r of runs.value) {
    const g = r.groupId
    if (g && byGroup.has(g)) {
      byGroup.get(g)!.runs.unshift(r)
      continue
    }
    const row: Row = { key: g ?? r.id, runs: [r], status: r.status, head: r }
    if (g) byGroup.set(g, row)
    out.push(row)
  }
  for (const row of out) {
    row.status = groupStatus(row.runs.map((r) => r.status))
    row.head = row.runs[0]!
  }
  return out
})

function toggle(key: string) {
  const s = new Set(expanded.value)
  if (s.has(key)) s.delete(key)
  else s.add(key)
  expanded.value = s
}

function objectName(r: Run): string {
  const plan = r.planId ? (names.value.plans[r.planId] ?? t('runs.deletedPlan')) : ''
  const repo = r.repositoryId ? (names.value.repos[r.repositoryId] ?? t('runs.deletedRepository')) : ''
  return [plan, repo].filter(Boolean).join(' → ')
}
function rowObject(row: Row): string {
  if (row.runs.length === 1) return objectName(row.head)
  const plan = row.head.planId ? (names.value.plans[row.head.planId] ?? t('runs.deletedPlan')) : ''
  return `${plan} · ${t('runs.targets', { n: row.runs.length })}`
}

interface BackupSummary {
  backup?: { files_new?: number; data_added?: number }
}
interface OtherSummary {
  restore?: { files_restored?: number; bytes_restored?: number }
  prune?: { bytes?: { remove_total?: number } }
  check?: { num_errors?: number }
}
function summaryText(rs: Run[]): string {
  const first = rs[0]
  if (!first) return ''
  const o = first.summary as OtherSummary
  if (first.kind === 'restore' && o.restore)
    return t('runs.summaryRestore', {
      files: o.restore.files_restored ?? 0,
      bytes: formatBytes(o.restore.bytes_restored ?? 0),
    })
  if (first.kind === 'prune' && o.prune)
    return t('runs.summaryPrune', { bytes: formatBytes(o.prune.bytes?.remove_total ?? 0) })
  if (first.kind === 'check' && o.check)
    return o.check.num_errors
      ? t('runs.summaryCheckErrors', { n: o.check.num_errors })
      : t('runs.summaryCheck')
  if (first.kind !== 'backup') return ''
  let files = 0
  let bytes = 0
  let any = false
  for (const r of rs) {
    const b = (r.summary as BackupSummary).backup
    if (b) {
      any = true
      files += b.files_new ?? 0
      bytes += b.data_added ?? 0
    }
  }
  return any ? t('runs.summaryBackup', { files, bytes: formatBytes(bytes) }) : ''
}

function rowTime(rs: Run[]) {
  const started = rs
    .map((r) => r.startedAt)
    .filter(Boolean)
    .sort()[0]
  const finished = rs.every((r) => r.finishedAt)
    ? rs
        .map((r) => r.finishedAt!)
        .sort()
        .at(-1)
    : undefined
  return { startedAt: started, finishedAt: finished }
}

const filterLabel = computed(() => {
  if (planId.value) return names.value.plans[planId.value] ?? ''
  if (repositoryId.value) return names.value.repos[repositoryId.value] ?? ''
  return ''
})
</script>

<template>
  <PageHeader :title="t('nav.runs')" mobile-only />
  <div class="eb-body">
    <div class="page">
      <div class="head">
        <h1 class="title">{{ t('nav.runs') }}</h1>
        <div class="eb-fpills" data-test="kind-filters">
          <button
            type="button"
            class="eb-fpill"
            :class="{ on: !kind }"
            @click="setQuery({ kind: undefined })"
          >
            {{ t('runs.filters.all') }}
          </button>
          <button
            v-for="k in kinds"
            :key="k"
            type="button"
            class="eb-fpill"
            :class="{ on: kind === k }"
            :data-test="`kind-${k}`"
            @click="setQuery({ kind: k })"
          >
            {{ t(`runs.filters.${k}`) }}
          </button>
        </div>
        <span class="eb-grow" />
        <span v-if="filterLabel" class="eb-pill">
          {{ filterLabel }}
          <button
            type="button"
            class="clear"
            @click="setQuery({ planId: undefined, repositoryId: undefined })"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </span>
        <NSelect
          :value="status ?? ''"
          :options="statusOptions"
          class="status"
          size="small"
          data-test="status-filter"
          @update:value="(v: string) => setQuery({ status: v || undefined })"
        />
      </div>

      <div v-if="loading" class="center"><NSpin /></div>
      <NAlert v-else-if="loadError" type="error" data-test="load-error">
        {{ loadError }}
        <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
      </NAlert>
      <div v-else-if="rows.length === 0" class="eb-card empty eb-muted" data-test="runs-empty">
        {{ t('runs.empty') }}
      </div>
      <div v-else class="eb-card list">
        <template v-for="row in rows" :key="row.key">
          <div class="tr" :data-test="`run-row-${row.head.id}`">
            <span>
              <span class="eb-spill" :class="spillClass(row.status)">
                <span class="eb-dot" :class="dotClass(row.status)" />{{ t(`run.status.${row.status}`) }}
              </span>
            </span>
            <span class="obj">
              <RouterLink :to="{ name: 'run', params: { id: row.head.id } }" class="kind">{{
                t(`run.kind.${row.head.kind}`)
              }}</RouterLink>
              <span class="eb-muted sub">{{ rowObject(row) }}</span>
            </span>
            <span class="eb-muted">{{ t(`runs.trigger.${row.head.trigger}`) }}</span>
            <span class="eb-mono">{{
              formatDateTime(rowTime(row.runs).startedAt ?? row.head.queuedAt)
            }}</span>
            <span class="eb-mono eb-muted">{{ runDuration(rowTime(row.runs), t) }}</span>
            <span class="eb-muted sub">{{ summaryText(row.runs) }}</span>
            <span class="ops">
              <NButton
                v-if="row.runs.length > 1"
                text
                size="small"
                :data-test="`expand-${row.head.id}`"
                @click="toggle(row.key)"
              >
                {{ expanded.has(row.key) ? t('runs.collapse') : t('runs.expand') }}
              </NButton>
            </span>
          </div>
          <template v-if="row.runs.length > 1 && expanded.has(row.key)">
            <div v-for="r in row.runs" :key="r.id" class="tr child" :data-test="`run-child-${r.id}`">
              <span>
                <span class="eb-spill" :class="spillClass(r.status)">
                  <span class="eb-dot" :class="dotClass(r.status)" />{{ t(`run.status.${r.status}`) }}
                </span>
              </span>
              <span class="obj">
                <RouterLink :to="{ name: 'run', params: { id: r.id } }" class="kind">{{
                  r.repositoryId ? (names.repos[r.repositoryId] ?? t('runs.deletedRepository')) : ''
                }}</RouterLink>
              </span>
              <span />
              <span class="eb-mono">{{ r.startedAt ? formatDateTime(r.startedAt) : '' }}</span>
              <span class="eb-mono eb-muted">{{ runDuration(r, t) }}</span>
              <span class="eb-muted sub">{{ summaryText([r]) || r.error }}</span>
              <span />
            </div>
          </template>
        </template>
        <div v-if="hasMore" class="more">
          <NButton text type="primary" :loading="loadingMore" data-test="load-more" @click="more">{{
            t('runs.loadMore')
          }}</NButton>
        </div>
      </div>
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
.head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
}
.title {
  margin: 0 8px 0 0;
  font-size: var(--eb-fs-title);
  line-height: var(--eb-lh-title);
  font-weight: 600;
  letter-spacing: -0.3px;
}
.status {
  width: 140px;
}
.clear {
  display: inline-grid;
  place-items: center;
  padding: 0;
  color: var(--eb-muted);
  background: none;
  border: 0;
  cursor: pointer;
}
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}
.empty {
  padding: 48px 24px;
  text-align: center;
}
.list {
  overflow-x: auto;
}
.tr {
  display: grid;
  grid-template-columns: 110px minmax(220px, 1.4fr) 60px 140px 100px minmax(160px, 1fr) 60px;
  align-items: center;
  gap: 12px;
  min-width: 960px;
  min-height: 60px;
  padding: 8px 16px;
  font-size: 13px;
  border-top: 1px solid var(--eb-line);
}
.tr:first-child {
  border-top: 0;
}
.tr:hover {
  background: var(--eb-surface-subtle);
}
.tr.child {
  min-height: 44px;
  padding-left: 40px;
  background: var(--eb-surface-subtle);
}
.obj {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.kind {
  font-weight: 600;
  color: var(--eb-text);
  text-decoration: none;
}
.kind:hover {
  color: var(--eb-primary-text);
}
.sub {
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ops {
  display: flex;
  justify-content: flex-end;
}
.more {
  display: flex;
  justify-content: center;
  padding: 12px;
  border-top: 1px solid var(--eb-line);
}
@media (max-width: 599px) {
  .title {
    display: none;
  }
  .head {
    flex-wrap: nowrap;
    overflow-x: auto;
  }
}
</style>
