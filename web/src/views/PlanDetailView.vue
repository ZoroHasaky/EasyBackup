<script setup lang="ts">
import { NAlert, NButton, NSpin, NSwitch, useDialog, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PageHeader from '@/components/PageHeader.vue'
import PlanDialog from '@/components/PlanDialog.vue'
import DownloadDialog from '@/components/DownloadDialog.vue'
import RestoreDialog from '@/components/RestoreDialog.vue'
import ScrubCard from '@/components/ScrubCard.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { useLiveStore } from '@/stores/live'
import { formatBytes, formatDateTime } from '@/utils/format'
import { dotClass, groupStatus, runDuration, spillClass } from '@/utils/runs'
import { describeCron, describeRetention } from '@/utils/schedule'

type Plan = components['schemas']['Plan']
type Repository = components['schemas']['Repository']
type Snapshot = components['schemas']['Snapshot']
type Run = components['schemas']['Run']

// 任务详情（docs/04 §2.6）：标题栏（返回、名称、上次运行的状态、启用开关；编辑、立即运行）；
// 左边是概要、源文件检查（docs/05 §14.5）和最近运行，右边是版本：这个任务的快照，目标多于一个时用分段控件切换目标。
const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const message = useMessage()
const dialogs = useDialog()
const live = useLiveStore()

const id = computed(() => String(route.params.id))
const plan = ref<Plan>()
const repositories = ref<Repository[]>([])
const snapshots = ref<Snapshot[]>([])
const runs = ref<Run[]>([])
const sourceRoot = ref('/sources')
const loading = ref(true)
const loadError = ref('')
const target = ref('')
const shown = ref(20)
const dialog = ref(false)
const busy = ref<string>()
const restoring = ref<Snapshot>()
const downloading = ref<Snapshot>()

const channelNames = ref<Record<string, string>>({})
// 通知：渠道名和事件；已删除的渠道不列出
const notifySummary = computed(() => {
  const n = plan.value?.notify
  const chans = (n?.channels ?? []).map((c) => channelNames.value[c]).filter(Boolean)
  if (!n?.events || chans.length === 0 || n.events.length === 0) return t('plans.notifyNone')
  return t('plans.notifySummary', {
    channels: chans.join('、'),
    events: n.events.map((e) => t(`planDialog.events.${e}`)).join('、'),
  })
})

async function load() {
  loadError.value = ''
  try {
    const [p, r, s, rs, ch] = await Promise.all([
      api.GET('/plans/{id}', { params: { path: { id: id.value } } }),
      api.GET('/repositories'),
      api.GET('/plans/{id}/snapshots', { params: { path: { id: id.value } } }),
      api.GET('/runs', { params: { query: { planId: id.value, limit: 40 } } }),
      api.GET('/notify/channels'),
    ])
    if (p.error || !p.data) throw toApiError(p.error)
    plan.value = p.data
    repositories.value = r.data ?? []
    snapshots.value = s.data ?? []
    runs.value = rs.data ?? []
    channelNames.value = Object.fromEntries((ch.data ?? []).map((c) => [c.id, c.name]))
    if (!p.data.targets.some((x) => x.repositoryId === target.value))
      target.value = p.data.targets[0]?.repositoryId ?? ''
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}
onMounted(async () => {
  await load()
  const { data } = await api.GET('/fs', { params: { query: { root: 'sources' } } })
  if (data) sourceRoot.value = data.root
})
watch(id, () => {
  loading.value = true
  void load()
})

let timer: ReturnType<typeof setTimeout> | undefined
const reload = () => {
  clearTimeout(timer)
  timer = setTimeout(() => void load(), 250)
}
const offEvents = live.on((e) => {
  if (e.type === 'run.updated' && e.data.planId === id.value) reload()
  if (e.type === 'repository.updated' && plan.value?.targets.some((x) => x.repositoryId === e.data.id))
    reload()
})
const offReconnect = live.onReconnect(reload)
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
  clearTimeout(timer)
})

const targetOptions = computed(() =>
  (plan.value?.targets ?? []).map((x) => ({
    value: x.repositoryId,
    label: x.repositoryName,
    test: `tab-${x.repositoryId}`,
  })),
)
const targetName = computed(
  () => plan.value?.targets.find((x) => x.repositoryId === target.value)?.repositoryName ?? '',
)
const versions = computed(() => snapshots.value.filter((s) => s.repositoryId === target.value))
const active = computed(() => ['queued', 'running'].includes(plan.value?.lastRun?.status ?? ''))

// 最近运行：同一次运行的各目标合成一行
const recent = computed(() => {
  const groups = new Map<string, Run[]>()
  for (const r of runs.value) {
    const key = r.groupId ?? r.id
    groups.set(key, [...(groups.get(key) ?? []), r])
  }
  return [...groups.values()].slice(0, 8).map((rs) => {
    const first = rs[rs.length - 1]!
    const startedAt = rs
      .map((r) => r.startedAt)
      .filter(Boolean)
      .sort()[0]
    const finished = rs.every((r) => r.finishedAt)
    const finishedAt = finished
      ? rs
          .map((r) => r.finishedAt!)
          .sort()
          .at(-1)
      : undefined
    return {
      id: first.id,
      status: groupStatus(rs.map((r) => r.status)),
      queuedAt: first.queuedAt,
      startedAt,
      finishedAt,
    }
  })
})

const repoType = (rid: string) => repositories.value.find((r) => r.id === rid)?.storageType

async function run() {
  const { error } = await api.POST('/plans/{id}/run', { params: { path: { id: id.value } } })
  if (error) message.error(errorMessage(toApiError(error), t, te))
  else message.info(t('plans.queued'))
  await load()
}
async function stop() {
  const { error } = await api.POST('/plans/{id}/cancel', { params: { path: { id: id.value } } })
  if (error) message.error(errorMessage(toApiError(error), t, te))
  else message.info(t('plans.cancelRequested'))
}
async function setEnabled(enabled: boolean) {
  const { data, error } = await api.PUT('/plans/{id}/enabled', {
    params: { path: { id: id.value } },
    body: { enabled },
  })
  if (error || !data) message.error(errorMessage(toApiError(error), t, te))
  else plan.value = data
}

async function togglePin(s: Snapshot) {
  busy.value = s.id
  const path = { id: s.repositoryId, sid: s.id }
  const { data, error } = s.pinned
    ? await api.POST('/repositories/{id}/snapshots/{sid}/unpin', { params: { path } })
    : await api.POST('/repositories/{id}/snapshots/{sid}/pin', { params: { path } })
  busy.value = undefined
  if (error || !data) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  message.success(t(data.pinned ? 'snapshot.pinDone' : 'snapshot.unpinDone', { id: data.shortId }))
  await load()
}

function confirmDelete(s: Snapshot) {
  dialogs.warning({
    title: t('snapshot.deleteTitle'),
    content: t('snapshot.deleteConfirm', { time: formatDateTime(s.time), id: s.shortId }),
    positiveText: t('common.delete'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      busy.value = s.id
      const { error, response } = await api.DELETE('/repositories/{id}/snapshots/{sid}', {
        params: { path: { id: s.repositoryId, sid: s.id } },
      })
      busy.value = undefined
      if (error || !response.ok) {
        message.error(errorMessage(toApiError(error), t, te))
        return
      }
      message.success(t('snapshot.deleted'))
      await load()
    },
  })
}

function lastLabel(p: Plan): string {
  const r = p.lastRun
  if (!r) return t('plans.never')
  return t('plans.lastRun', {
    status: t(`run.status.${r.status}`),
    at: formatDateTime(r.finishedAt ?? r.queuedAt),
  })
}
</script>

<template>
  <PageHeader :title="plan?.name ?? t('nav.plans')" mobile-only />
  <div class="eb-body">
    <div class="page">
      <div v-if="loading" class="center"><NSpin /></div>
      <NAlert v-else-if="loadError" type="error" data-test="load-error">
        {{ loadError }}
        <NButton text type="primary" @click="router.push({ name: 'plans' })">{{ t('nav.plans') }}</NButton>
      </NAlert>
      <template v-else-if="plan">
        <div class="head">
          <RoundIconButton
            icon="arrow_back"
            :label="t('common.back')"
            variant="plain"
            @click="router.push({ name: 'plans' })"
          />
          <h1 class="title" data-test="plan-title">{{ plan.name }}</h1>
          <span
            v-if="plan.lastRun"
            class="eb-spill"
            :class="spillClass(plan.lastRun.status)"
            data-test="plan-status"
          >
            <span class="eb-dot" :class="dotClass(plan.lastRun.status)" />{{ lastLabel(plan) }}
          </span>
          <label class="enabled">
            <NSwitch :value="plan.enabled" data-test="plan-enabled" @update:value="setEnabled" />
            <span class="eb-muted">{{ plan.enabled ? t('plans.enabledOn') : t('plans.enabledOff') }}</span>
          </label>
          <span class="eb-grow" />
          <NButton data-test="edit" @click="dialog = true">
            <template #icon><AppIcon name="edit" :size="18" /></template>
            {{ t('plans.edit') }}
          </NButton>
          <NButton v-if="active" type="error" secondary data-test="stop" @click="stop">
            <template #icon><AppIcon name="stop" :size="18" /></template>
            {{ t('plans.stop') }}
          </NButton>
          <NButton v-else type="primary" data-test="run" @click="run">
            <template #icon><AppIcon name="play_arrow" :size="18" /></template>
            {{ t('plans.runNow') }}
          </NButton>
        </div>

        <div class="grid">
          <div class="side">
            <section class="eb-card">
              <h2 class="card-title">{{ t('plans.summary') }}</h2>
              <dl class="kv">
                <dt>{{ t('plans.sources') }}</dt>
                <dd class="eb-mono">
                  <div v-for="s in plan.sources" :key="s">{{ sourceRoot }}/{{ s }}</div>
                </dd>
                <template v-if="plan.excludes.length">
                  <dt>{{ t('plans.excludes') }}</dt>
                  <dd class="eb-mono">
                    <div v-for="x in plan.excludes" :key="x">{{ x }}</div>
                  </dd>
                </template>
                <dt>{{ t('plans.targets') }}</dt>
                <dd class="pills">
                  <RouterLink
                    v-for="tg in plan.targets"
                    :key="tg.repositoryId"
                    class="eb-pill"
                    :to="{ name: 'repositories' }"
                  >
                    <AppIcon :name="repoType(tg.repositoryId) === 's3' ? 'cloud' : 'folder'" :size="16" />
                    {{ tg.repositoryName }}
                  </RouterLink>
                </dd>
                <dt>{{ t('plans.schedule') }}</dt>
                <dd>
                  <div>{{ describeCron(plan.cron, t) }}</div>
                  <div v-if="plan.nextRunAt" class="eb-muted sub">
                    {{ t('plans.next', { at: formatDateTime(plan.nextRunAt) }) }}
                  </div>
                  <div v-else-if="plan.cron && !plan.enabled" class="eb-muted sub">
                    {{ t('plans.disabled') }}
                  </div>
                </dd>
                <dt>{{ t('plans.retention') }}</dt>
                <dd>{{ describeRetention(plan.retention, t) }}</dd>
                <dt>{{ t('plans.notify') }}</dt>
                <dd data-test="notify-summary">{{ notifySummary }}</dd>
                <template
                  v-if="plan.options.excludeCaches || plan.options.oneFileSystem || plan.options.ignoreInode"
                >
                  <dt>{{ t('plans.options') }}</dt>
                  <dd>
                    <div v-if="plan.options.excludeCaches">{{ t('planDialog.excludeCaches') }}</div>
                    <div v-if="plan.options.oneFileSystem">{{ t('planDialog.oneFileSystem') }}</div>
                    <div v-if="plan.options.ignoreInode">{{ t('planDialog.ignoreInode') }}</div>
                  </dd>
                </template>
              </dl>
            </section>

            <ScrubCard :plan="plan" @changed="load" />

            <section class="eb-card">
              <div class="card-head">
                <h2 class="card-title">{{ t('plans.recentRuns') }}</h2>
                <span class="eb-grow" />
                <RouterLink class="eb-link" :to="{ name: 'runs', query: { planId: plan.id } }">{{
                  t('plans.viewAll')
                }}</RouterLink>
              </div>
              <div v-if="recent.length === 0" class="eb-muted none">{{ t('plans.noRuns') }}</div>
              <RouterLink
                v-for="r in recent"
                :key="r.id"
                class="run-row"
                :to="{ name: 'run', params: { id: r.id } }"
                data-test="recent-run"
              >
                <span class="eb-spill" :class="spillClass(r.status)">
                  <span class="eb-dot" :class="dotClass(r.status)" />{{ t(`run.status.${r.status}`) }}
                </span>
                <span class="eb-mono">{{ formatDateTime(r.startedAt ?? r.queuedAt) }}</span>
                <span class="eb-grow" />
                <span class="eb-muted eb-mono">{{ runDuration(r, t) }}</span>
              </RouterLink>
            </section>
          </div>

          <section class="eb-card versions">
            <div class="card-head">
              <h2 class="card-title">{{ t('plans.versions') }}</h2>
              <span class="eb-muted">{{
                t('plans.versionsOn', { repo: targetName, n: versions.length })
              }}</span>
              <span class="eb-grow" />
              <SegmentedControl v-if="targetOptions.length > 1" v-model="target" :options="targetOptions" />
            </div>
            <div v-if="versions.length === 0" class="eb-muted none" data-test="no-versions">
              {{ t('plans.noVersions') }}
            </div>
            <template v-else>
              <div class="vr th">
                <span>{{ t('snapshot.time') }}</span>
                <span>{{ t('snapshot.id') }}</span>
                <span>{{ t('snapshot.files') }}</span>
                <span>{{ t('snapshot.added') }}</span>
                <span />
                <span />
              </div>
              <div
                v-for="s in versions.slice(0, shown)"
                :key="s.id"
                class="vr"
                :data-test="`snapshot-${s.shortId}`"
              >
                <span class="eb-mono strong">{{ formatDateTime(s.time) }}</span>
                <span class="eb-mono eb-muted" :title="s.id">{{ s.shortId }}</span>
                <span>
                  <template v-if="s.summary">{{
                    t('snapshot.filesSummary', { new: s.summary.filesNew, changed: s.summary.filesChanged })
                  }}</template>
                  <span v-else class="eb-muted">—</span>
                </span>
                <span class="eb-mono">{{ s.summary ? `+${formatBytes(s.summary.dataAdded)}` : '' }}</span>
                <span>
                  <span v-if="s.pinned" class="eb-spill run" data-test="pinned"
                    ><AppIcon name="lock" :size="14" />{{ t('snapshot.pinned') }}</span
                  >
                </span>
                <span class="ops">
                  <RoundIconButton
                    icon="restore"
                    :label="t('snapshot.restore')"
                    variant="plain"
                    :size="32"
                    :icon-size="16"
                    :data-test="`restore-${s.shortId}`"
                    @click="restoring = s"
                  />
                  <RoundIconButton
                    icon="download"
                    :label="t('snapshot.download')"
                    variant="plain"
                    :size="32"
                    :icon-size="16"
                    :data-test="`download-${s.shortId}`"
                    @click="downloading = s"
                  />
                  <RoundIconButton
                    :icon="s.pinned ? 'lock_open' : 'lock'"
                    :label="s.pinned ? t('snapshot.unpin') : t('snapshot.pin')"
                    variant="plain"
                    :size="32"
                    :icon-size="16"
                    :disabled="!!busy"
                    :data-test="`pin-${s.shortId}`"
                    @click="togglePin(s)"
                  />
                  <RoundIconButton
                    icon="delete"
                    :label="t('common.delete')"
                    variant="plain"
                    :size="32"
                    :icon-size="16"
                    :disabled="!!busy"
                    :data-test="`delete-${s.shortId}`"
                    @click="confirmDelete(s)"
                  />
                </span>
              </div>
              <div v-if="versions.length > shown" class="more">
                <NButton text type="primary" @click="shown += 20">{{ t('snapshot.loadMore') }}</NButton>
              </div>
            </template>
          </section>
        </div>
      </template>
    </div>
  </div>
  <RestoreDialog :snapshot="restoring" @close="restoring = undefined" />
  <DownloadDialog :snapshot="downloading" @close="downloading = undefined" />
  <PlanDialog
    v-if="plan"
    v-model:show="dialog"
    :plan="plan"
    :repositories="repositories"
    @saved="load"
    @add-repository="router.push({ name: 'repositories' })"
  />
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
.enabled {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}
.grid {
  display: grid;
  grid-template-columns: minmax(300px, 420px) minmax(0, 1fr);
  gap: var(--eb-s4);
  align-items: start;
}
.side {
  display: flex;
  flex-direction: column;
  gap: var(--eb-s4);
}
.card-head {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 56px;
  padding: 8px 16px;
  border-bottom: 1px solid var(--eb-line);
}
.card-title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
}
section > .card-title {
  padding: 16px;
  border-bottom: 1px solid var(--eb-line);
}
.kv {
  display: grid;
  grid-template-columns: 72px minmax(0, 1fr);
  gap: 12px 14px;
  margin: 0;
  padding: 16px;
  font-size: 13px;
}
.kv dt {
  color: var(--eb-muted);
}
.kv dd {
  margin: 0;
  word-break: break-all;
}
.pills {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.sub {
  font-size: 12px;
}
.none {
  padding: 24px 16px;
  font-size: 13px;
}
.run-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 16px;
  font-size: 13px;
  color: var(--eb-text);
  text-decoration: none;
  border-top: 1px solid var(--eb-line);
}
.run-row:hover {
  background: var(--eb-surface-subtle);
}
.versions {
  overflow-x: auto;
}
.vr {
  display: grid;
  grid-template-columns: 150px 90px minmax(130px, 1fr) 100px 100px 112px;
  align-items: center;
  gap: 12px;
  min-width: 720px;
  min-height: 52px;
  padding: 6px 16px;
  font-size: 13px;
  border-top: 1px solid var(--eb-line);
}
.vr.th {
  min-height: 40px;
  border-top: 0;
  font-size: var(--eb-fs-caption);
  font-weight: 600;
  color: var(--eb-muted);
  background: var(--eb-surface-subtle);
}
.vr:not(.th):hover {
  background: var(--eb-surface-subtle);
}
.strong {
  font-weight: 600;
}
.ops {
  display: flex;
  justify-content: flex-end;
  gap: 4px;
}
.more {
  display: flex;
  justify-content: center;
  padding: 12px;
  border-top: 1px solid var(--eb-line);
}
@media (max-width: 1023px) {
  .grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
@media (max-width: 599px) {
  .title {
    display: none;
  }
}
</style>
