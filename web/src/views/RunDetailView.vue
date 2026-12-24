<script setup lang="ts">
import { NAlert, NButton, NCheckbox, NProgress, NSpin, useDialog, useMessage } from 'naive-ui'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PageHeader from '@/components/PageHeader.vue'
import RestoredFiles from '@/components/RestoredFiles.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import { useLiveStore } from '@/stores/live'
import { useProgressStore } from '@/stores/progress'
import { formatBytes, formatDateTime } from '@/utils/format'
import { dotClass, formatDuration, runDuration, spillClass } from '@/utils/runs'

type Run = components['schemas']['Run']

// 运行详情（docs/04 §2.7）：运行中显示进度条和取消按钮；结束后显示统计；失败时错误信息放在提示条里；
// 下面是日志，等宽字体，运行中自动跟到最新一行。同一次运行的其他目标列在旁边。
const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const message = useMessage()
const dialogs = useDialog()
const live = useLiveStore()
const progress = useProgressStore()

const id = computed(() => String(route.params.id))
const run = ref<Run>()
const group = ref<Run[]>([])
const names = ref<{ plan?: string; repo?: string; repos: Record<string, string> }>({ repos: {} })
const loading = ref(true)
const loadError = ref('')
const log = ref('')
const logOffset = ref(0)
const follow = ref(true)
const logEl = ref<HTMLElement>()
const now = ref(Date.now())

const active = computed(() => ['queued', 'running'].includes(run.value?.status ?? ''))
const prog = computed(() => progress.byRun[id.value])

async function load() {
  loadError.value = ''
  try {
    const r = await api.GET('/runs/{id}', { params: { path: { id: id.value } } })
    if (r.error || !r.data) throw toApiError(r.error)
    run.value = r.data
    const [plans, repos] = await Promise.all([api.GET('/plans'), api.GET('/repositories')])
    const repoNames = Object.fromEntries((repos.data ?? []).map((x) => [x.id, x.name]))
    names.value = {
      plan: r.data.planId ? (plans.data ?? []).find((p) => p.id === r.data!.planId)?.name : undefined,
      repo: r.data.repositoryId ? repoNames[r.data.repositoryId] : undefined,
      repos: repoNames,
    }
    if (r.data.groupId && r.data.planId) {
      const g = await api.GET('/runs', { params: { query: { planId: r.data.planId, limit: 50 } } })
      group.value = (g.data ?? []).filter((x) => x.groupId === r.data!.groupId).reverse()
    } else group.value = []
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}

async function refreshStatus() {
  const { data } = await api.GET('/runs/{id}', { params: { path: { id: id.value } } })
  if (data && data.id === id.value && data.status !== run.value?.status) run.value = data
}

// 同一时间只读一次日志：两次同时从同一个偏移读，内容会重复
let reading: Promise<void> | undefined
function readLog(): Promise<void> {
  reading ??= readLogOnce().finally(() => (reading = undefined))
  return reading
}
async function readLogOnce() {
  const { data, response } = await api.GET('/runs/{id}/log', {
    params: { path: { id: id.value }, query: { offset: logOffset.value } },
    parseAs: 'text',
  })
  if (!response.ok || typeof data !== 'string') return
  const size = Number(response.headers.get('X-Log-Size'))
  if (data) {
    log.value += data
    logOffset.value += new TextEncoder().encode(data).length
  } else if (Number.isFinite(size) && size < logOffset.value) {
    // 日志被清理过，从头读
    log.value = ''
    logOffset.value = 0
  }
  if (follow.value && data) {
    await nextTick()
    if (logEl.value) logEl.value.scrollTop = logEl.value.scrollHeight
  }
}

let logTimer: ReturnType<typeof setInterval> | undefined
let clock: ReturnType<typeof setInterval> | undefined
function startPolling() {
  stopPolling()
  logTimer = setInterval(() => {
    void readLog()
    // 很快结束的运行（覆盖源文件）可能在页面订阅推送之前就结束了，顺便读一次状态
    void refreshStatus()
  }, 1500)
  clock = setInterval(() => (now.value = Date.now()), 1000)
}
function stopPolling() {
  clearInterval(logTimer)
  clearInterval(clock)
}

async function init() {
  loading.value = true
  log.value = ''
  logOffset.value = 0
  await load()
  await readLog()
  if (active.value) startPolling()
}
onMounted(init)
watch(id, init)
watch(active, (a) => {
  if (a) startPolling()
  else {
    stopPolling()
    void readLog()
  }
})

const offEvents = live.on((e) => {
  if (e.type !== 'run.updated') return
  if (e.data.id === id.value) run.value = e.data
  if (run.value?.groupId && e.data.groupId === run.value.groupId)
    group.value = group.value.map((x) => (x.id === e.data.id ? e.data : x))
})
const offReconnect = live.onReconnect(() => void load())
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
  stopPolling()
})

function cancel() {
  dialogs.warning({
    title: t('runs.cancel'),
    content: t('runs.cancelConfirm'),
    positiveText: t('runs.cancel'),
    negativeText: t('common.close'),
    onPositiveClick: async () => {
      const { error } = await api.POST('/runs/{id}/cancel', { params: { path: { id: id.value } } })
      if (error) message.error(errorMessage(toApiError(error), t, te))
      else message.info(t('plans.cancelRequested'))
    },
  })
}

interface BackupSummary {
  backup?: {
    files_new: number
    files_changed: number
    files_unmodified: number
    data_added: number
    data_added_packed: number
    total_bytes_processed: number
    total_files_processed?: number
    total_duration: number
  }
  fileErrors?: number
  errors?: string[]
  removed?: number
  forgetError?: string
  restore?: { files_restored: number; files_skipped: number; bytes_restored: number; total_bytes: number }
  target?: string
  prune?: { bytes: { remove_total: number; remaining: number } }
  check?: { num_errors: number }
  sizeBefore?: number
  sizeAfter?: number
  files?: unknown[]
  mode?: string
  // 源文件检查（ScrubSummary）
  baselineId?: string
  baselineTime?: string
  suspects?: { path: string; size: number; mtime: string }[]
  suspectCount?: number
  changed?: number
  ignored?: number
  cleanupError?: string
}
const summary = computed(() => (run.value?.summary ?? {}) as BackupSummary)
const percent = computed(() => Math.floor((prog.value?.percent ?? 0) * 100))

const title = computed(() => {
  if (!run.value) return t('runs.detail')
  return `${t(`run.kind.${run.value.kind}`)} · ${[names.value.plan, names.value.repo].filter(Boolean).join(' → ')}`
})
</script>

<template>
  <PageHeader :title="t('runs.detail')" mobile-only />
  <div class="eb-body">
    <div class="page">
      <div v-if="loading" class="center"><NSpin /></div>
      <NAlert v-else-if="loadError" type="error" data-test="load-error">{{ loadError }}</NAlert>
      <template v-else-if="run">
        <div class="head">
          <RoundIconButton
            icon="arrow_back"
            :label="t('common.back')"
            variant="plain"
            @click="router.back()"
          />
          <h1 class="title" data-test="run-title">{{ title }}</h1>
          <span class="eb-spill" :class="spillClass(run.status)" data-test="run-status">
            <span class="eb-dot" :class="dotClass(run.status)" />{{ t(`run.status.${run.status}`) }}
          </span>
          <span class="eb-grow" />
          <NButton v-if="active" type="error" secondary data-test="cancel" @click="cancel">{{
            t('runs.cancel')
          }}</NButton>
        </div>

        <div class="eb-card meta">
          <div>
            <span class="eb-muted">{{ t('runs.queuedAt') }}</span>
            <span class="eb-mono">{{ formatDateTime(run.queuedAt) }}</span>
          </div>
          <div v-if="run.startedAt">
            <span class="eb-muted">{{ t('runs.startedAt') }}</span>
            <span class="eb-mono">{{ formatDateTime(run.startedAt) }}</span>
          </div>
          <div v-if="run.finishedAt">
            <span class="eb-muted">{{ t('runs.finishedAt') }}</span>
            <span class="eb-mono">{{ formatDateTime(run.finishedAt) }}</span>
          </div>
          <div v-if="run.startedAt">
            <span class="eb-muted">{{ t('runs.duration') }}</span>
            <span class="eb-mono">{{ runDuration(run, t, now) }}</span>
          </div>
          <div>
            <span class="eb-muted">{{ t('runs.trigger.' + run.trigger) }}</span>
          </div>
          <div v-if="run.planId">
            <span class="eb-muted">{{ t('runs.plan') }}</span>
            <RouterLink :to="{ name: 'plan', params: { id: run.planId } }" class="eb-link">{{
              names.plan ?? t('runs.deletedPlan')
            }}</RouterLink>
          </div>
          <div v-if="run.snapshotId">
            <span class="eb-muted">{{ t('runs.snapshot') }}</span>
            <span class="eb-mono" :title="run.snapshotId">{{ run.snapshotId.slice(0, 8) }}</span>
          </div>
        </div>

        <NAlert
          v-if="run.error && !active"
          type="error"
          :title="t(`run.status.${run.status}`)"
          data-test="run-error"
        >
          <pre class="message">{{ run.error }}</pre>
        </NAlert>

        <!-- 进度 -->
        <section
          v-if="run.status === 'running' && ['backup', 'restore', 'scrub'].includes(run.kind)"
          class="eb-card block"
          data-test="progress"
        >
          <h2 class="card-title">{{ t('runs.progress') }}</h2>
          <NProgress type="line" :percentage="percent" :show-indicator="true" processing />
          <div v-if="prog" class="prog-stats">
            <span class="eb-mono">{{
              t('runs.processed', {
                done: formatBytes(prog.bytesDone ?? 0),
                total: formatBytes(prog.totalBytes ?? 0),
              })
            }}</span>
            <span class="eb-mono">{{
              t('runs.files', { done: prog.filesDone ?? 0, total: prog.totalFiles ?? 0 })
            }}</span>
            <span v-if="prog.secondsRemaining" class="eb-muted">{{
              t('runs.eta', { t: formatDuration(prog.secondsRemaining * 1000, t) })
            }}</span>
          </div>
          <div v-if="prog?.currentFiles?.length" class="current-files">
            <span class="eb-muted">{{ t('runs.current') }}</span>
            <span v-for="f in prog.currentFiles" :key="f" class="eb-mono file" :title="f">{{ f }}</span>
          </div>
        </section>

        <!-- 统计 -->
        <section v-if="summary.backup && run.kind !== 'scrub'" class="eb-card block" data-test="stats">
          <h2 class="card-title">{{ t('runs.stats') }}</h2>
          <div class="stats">
            <div>
              <span class="eb-muted">{{ t('runs.filesNew') }}</span><b class="eb-mono">{{
                summary.backup.files_new
              }}</b>
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.filesChanged') }}</span><b class="eb-mono">{{
                summary.backup.files_changed
              }}</b>
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.filesUnmodified') }}</span><b class="eb-mono">{{
                summary.backup.files_unmodified
              }}</b>
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.dataAdded') }}</span><b
                class="eb-mono"
                data-test="data-added"
                >{{ formatBytes(summary.backup.data_added) }}</b
              >
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.dataAddedPacked') }}</span><b class="eb-mono">{{
                formatBytes(summary.backup.data_added_packed)
              }}</b>
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.totalProcessed') }}</span><b class="eb-mono">{{
                formatBytes(summary.backup.total_bytes_processed)
              }}</b>
            </div>
          </div>
          <NAlert v-if="summary.fileErrors" type="warning" :show-icon="false">
            {{ t('runs.fileErrors', { n: summary.fileErrors }) }}
            <pre class="message">{{ (summary.errors ?? []).join('\n') }}</pre>
          </NAlert>
          <div v-if="summary.removed" class="eb-muted note">
            {{ t('runs.removed', { n: summary.removed }) }}
          </div>
          <NAlert v-if="summary.forgetError" type="warning" :show-icon="false">{{
            t('runs.forgetError', { message: summary.forgetError })
          }}</NAlert>
        </section>

        <!-- 源文件检查的汇总（docs/05 §14.5） -->
        <section v-if="run.kind === 'scrub' && summary.backup" class="eb-card block" data-test="scrub-stats">
          <h2 class="card-title">{{ t('runs.stats') }}</h2>
          <div class="stats">
            <div>
              <span class="eb-muted">{{ t('runs.scrubFiles') }}</span><b class="eb-mono">{{
                summary.backup.total_files_processed
              }}</b>
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.scrubRead') }}</span><b class="eb-mono">{{
                formatBytes(summary.backup.total_bytes_processed)
              }}</b>
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.scrubSuspects') }}</span><b
                class="eb-mono"
                data-test="suspect-count"
                >{{ summary.suspectCount ?? 0 }}</b
              >
            </div>
            <div>
              <span class="eb-muted">{{ t('runs.scrubChanged') }}</span><b class="eb-mono">{{
                summary.changed ?? 0
              }}</b>
            </div>
            <div v-if="summary.ignored">
              <span class="eb-muted">{{ t('runs.scrubIgnored') }}</span><b class="eb-mono">{{
                summary.ignored
              }}</b>
            </div>
            <div v-if="summary.baselineId" class="wide">
              <span class="eb-muted">{{ t('runs.snapshot') }}</span><b class="eb-mono">{{
                t('plans.scrub.baseline', {
                  time: summary.baselineTime ? formatDateTime(summary.baselineTime) : '',
                  id: summary.baselineId.slice(0, 8),
                })
              }}</b>
            </div>
          </div>
          <NAlert v-if="summary.suspects?.length" type="warning" :show-icon="false">
            {{ t('plans.scrub.suspectsHelp') }}
            <pre class="message">{{ summary.suspects.map((f) => f.path).join('\n') }}</pre>
            <RouterLink
              v-if="run.planId"
              class="eb-link"
              :to="{ name: 'plan', params: { id: run.planId } }"
              >{{ t('overview.handle') }}</RouterLink
            >
          </NAlert>
          <NAlert v-if="summary.fileErrors" type="warning" :show-icon="false">
            {{ t('plans.scrub.unreadable', { n: summary.fileErrors }) }}
            <pre class="message">{{ (summary.errors ?? []).join('\n') }}</pre>
          </NAlert>
          <NAlert v-if="summary.cleanupError" type="warning" :show-icon="false">{{
            t('runs.scrubCleanup', { message: summary.cleanupError })
          }}</NAlert>
        </section>

        <!-- 恢复、清理、校验的汇总 -->
        <section
          v-if="run.kind === 'restore' && summary.target && summary.mode !== 'replace'"
          class="eb-card block"
          data-test="restore-stats"
        >
          <h2 class="card-title">{{ t('runs.stats') }}</h2>
          <div class="stats">
            <div class="wide">
              <span class="eb-muted">{{ t('runs.restoreTarget') }}</span><b class="eb-mono path">{{
                summary.target
              }}</b>
            </div>
            <template v-if="summary.restore">
              <div>
                <span class="eb-muted">{{ t('runs.restoredFiles') }}</span><b class="eb-mono">{{
                  summary.restore.files_restored
                }}</b>
              </div>
              <div>
                <span class="eb-muted">{{ t('runs.skippedFiles') }}</span><b class="eb-mono">{{
                  summary.restore.files_skipped
                }}</b>
              </div>
              <div>
                <span class="eb-muted">{{ t('runs.restoredBytes') }}</span><b class="eb-mono">{{
                  formatBytes(summary.restore.bytes_restored)
                }}</b>
              </div>
            </template>
          </div>
        </section>
        <RestoredFiles v-if="run.kind === 'restore'" :run="run" />
        <section v-if="run.kind === 'prune' && summary.prune" class="eb-card block" data-test="prune-stats">
          <h2 class="card-title">{{ t('runs.stats') }}</h2>
          <div class="stats">
            <div>
              <span class="eb-muted">{{ t('runs.reclaimed') }}</span><b class="eb-mono">{{
                formatBytes(summary.prune.bytes.remove_total)
              }}</b>
            </div>
            <div v-if="summary.sizeBefore">
              <span class="eb-muted">{{ t('runs.sizeBefore') }}</span><b class="eb-mono">{{
                formatBytes(summary.sizeBefore)
              }}</b>
            </div>
            <div v-if="summary.sizeAfter">
              <span class="eb-muted">{{ t('runs.sizeAfter') }}</span><b class="eb-mono">{{
                formatBytes(summary.sizeAfter)
              }}</b>
            </div>
          </div>
        </section>
        <section v-if="run.kind === 'check' && summary.check" class="eb-card block" data-test="check-stats">
          <h2 class="card-title">{{ t('runs.stats') }}</h2>
          <div class="stats">
            <div>
              <span class="eb-muted">{{ t('runs.checkErrors') }}</span><b class="eb-mono">{{
                summary.check.num_errors
              }}</b>
            </div>
          </div>
        </section>

        <!-- 同一次运行的其他目标 -->
        <section v-if="group.length > 1" class="eb-card block">
          <h2 class="card-title">{{ t('runs.group') }}</h2>
          <RouterLink
            v-for="g in group"
            :key="g.id"
            :to="{ name: 'run', params: { id: g.id } }"
            class="group-row"
            :class="{ current: g.id === run.id }"
          >
            <span class="eb-spill" :class="spillClass(g.status)"
              ><span class="eb-dot" :class="dotClass(g.status)" />{{ t(`run.status.${g.status}`) }}</span
            >
            <span>{{
              g.repositoryId ? (names.repos[g.repositoryId] ?? t('runs.deletedRepository')) : ''
            }}</span>
          </RouterLink>
        </section>

        <!-- 日志 -->
        <section class="eb-card block">
          <div class="log-head">
            <h2 class="card-title">{{ t('runs.log') }}</h2>
            <span class="eb-grow" />
            <NCheckbox v-if="active" v-model:checked="follow" size="small">{{
              t('runs.followLog')
            }}</NCheckbox>
          </div>
          <pre ref="logEl" class="log eb-mono" data-test="run-log">{{ log || t('runs.logEmpty') }}</pre>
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
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}
.head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
}
.title {
  margin: 0;
  font-size: var(--eb-fs-title);
  line-height: var(--eb-lh-title);
  font-weight: 600;
  letter-spacing: -0.3px;
}
.meta {
  display: flex;
  flex-wrap: wrap;
  gap: 10px 28px;
  padding: 14px 16px;
  font-size: 13px;
}
.meta > div {
  display: flex;
  gap: 8px;
}
.block {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px;
}
.card-title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
}
.prog-stats {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 24px;
  font-size: 13px;
}
.current-files {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: 12px;
  min-width: 0;
}
.file {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.stats {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(160px, 1fr));
  gap: 12px;
}
.stats > div {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: 12px;
}
.stats .wide {
  grid-column: 1 / -1;
}
.stats .path {
  font-size: 14px;
  word-break: break-all;
}
.stats b {
  font-size: 18px;
  font-weight: 600;
}
.note {
  font-size: 13px;
}
.message {
  margin: 6px 0 0;
  font-family: var(--eb-mono);
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}
.group-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 6px 8px;
  font-size: 13px;
  color: var(--eb-text);
  text-decoration: none;
  border-radius: var(--eb-r-sm);
}
.group-row:hover,
.group-row.current {
  background: var(--eb-surface-subtle);
}
.log-head {
  display: flex;
  align-items: center;
}
.log {
  max-height: 480px;
  min-height: 120px;
  margin: 0;
  padding: 12px;
  overflow: auto;
  font-size: 12px;
  line-height: 18px;
  white-space: pre-wrap;
  word-break: break-all;
  background: var(--eb-field);
  border-radius: var(--eb-r-md);
}
@media (max-width: 599px) {
  .title {
    font-size: 16px;
  }
}
</style>
