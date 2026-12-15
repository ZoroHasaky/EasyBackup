<script setup lang="ts">
import { NAlert, NButton, NDropdown, NEmpty, NModal, NSpin, useDialog, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import ManageShell from '@/components/ManageShell.vue'
import RecoveryKitForm from '@/components/RecoveryKitForm.vue'
import RepositoryDialog from '@/components/RepositoryDialog.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import type { IconName } from '@/icons/material'
import { useLiveStore } from '@/stores/live'
import { formatBytes, formatDateTime } from '@/utils/format'

type Repository = components['schemas']['Repository']
type Storage = components['schemas']['Storage']
type Run = components['schemas']['Run']

// 管理 · 仓库（docs/04 §2.8）：每行是名称和路径、存储、占用空间和快照数、最近一次自检或校验的结果；
// 右边是恢复凭据（还没有下载过时带黄色圆点）、自检、更多（详情、清理、校验、解锁、刷新统计、运行记录、删除）。
const { t, te } = useI18n()
const message = useMessage()
const dialogs = useDialog()
const router = useRouter()
const live = useLiveStore()

const list = ref<Repository[]>([])
const storages = ref<Storage[]>([])
const lastRuns = ref<Record<string, Run>>({})
const loading = ref(true)
const loadError = ref('')
const dialog = ref(false)
const kitFor = ref<Repository>()

const icons: Record<string, IconName> = {
  s3: 'cloud',
  webdav: 'folder',
  openlist: 'folder_open',
  rclone: 'settings_backup_restore',
}

async function load() {
  loadError.value = ''
  try {
    const [r, s, runs] = await Promise.all([
      api.GET('/repositories'),
      api.GET('/storages'),
      api.GET('/runs', { params: { query: { kind: 'selftest', limit: 100 } } }),
    ])
    if (r.error || !r.data) throw toApiError(r.error)
    list.value = r.data
    storages.value = s.data ?? []
    const latest: Record<string, Run> = {}
    for (const run of runs.data ?? []) {
      if (run.repositoryId && !latest[run.repositoryId]) latest[run.repositoryId] = run
    }
    lastRuns.value = latest
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}
onMounted(load)

// 自检的状态和仓库统计随实时推送更新；断线重连后整体刷新
const offEvents = live.on((e) => {
  if (e.type === 'run.updated' && e.data.kind === 'selftest' && e.data.repositoryId) {
    lastRuns.value = { ...lastRuns.value, [e.data.repositoryId]: e.data }
  }
  if (e.type === 'repository.updated') void load()
})
const offReconnect = live.onReconnect(() => void load())
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
})

const totalSize = computed(() => list.value.reduce((n, r) => n + (r.stats?.totalSize ?? 0), 0))

async function selftest(r: Repository) {
  const { data, error } = await api.POST('/repositories/{id}/selftest', { params: { path: { id: r.id } } })
  if (error || !data) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  lastRuns.value = { ...lastRuns.value, [r.id]: data }
  message.info(t('repositories.selftestQueued'))
}

async function refresh(r: Repository) {
  await api.POST('/repositories/{id}/refresh', { params: { path: { id: r.id } } })
  message.info(t('repositories.refreshing'))
}

async function remove(r: Repository) {
  const { error, response } = await api.DELETE('/repositories/{id}', { params: { path: { id: r.id } } })
  if (error || !response.ok) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  message.success(t('repositories.deleted'))
  await load()
}

function confirmRemove(r: Repository) {
  dialogs.warning({
    title: t('repositories.deleteTitle'),
    content: t('repositories.deleteConfirm', { name: r.name }),
    positiveText: t('common.delete'),
    negativeText: t('common.cancel'),
    onPositiveClick: () => remove(r),
  })
}

const moreOptions = computed(() => [
  { key: 'open', label: t('repositories.open') },
  { key: 'prune', label: t('repositories.prune') },
  { key: 'check', label: t('repositories.checkNow') },
  { key: 'unlock', label: t('repositories.unlock') },
  { key: 'refresh', label: t('repositories.refreshStats') },
  { key: 'runs', label: t('repositories.viewRuns') },
  { type: 'divider', key: 'd1' },
  { key: 'delete', label: t('common.delete') },
])
async function maintenance(r: Repository, kind: 'prune' | 'check') {
  const { error } =
    kind === 'prune'
      ? await api.POST('/repositories/{id}/prune', { params: { path: { id: r.id } } })
      : await api.POST('/repositories/{id}/check', { params: { path: { id: r.id } } })
  if (error) message.error(errorMessage(toApiError(error), t, te))
  else message.info(t(kind === 'prune' ? 'repositories.pruneQueued' : 'repositories.checkQueued'))
}
function unlock(r: Repository) {
  dialogs.warning({
    title: t('repositories.unlockConfirmTitle'),
    content: t('repositories.unlockConfirm'),
    positiveText: t('repositories.unlock'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { error, response } = await api.POST('/repositories/{id}/unlock', {
        params: { path: { id: r.id } },
      })
      if (error || !response.ok) message.error(errorMessage(toApiError(error), t, te))
      else message.success(t('repositories.unlocked'))
    },
  })
}
function onMore(r: Repository, key: string) {
  if (key === 'open') void router.push({ name: 'repository', params: { id: r.id } })
  else if (key === 'prune' || key === 'check') void maintenance(r, key)
  else if (key === 'unlock') unlock(r)
  else if (key === 'refresh') void refresh(r)
  else if (key === 'runs') void router.push({ name: 'runs', query: { repositoryId: r.id } })
  else if (key === 'delete') confirmRemove(r)
}

function selftestState(r: Repository): { dot: string; text: string } {
  const run = lastRuns.value[r.id]
  if (!run) return { dot: '', text: t('repositories.neverChecked') }
  const dots: Record<string, string> = {
    success: 'success',
    warning: 'warning',
    failed: 'failed',
    running: 'running',
    queued: 'running',
  }
  const dot = dots[run.status] ?? ''
  const when = run.finishedAt ?? run.queuedAt
  return {
    dot,
    text: t('repositories.selftestState', {
      status: t(`run.status.${run.status}`),
      at: formatDateTime(when),
    }),
  }
}

function goAddStorage() {
  dialog.value = false
  void router.push({ name: 'storages' })
}
</script>

<template>
  <ManageShell
    :title="t('nav.repositories')"
    :subtitle="t('repositories.subtitle', { n: list.length, size: formatBytes(totalSize) })"
  >
    <template #actions>
      <NButton type="primary" data-test="add-repository" @click="dialog = true">
        <template #icon><AppIcon name="add" :size="18" /></template>
        {{ t('repositories.add') }}
      </NButton>
    </template>

    <div v-if="loading" class="center"><NSpin /></div>
    <NAlert v-else-if="loadError" type="error" data-test="load-error">
      {{ loadError }}
      <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
    </NAlert>
    <div v-else-if="list.length === 0" class="eb-card empty">
      <NEmpty :description="storages.length ? t('repositories.empty') : t('repositories.emptyNoStorage')">
        <template #extra>
          <NButton v-if="storages.length" type="primary" @click="dialog = true">{{
            t('repositories.add')
          }}</NButton>
          <NButton v-else type="primary" @click="router.push({ name: 'storages' })">{{
            t('storages.add')
          }}</NButton>
        </template>
      </NEmpty>
    </div>
    <template v-else>
      <NAlert
        v-for="r in list.filter((x) => !x.kitDownloadedAt)"
        :key="`kit-${r.id}`"
        type="warning"
        :data-test="`kit-reminder-${r.id}`"
      >
        {{ t('repositories.kitMissing', { name: r.name }) }}
        <NButton text type="primary" @click="kitFor = r">{{ t('repositories.downloadKit') }}</NButton>
      </NAlert>
      <div class="eb-card table">
        <div class="tr th">
          <span>{{ t('repositories.columns.name') }}</span>
          <span>{{ t('repositories.columns.storage') }}</span>
          <span>{{ t('repositories.columns.size') }}</span>
          <span>{{ t('repositories.columns.check') }}</span>
          <span />
        </div>
        <div v-for="r in list" :key="r.id" class="tr" :data-test="`repository-${r.id}`">
          <span class="main">
            <span class="badge"><AppIcon :name="icons[r.storageType] ?? 'inventory_2'" :size="18" /></span>
            <span class="text">
              <RouterLink
                :to="{ name: 'repository', params: { id: r.id } }"
                class="name"
                :data-test="`repo-link-${r.id}`"
                >{{ r.name }}</RouterLink
              >
              <span class="eb-muted eb-mono sub" :title="r.url">{{ r.url }}</span>
            </span>
          </span>
          <span>{{ r.storageName }}</span>
          <span>
            <template v-if="r.stats">
              <div class="eb-mono">{{ formatBytes(r.stats.totalSize) }}</div>
              <div class="eb-muted sub">{{ t('repositories.snapshots', { n: r.stats.snapshotsCount }) }}</div>
            </template>
            <span v-else class="eb-muted">—</span>
          </span>
          <span class="check col">
            <span class="line">
              <span class="eb-dot" :class="selftestState(r).dot" />
              <span class="eb-muted">{{ selftestState(r).text }}</span>
            </span>
            <span v-if="r.lastCheckAt" class="line" :data-test="`check-${r.id}`">
              <span class="eb-dot" :class="r.lastCheckStatus === 'failed' ? 'failed' : 'success'" />
              <span :class="r.lastCheckStatus === 'failed' ? 'bad' : 'eb-muted'">{{
                t(r.lastCheckStatus === 'failed' ? 'repositories.checkFailed' : 'repositories.checkOk', {
                  at: formatDateTime(r.lastCheckAt),
                })
              }}</span>
            </span>
          </span>
          <span class="ops">
            <span class="kit-btn" :class="{ alert: !r.kitDownloadedAt }">
              <RoundIconButton
                icon="key"
                :label="t('repositories.downloadKit')"
                variant="plain"
                :size="34"
                :icon-size="17"
                :data-test="`kit-${r.id}`"
                @click="kitFor = r"
              />
            </span>
            <RoundIconButton
              icon="verified_user"
              :label="t('repositories.selftest')"
              variant="plain"
              :size="34"
              :icon-size="17"
              :disabled="['queued', 'running'].includes(lastRuns[r.id]?.status ?? '')"
              :data-test="`selftest-${r.id}`"
              @click="selftest(r)"
            />
            <NDropdown
              trigger="click"
              placement="bottom-end"
              :options="moreOptions"
              @select="(k: string) => onMore(r, k)"
            >
              <RoundIconButton
                icon="more_horiz"
                :label="t('common.more')"
                variant="plain"
                :size="34"
                :icon-size="17"
                :data-test="`more-${r.id}`"
              />
            </NDropdown>
          </span>
        </div>
      </div>
      <p class="eb-muted note">{{ t('repositories.note') }}</p>
    </template>

    <RepositoryDialog
      v-model:show="dialog"
      :storages="storages"
      @created="load"
      @add-storage="goAddStorage"
    />
    <NModal
      :show="!!kitFor"
      preset="card"
      :title="t('repositories.kitTitle', { name: kitFor?.name })"
      class="kit-dialog"
      data-test="kit-dialog"
      @update:show="(v: boolean) => !v && (kitFor = undefined)"
    >
      <RecoveryKitForm v-if="kitFor" :repository="kitFor" @downloaded="load" />
    </NModal>
  </ManageShell>
</template>

<style scoped>
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}
.empty {
  padding: 48px 24px;
}
.table {
  overflow-x: auto;
}
.tr {
  display: grid;
  grid-template-columns: minmax(260px, 1.4fr) 140px 120px minmax(200px, 1fr) 124px;
  align-items: center;
  gap: 14px;
  min-width: 880px;
  min-height: 70px;
  padding: 10px 16px;
  border-top: 1px solid var(--eb-line);
}
.tr:not(.th):hover {
  background: var(--eb-surface-subtle);
}
.tr.th {
  min-height: 40px;
  border-top: 0;
  font-size: var(--eb-fs-caption);
  font-weight: 600;
  color: var(--eb-muted);
  background: var(--eb-surface-subtle);
}
.main {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}
.badge {
  flex: none;
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
  border-radius: 11px;
}
.text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.name {
  font-weight: 600;
  color: var(--eb-text);
  text-decoration: none;
}
.name:hover {
  color: var(--eb-primary-text);
}
.sub {
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.check {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 13px;
}
.check .line {
  display: flex;
  align-items: center;
  gap: 8px;
}
.bad {
  color: var(--eb-danger);
}
.ops {
  display: flex;
  justify-content: flex-end;
  gap: 6px;
}
.kit-btn {
  position: relative;
  display: inline-flex;
}
.kit-btn.alert::after {
  content: '';
  position: absolute;
  top: 1px;
  right: 1px;
  width: 8px;
  height: 8px;
  background: var(--eb-st-warning);
  border-radius: 50%;
  box-shadow: 0 0 0 2px var(--eb-surface);
  pointer-events: none;
}
.note {
  margin: 0;
  font-size: var(--eb-fs-caption);
}
</style>

<style>
.kit-dialog {
  width: min(560px, calc(100vw - 32px));
}
</style>
