<script setup lang="ts">
import { NAlert, NButton, NDropdown, NEmpty, NSpin, NSwitch, useDialog, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PageHeader from '@/components/PageHeader.vue'
import PlanDialog from '@/components/PlanDialog.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import { useLiveStore } from '@/stores/live'
import { useProgressStore } from '@/stores/progress'
import { formatDateTime } from '@/utils/format'
import { dotClass, spillClass } from '@/utils/runs'
import { describeCron } from '@/utils/schedule'

type Plan = components['schemas']['Plan']
type Repository = components['schemas']['Repository']

// 备份任务（docs/04 §2.5）：每个任务一行，状态点、名称和源目录；目标仓库的胶囊；计划和下次运行；
// 上次运行的状态和时间；启用开关；立即运行（运行中是停止）、编辑、更多（复制、删除）。
const { t, te } = useI18n()
const message = useMessage()
const dialogs = useDialog()
const router = useRouter()
const live = useLiveStore()
const progress = useProgressStore()

const list = ref<Plan[]>([])
const repositories = ref<Repository[]>([])
const sourceRoot = ref('/sources')
const loading = ref(true)
const loadError = ref('')
const dialog = ref(false)
const editing = ref<Plan>()
const copying = ref(false)

async function load() {
  loadError.value = ''
  try {
    const [p, r] = await Promise.all([api.GET('/plans'), api.GET('/repositories')])
    if (p.error || !p.data) throw toApiError(p.error)
    list.value = p.data
    repositories.value = r.data ?? []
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

// 运行状态随推送更新：备份的 run.updated 到了就重新拉一遍（任务不多，简单可靠）
let reloadTimer: ReturnType<typeof setTimeout> | undefined
const offEvents = live.on((e) => {
  if (e.type === 'run.updated' && e.data.kind === 'backup') {
    clearTimeout(reloadTimer)
    reloadTimer = setTimeout(() => void load(), 200)
  }
})
const offReconnect = live.onReconnect(() => void load())
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
  clearTimeout(reloadTimer)
})

const enabledCount = computed(() => list.value.filter((p) => p.enabled).length)
const active = (p: Plan) => ['queued', 'running'].includes(p.lastRun?.status ?? '')

/** 运行中的任务显示整体进度：各目标中正在运行的那个的百分比。 */
function percent(p: Plan): number | undefined {
  const runs = Object.values(progress.byRun).filter((x) => x.planId === p.id && x.percent !== undefined)
  if (!runs.length) return undefined
  return Math.floor((runs[0]!.percent ?? 0) * 100)
}

function lastLabel(p: Plan): string {
  const r = p.lastRun
  if (!r) return t('plans.never')
  const status = t(`run.status.${r.status}`)
  if (r.status === 'running') {
    const pc = percent(p)
    return pc === undefined ? status : `${status} · ${pc}%`
  }
  if (r.status === 'queued') return status
  return `${status} · ${formatDateTime(r.finishedAt ?? r.queuedAt)}`
}

function scheduleLines(p: Plan): [string, string] {
  if (!p.cron) return [t('plans.noSchedule'), '']
  const desc = describeCron(p.cron, t)
  if (!p.enabled) return [desc, t('plans.disabled')]
  return [desc, p.nextRunAt ? t('plans.next', { at: formatDateTime(p.nextRunAt) }) : '']
}

async function run(p: Plan) {
  const { error } = await api.POST('/plans/{id}/run', { params: { path: { id: p.id } } })
  if (error) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  message.info(t('plans.queued'))
  await load()
}

async function stop(p: Plan) {
  const { error } = await api.POST('/plans/{id}/cancel', { params: { path: { id: p.id } } })
  if (error) message.error(errorMessage(toApiError(error), t, te))
  else message.info(t('plans.cancelRequested'))
}

async function setEnabled(p: Plan, enabled: boolean) {
  const { data, error } = await api.PUT('/plans/{id}/enabled', {
    params: { path: { id: p.id } },
    body: { enabled },
  })
  if (error || !data) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  list.value = list.value.map((x) => (x.id === p.id ? data : x))
}

function openAdd() {
  editing.value = undefined
  copying.value = false
  dialog.value = true
}
function openEdit(p: Plan, copy = false) {
  editing.value = p
  copying.value = copy
  dialog.value = true
}

function confirmRemove(p: Plan) {
  dialogs.warning({
    title: t('plans.deleteTitle'),
    content: t('plans.deleteConfirm', { name: p.name }),
    positiveText: t('common.delete'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { error, response } = await api.DELETE('/plans/{id}', { params: { path: { id: p.id } } })
      if (error || !response.ok) {
        message.error(errorMessage(toApiError(error), t, te))
        return
      }
      message.success(t('plans.deleted'))
      await load()
    },
  })
}

const moreOptions = computed(() => [
  { key: 'copy', label: t('plans.copy') },
  { key: 'runs', label: t('repositories.viewRuns') },
  { type: 'divider', key: 'd1' },
  { key: 'delete', label: t('common.delete') },
])
function onMore(p: Plan, key: string) {
  if (key === 'copy') openEdit(p, true)
  else if (key === 'runs') void router.push({ name: 'runs', query: { planId: p.id } })
  else if (key === 'delete') confirmRemove(p)
}

const repoType = (id: string) => repositories.value.find((r) => r.id === id)?.storageType
const sourceText = (p: Plan) => p.sources.map((s) => `${sourceRoot.value}/${s}`).join('、')
</script>

<template>
  <PageHeader :title="t('nav.plans')" mobile-only />
  <div class="eb-body">
    <div class="page">
      <div class="head">
        <h1 class="title">{{ t('nav.plans') }}</h1>
        <span v-if="!loading && !loadError" class="eb-muted">{{
          t('plans.subtitle', { n: list.length, enabled: enabledCount })
        }}</span>
        <span class="eb-grow" />
        <NButton v-if="repositories.length" type="primary" data-test="add-plan" @click="openAdd">
          <template #icon><AppIcon name="add" :size="18" /></template>
          {{ t('plans.add') }}
        </NButton>
      </div>

      <div v-if="loading" class="center"><NSpin /></div>
      <NAlert v-else-if="loadError" type="error" data-test="load-error">
        {{ loadError }}
        <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
      </NAlert>
      <div v-else-if="list.length === 0" class="eb-card empty" data-test="plans-empty">
        <NEmpty :description="repositories.length ? t('plans.empty') : t('plans.emptyNoRepo')">
          <template #extra>
            <NButton v-if="repositories.length" type="primary" @click="openAdd">{{ t('plans.add') }}</NButton>
            <NButton v-else type="primary" @click="router.push({ name: 'repositories' })">{{
              t('plans.goRepositories')
            }}</NButton>
          </template>
        </NEmpty>
      </div>
      <template v-else>
        <div class="eb-card table">
          <div class="tr th">
            <span>{{ t('plans.columns.plan') }}</span>
            <span>{{ t('plans.columns.targets') }}</span>
            <span>{{ t('plans.columns.schedule') }}</span>
            <span>{{ t('plans.columns.last') }}</span>
            <span>{{ t('plans.columns.enabled') }}</span>
            <span />
          </div>
          <div
            v-for="p in list"
            :key="p.id"
            class="tr"
            :class="{ off: !p.enabled }"
            :data-test="`plan-${p.id}`"
          >
            <span class="main c-main">
              <span class="eb-dot" :class="dotClass(p.lastRun?.status ?? '')" />
              <span class="text">
                <RouterLink
                  :to="{ name: 'plan', params: { id: p.id } }"
                  class="name"
                  :data-test="`plan-link-${p.id}`"
                  >{{ p.name }}</RouterLink
                >
                <span class="eb-muted eb-mono sub" :title="sourceText(p)">{{ sourceText(p) }}</span>
              </span>
            </span>
            <span class="pills c-targets">
              <span v-for="tg in p.targets" :key="tg.repositoryId" class="eb-pill">
                <AppIcon :name="repoType(tg.repositoryId) === 's3' ? 'cloud' : 'folder'" :size="16" />
                {{ tg.repositoryName }}
              </span>
            </span>
            <span class="text c-sched">
              <span>{{ scheduleLines(p)[0] }}</span>
              <span class="eb-muted sub">{{ scheduleLines(p)[1] }}</span>
            </span>
            <span class="c-last">
              <span
                v-if="p.lastRun"
                class="eb-spill"
                :class="spillClass(p.lastRun.status)"
                :data-test="`last-${p.id}`"
              >
                <span class="eb-dot" :class="dotClass(p.lastRun.status)" />
                {{ lastLabel(p) }}
              </span>
              <span v-else class="eb-muted sub">{{ t('plans.never') }}</span>
            </span>
            <span class="c-switch">
              <NSwitch
                :value="p.enabled"
                :data-test="`enabled-${p.id}`"
                @update:value="(v: boolean) => setEnabled(p, v)"
              />
            </span>
            <span class="ops">
              <RoundIconButton
                v-if="active(p)"
                icon="stop"
                :label="t('plans.stop')"
                variant="plain"
                :size="34"
                :icon-size="17"
                :data-test="`stop-${p.id}`"
                @click="stop(p)"
              />
              <RoundIconButton
                v-else
                icon="play_arrow"
                :label="t('plans.runNow')"
                variant="plain"
                :size="34"
                :icon-size="17"
                :data-test="`run-${p.id}`"
                @click="run(p)"
              />
              <RoundIconButton
                icon="edit"
                :label="t('common.edit')"
                variant="plain"
                :size="34"
                :icon-size="17"
                :data-test="`edit-${p.id}`"
                @click="openEdit(p)"
              />
              <NDropdown
                trigger="click"
                placement="bottom-end"
                :options="moreOptions"
                @select="(k: string) => onMore(p, k)"
              >
                <RoundIconButton
                  icon="more_horiz"
                  :label="t('common.more')"
                  variant="plain"
                  :size="34"
                  :icon-size="17"
                  :data-test="`more-${p.id}`"
                />
              </NDropdown>
            </span>
          </div>
        </div>
        <p class="eb-muted note">{{ t('plans.note') }}</p>
      </template>
    </div>
  </div>
  <PlanDialog
    v-model:show="dialog"
    :plan="editing"
    :copy="copying"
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
.head {
  display: flex;
  align-items: baseline;
  gap: 12px;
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
.empty {
  padding: 48px 24px;
}
.table {
  overflow-x: auto;
}
.tr {
  display: grid;
  grid-template-columns: minmax(240px, 1.6fr) minmax(180px, 1.2fr) 170px 190px 70px 124px;
  align-items: center;
  gap: 14px;
  min-width: 1040px;
  min-height: 74px;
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
.tr.off > span:not(:nth-child(5)):not(:last-child) {
  opacity: 0.55;
}
.main {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  min-width: 0;
}
.main > .eb-dot {
  margin-top: 8px;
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
.pills {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.ops {
  display: flex;
  justify-content: flex-end;
  gap: 6px;
}
.note {
  margin: 0;
  font-size: var(--eb-fs-caption);
}
@media (max-width: 599px) {
  .title {
    display: none;
  }
  .head {
    justify-content: flex-end;
  }
  /* 手机（docs/04 §2.2）：不横向滚动，每个任务分三行：名称和开关；目标；计划、上次运行和操作 */
  .tr.th {
    display: none;
  }
  .tr {
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-areas:
      'main switch'
      'targets targets'
      'sched sched'
      'last ops';
    gap: 8px 12px;
    min-width: 0;
    padding: 12px 14px;
  }
  .tr.off > span:not(:nth-child(5)):not(:last-child) {
    opacity: 1;
  }
  .tr.off .c-main,
  .tr.off .c-targets,
  .tr.off .c-sched {
    opacity: 0.55;
  }
  .c-main {
    grid-area: main;
  }
  .c-switch {
    grid-area: switch;
  }
  .c-targets {
    grid-area: targets;
    padding-left: 20px;
  }
  .c-sched {
    grid-area: sched;
    flex-direction: row;
    flex-wrap: wrap;
    gap: 2px 8px;
    padding-left: 20px;
    font-size: 13px;
  }
  .c-last {
    grid-area: last;
    align-self: center;
    padding-left: 20px;
  }
  .ops {
    grid-area: ops;
  }
}
</style>
