<script setup lang="ts">
import {
  NAlert,
  NButton,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NSpin,
  useDialog,
  useMessage,
} from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import ManageShell from '@/components/ManageShell.vue'
import DownloadDialog from '@/components/DownloadDialog.vue'
import RestoreDialog from '@/components/RestoreDialog.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import { useLiveStore } from '@/stores/live'
import { formatBytes, formatDateTime } from '@/utils/format'
import { dotClass, spillClass } from '@/utils/runs'

type Repository = components['schemas']['Repository']
type Snapshot = components['schemas']['Snapshot']
type Run = components['schemas']['Run']

// 仓库详情（docs/04 §2.8）：概要；全部快照，包括不属于任何任务的；维护（清理和校验的计划、上次结果、
// 立即运行、解锁）；选项（限速、连接数、包大小）。
const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const message = useMessage()
const dialogs = useDialog()
const live = useLiveStore()

const id = computed(() => String(route.params.id))
const repo = ref<Repository>()
const snapshots = ref<Snapshot[]>([])
const planNames = ref<Record<string, string>>({})
const lastRuns = ref<Record<string, Run>>({})
const loading = ref(true)
const loadError = ref('')
const shown = ref(30)
const restoring = ref<Snapshot>()
const downloading = ref<Snapshot>()
const busy = ref<string>()
const saving = ref(false)
const form = reactive({
  name: '',
  pruneCron: '',
  checkCron: '',
  checkReadPercent: 0,
  limitUploadKiB: 0,
  limitDownloadKiB: 0,
  connections: 0,
  packSizeMiB: 0,
})

function fillForm(r: Repository) {
  Object.assign(form, {
    name: r.name,
    pruneCron: r.pruneCron,
    checkCron: r.checkCron,
    checkReadPercent: r.checkReadPercent,
    limitUploadKiB: r.options.limitUploadKiB ?? 0,
    limitDownloadKiB: r.options.limitDownloadKiB ?? 0,
    connections: r.options.connections ?? 0,
    packSizeMiB: r.options.packSizeMiB ?? 0,
  })
}

async function load(refill = true) {
  loadError.value = ''
  try {
    const [r, s, p, prune, check] = await Promise.all([
      api.GET('/repositories/{id}', { params: { path: { id: id.value } } }),
      api.GET('/repositories/{id}/snapshots', { params: { path: { id: id.value } } }),
      api.GET('/plans'),
      api.GET('/runs', { params: { query: { repositoryId: id.value, kind: 'prune', limit: 1 } } }),
      api.GET('/runs', { params: { query: { repositoryId: id.value, kind: 'check', limit: 1 } } }),
    ])
    if (r.error || !r.data) throw toApiError(r.error)
    repo.value = r.data
    if (refill) fillForm(r.data)
    snapshots.value = s.data ?? []
    planNames.value = Object.fromEntries((p.data ?? []).map((x) => [x.id, x.name]))
    const last: Record<string, Run> = {}
    if (prune.data?.[0]) last.prune = prune.data[0]
    if (check.data?.[0]) last.check = check.data[0]
    lastRuns.value = last
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}
onMounted(() => load())
watch(id, () => {
  loading.value = true
  void load()
})

let timer: ReturnType<typeof setTimeout> | undefined
const reload = () => {
  clearTimeout(timer)
  timer = setTimeout(() => void load(false), 250)
}
const offEvents = live.on((e) => {
  if (e.type === 'repository.updated' && e.data.id === id.value) reload()
  if (e.type === 'run.updated' && e.data.repositoryId === id.value) {
    if (e.data.kind === 'prune' || e.data.kind === 'check')
      lastRuns.value = { ...lastRuns.value, [e.data.kind]: e.data }
    if (!['queued', 'running'].includes(e.data.status)) reload()
  }
})
const offReconnect = live.onReconnect(reload)
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
  clearTimeout(timer)
})

const active = (kind: string) => ['queued', 'running'].includes(lastRuns.value[kind]?.status ?? '')

async function startMaintenance(kind: 'prune' | 'check') {
  const { data, error } =
    kind === 'prune'
      ? await api.POST('/repositories/{id}/prune', { params: { path: { id: id.value } } })
      : await api.POST('/repositories/{id}/check', { params: { path: { id: id.value } } })
  if (error || !data) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  lastRuns.value = { ...lastRuns.value, [kind]: data }
  message.info(t(kind === 'prune' ? 'repositories.pruneQueued' : 'repositories.checkQueued'))
}

function unlock() {
  dialogs.warning({
    title: t('repositories.unlockConfirmTitle'),
    content: t('repositories.unlockConfirm'),
    positiveText: t('repositories.unlock'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { error, response } = await api.POST('/repositories/{id}/unlock', {
        params: { path: { id: id.value } },
      })
      if (error || !response.ok) message.error(errorMessage(toApiError(error), t, te))
      else message.success(t('repositories.unlocked'))
    },
  })
}

async function save() {
  saving.value = true
  const opt = (n: number | null) => (n && n > 0 ? n : undefined)
  const { data, error } = await api.PUT('/repositories/{id}', {
    params: { path: { id: id.value } },
    body: {
      name: form.name.trim(),
      pruneCron: form.pruneCron.trim(),
      checkCron: form.checkCron.trim(),
      checkReadPercent: form.checkReadPercent || 0,
      options: {
        limitUploadKiB: opt(form.limitUploadKiB),
        limitDownloadKiB: opt(form.limitDownloadKiB),
        connections: opt(form.connections),
        packSizeMiB: opt(form.packSizeMiB),
      },
    },
  })
  saving.value = false
  if (error || !data) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  repo.value = data
  fillForm(data)
  message.success(t('repositories.detail.saved'))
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
  await load(false)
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
      await load(false)
    },
  })
}

function checkLabel(r: Repository): string {
  if (!r.lastCheckAt) return t('repositories.checkNever')
  const at = formatDateTime(r.lastCheckAt)
  return r.lastCheckStatus === 'failed'
    ? t('repositories.checkFailed', { at })
    : t('repositories.checkOk', { at })
}
const planLabel = (s: Snapshot) =>
  s.planId ? (planNames.value[s.planId] ?? t('runs.deletedPlan')) : t('repositories.detail.noPlan')
</script>

<template>
  <ManageShell :title="repo?.name ?? t('nav.repositories')" :subtitle="repo?.url">
    <template #actions>
      <NButton @click="router.push({ name: 'repositories' })">
        <template #icon><AppIcon name="arrow_back" :size="18" /></template>
        {{ t('nav.repositories') }}
      </NButton>
    </template>

    <div v-if="loading" class="center"><NSpin /></div>
    <NAlert v-else-if="loadError" type="error" data-test="load-error">{{ loadError }}</NAlert>
    <template v-else-if="repo">
      <NAlert v-if="repo.lastCheckStatus === 'failed'" type="error" data-test="check-failed">
        {{ t('repositories.checkFailedAlert', { name: repo.name }) }}
        <RouterLink class="eb-link" :to="{ name: 'runs', query: { repositoryId: repo.id, kind: 'check' } }">{{
          t('repositories.viewRuns')
        }}</RouterLink>
      </NAlert>

      <!-- 概要 -->
      <section class="eb-card">
        <h2 class="card-title">{{ t('repositories.detail.summary') }}</h2>
        <dl class="kv">
          <dt>{{ t('repositories.detail.url') }}</dt>
          <dd class="eb-mono">{{ repo.url }}</dd>
          <dt>{{ t('repositories.detail.storage') }}</dt>
          <dd>
            <RouterLink class="eb-link" :to="{ name: 'storages' }">{{ repo.storageName }}</RouterLink>
          </dd>
          <template v-if="repo.resticId">
            <dt>{{ t('repositories.detail.resticId') }}</dt>
            <dd class="eb-mono eb-muted">{{ repo.resticId }}</dd>
          </template>
          <dt>{{ t('repositories.detail.size') }}</dt>
          <dd>
            <template v-if="repo.stats">
              <b class="eb-mono" data-test="repo-size">{{ formatBytes(repo.stats.totalSize) }}</b>
              <span class="eb-muted">
                · {{ t('repositories.detail.uncompressed') }}
                {{ formatBytes(repo.stats.totalUncompressedSize) }} ·
                {{ t('repositories.snapshots', { n: repo.stats.snapshotsCount }) }}
              </span>
              <div v-if="repo.statsAt" class="eb-muted sub">
                {{ t('repositories.detail.statsAt', { at: formatDateTime(repo.statsAt) }) }}
              </div>
            </template>
            <span v-else class="eb-muted">—</span>
          </dd>
          <dt>{{ t('nav.plans') }}</dt>
          <dd>{{ t('repositories.plansUsing', { n: repo.plans ?? 0 }) }}</dd>
        </dl>
      </section>

      <!-- 维护 -->
      <section class="eb-card" data-test="maintenance">
        <div class="card-head">
          <h2 class="card-title">{{ t('repositories.detail.maintenance') }}</h2>
          <span class="eb-grow" />
          <NButton
            size="small"
            :disabled="active('prune')"
            data-test="prune"
            @click="startMaintenance('prune')"
          >
            {{ t('repositories.prune') }}
          </NButton>
          <NButton
            size="small"
            :disabled="active('check')"
            data-test="check"
            @click="startMaintenance('check')"
          >
            {{ t('repositories.checkNow') }}
          </NButton>
          <NButton size="small" data-test="unlock" @click="unlock">{{ t('repositories.unlock') }}</NButton>
        </div>
        <div class="maint">
          <div v-for="k in ['prune', 'check'] as const" :key="k" class="maint-row">
            <span class="eb-muted">{{
              t(k === 'prune' ? 'repositories.prune' : 'repositories.checkNow')
            }}</span>
            <span class="col">
              <span v-if="k === 'check'" :data-test="`check-state`">
                <span
                  class="eb-dot"
                  :class="repo.lastCheckStatus === 'failed' ? 'failed' : repo.lastCheckAt ? 'success' : ''"
                />
                {{ checkLabel(repo) }}
              </span>
              <RouterLink
                v-if="lastRuns[k]"
                class="last"
                :to="{ name: 'run', params: { id: lastRuns[k]!.id } }"
                :data-test="`last-${k}`"
              >
                <span class="eb-spill" :class="spillClass(lastRuns[k]!.status)">
                  <span class="eb-dot" :class="dotClass(lastRuns[k]!.status)" />{{
                    t(`run.status.${lastRuns[k]!.status}`)
                  }}
                </span>
                <span class="eb-mono eb-muted">{{
                  formatDateTime(lastRuns[k]!.finishedAt ?? lastRuns[k]!.queuedAt)
                }}</span>
              </RouterLink>
              <span class="eb-muted sub">
                {{
                  (k === 'prune' ? repo.nextPruneAt : repo.nextCheckAt)
                    ? t('repositories.detail.nextAt', {
                        at: formatDateTime((k === 'prune' ? repo.nextPruneAt : repo.nextCheckAt)!),
                      })
                    : t('plans.noSchedule')
                }}
              </span>
            </span>
          </div>
        </div>
        <NForm :show-feedback="false" class="form" label-placement="left" label-width="120">
          <NFormItem :label="t('repositories.detail.pruneCron')">
            <NInput
              v-model:value="form.pruneCron"
              class="eb-mono cron"
              placeholder="0 3 * * 0"
              data-test="prune-cron"
            />
          </NFormItem>
          <NFormItem :label="t('repositories.detail.checkCron')">
            <NInput
              v-model:value="form.checkCron"
              class="eb-mono cron"
              placeholder="0 3 * * 6"
              data-test="check-cron"
            />
          </NFormItem>
          <NFormItem :label="t('repositories.detail.readPercent')">
            <NInputNumber
              v-model:value="form.checkReadPercent"
              :min="0"
              :max="100"
              class="num"
              data-test="read-percent"
            >
              <template #suffix>%</template>
            </NInputNumber>
          </NFormItem>
          <div class="eb-muted help">
            {{ t('repositories.detail.cronHelp') }}。{{ t('repositories.detail.readPercentHelp') }}
          </div>
        </NForm>
      </section>

      <!-- 选项 -->
      <section class="eb-card">
        <h2 class="card-title">{{ t('repositories.detail.options') }}</h2>
        <NForm :show-feedback="false" class="form" label-placement="left" label-width="120">
          <NFormItem :label="t('repositories.name')">
            <NInput v-model:value="form.name" :maxlength="64" class="name" />
          </NFormItem>
          <NFormItem :label="t('repositories.detail.limitUpload')">
            <NInputNumber
              v-model:value="form.limitUploadKiB"
              :min="0"
              :placeholder="t('repositories.detail.unlimited')"
              class="num"
            >
              <template #suffix>{{ t('repositories.detail.kibs') }}</template>
            </NInputNumber>
          </NFormItem>
          <NFormItem :label="t('repositories.detail.limitDownload')">
            <NInputNumber
              v-model:value="form.limitDownloadKiB"
              :min="0"
              :placeholder="t('repositories.detail.unlimited')"
              class="num"
            >
              <template #suffix>{{ t('repositories.detail.kibs') }}</template>
            </NInputNumber>
          </NFormItem>
          <NFormItem :label="t('repositories.detail.connections')">
            <NInputNumber
              v-model:value="form.connections"
              :min="0"
              :max="64"
              :placeholder="t('repositories.detail.default')"
              class="num"
            />
          </NFormItem>
          <NFormItem :label="t('repositories.detail.packSize')">
            <NInputNumber
              v-model:value="form.packSizeMiB"
              :min="0"
              :max="128"
              :placeholder="t('repositories.detail.default')"
              class="num"
            >
              <template #suffix>{{ t('repositories.detail.mib') }}</template>
            </NInputNumber>
          </NFormItem>
          <div class="eb-muted help">{{ t('repositories.detail.optionsHelp') }}</div>
          <div>
            <NButton type="primary" :loading="saving" data-test="save" @click="save">{{
              t('common.save')
            }}</NButton>
          </div>
        </NForm>
      </section>

      <!-- 全部快照 -->
      <section class="eb-card snaps">
        <div class="card-head">
          <h2 class="card-title">{{ t('repositories.detail.all') }}</h2>
          <span class="eb-muted sub">{{ t('repositories.detail.allHelp') }}</span>
        </div>
        <div v-if="snapshots.length === 0" class="eb-muted none">
          {{ t('repositories.detail.noSnapshots') }}
        </div>
        <template v-else>
          <div class="vr th">
            <span>{{ t('snapshot.time') }}</span>
            <span>{{ t('snapshot.id') }}</span>
            <span>{{ t('repositories.detail.plan') }}</span>
            <span>{{ t('snapshot.files') }}</span>
            <span>{{ t('snapshot.added') }}</span>
            <span />
          </div>
          <div
            v-for="s in snapshots.slice(0, shown)"
            :key="s.id"
            class="vr"
            :data-test="`snapshot-${s.shortId}`"
          >
            <span class="eb-mono strong">{{ formatDateTime(s.time) }}</span>
            <span class="eb-mono eb-muted" :title="s.id">{{ s.shortId }}</span>
            <span class="plan">
              <RouterLink
                v-if="s.planId && planNames[s.planId]"
                class="eb-link"
                :to="{ name: 'plan', params: { id: s.planId } }"
                >{{ planLabel(s) }}</RouterLink
              >
              <span v-else class="eb-muted">{{ planLabel(s) }}</span>
              <span v-if="s.pinned" class="eb-spill run"
                ><AppIcon name="lock" :size="14" />{{ t('snapshot.pinned') }}</span
              >
            </span>
            <span>
              <template v-if="s.summary">{{
                t('snapshot.filesSummary', { new: s.summary.filesNew, changed: s.summary.filesChanged })
              }}</template>
              <span v-else class="eb-muted">—</span>
            </span>
            <span class="eb-mono">{{ s.summary ? `+${formatBytes(s.summary.dataAdded)}` : '' }}</span>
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
          <div v-if="snapshots.length > shown" class="more">
            <NButton text type="primary" @click="shown += 30">{{ t('snapshot.loadMore') }}</NButton>
          </div>
        </template>
      </section>
    </template>
    <RestoreDialog :snapshot="restoring" @close="restoring = undefined" />
    <DownloadDialog :snapshot="downloading" @close="downloading = undefined" />
  </ManageShell>
</template>

<style scoped>
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}
.card-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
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
  grid-template-columns: 110px minmax(0, 1fr);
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
.sub {
  font-size: 12px;
}
.maint {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px 16px 0;
}
.maint-row {
  display: grid;
  grid-template-columns: 110px minmax(0, 1fr);
  gap: 14px;
  font-size: 13px;
}
.col {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 6px;
}
.last {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--eb-text);
  text-decoration: none;
}
.form {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 16px;
}
.cron {
  width: 220px;
}
.num {
  width: 200px;
}
.name {
  width: 320px;
}
.help {
  font-size: 12px;
  line-height: 18px;
}
.snaps {
  overflow-x: auto;
}
.none {
  padding: 24px 16px;
  font-size: 13px;
}
.vr {
  display: grid;
  grid-template-columns: 150px 90px minmax(160px, 1fr) 140px 100px 112px;
  align-items: center;
  gap: 12px;
  min-width: 800px;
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
.plan {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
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
</style>
