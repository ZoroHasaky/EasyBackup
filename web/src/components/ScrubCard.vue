<script setup lang="ts">
import { NAlert, NButton, useDialog, useMessage } from 'naive-ui'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PreviewDialog, { type PreviewSource } from '@/components/PreviewDialog.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import { copyText, mountOf } from '@/utils/files'
import { formatBytes, formatDateTime } from '@/utils/format'
import { dotClass, spillClass } from '@/utils/runs'
import { describeCron } from '@/utils/schedule'

type Plan = components['schemas']['Plan']
type ScrubSummary = components['schemas']['ScrubSummary']
type ScrubIgnore = components['schemas']['ScrubIgnore']

// 任务详情里的源文件检查（docs/05 §14.5）：设置和下次的时刻、立即检查；最近一次的结果：
// 疑似损坏的文件（预览、复制路径、恢复到 /restore、忽略）、读不了的文件（预览快照里的版本、复制路径、恢复）；
// 已忽略的文件（取消忽略）。
const props = defineProps<{ plan: Plan }>()
const emit = defineEmits<{ changed: [] }>()
const { t, te } = useI18n()
const router = useRouter()
const message = useMessage()
const dialogs = useDialog()

const last = computed(() => props.plan.lastScrub)
const summary = computed(() => (last.value?.summary ?? undefined) as ScrubSummary | undefined)
const running = computed(() => ['queued', 'running'].includes(last.value?.status ?? ''))
const repoName = computed(
  () => props.plan.targets.find((x) => x.repositoryId === props.plan.scrubRepositoryId)?.repositoryName ?? '',
)
const suspects = computed(() => summary.value?.suspects ?? [])
// 读不了的文件：新版本的汇总有 unreadable（路径），旧的只有错误文本
const unreadable = computed(() => {
  const s = summary.value
  if (!s?.errors?.length) return []
  return s.errors.map((line, i) => {
    const f = s.unreadable?.[i]
    return { line, path: f?.path, message: f?.path ? line.slice(f.path.length + 2) : line }
  })
})
const baselineLabel = computed(() =>
  summary.value?.baselineTime
    ? formatDateTime(summary.value.baselineTime)
    : (summary.value?.baselineId?.slice(0, 8) ?? ''),
)
const preview = ref<PreviewSource>()
function openPreview(path: string, versions: ('current' | 'baseline')[]) {
  preview.value = { kind: 'scrub', planId: props.plan.id, path, versions, baselineLabel: baselineLabel.value }
}
async function copyPath(path: string) {
  const mount = mountOf(path)
  if (await copyText(path))
    message.success(mount ? t('files.copiedMount', { mount }) : t('common.copied'), { duration: 5000 })
  else message.info(t('files.copyManually', { path }), { duration: 8000 })
}
const hidden = computed(() => (summary.value?.suspectCount ?? 0) - suspects.value.length)
const busy = ref(false)

const ignores = ref<ScrubIgnore[]>([])
async function loadIgnores() {
  const { data } = await api.GET('/plans/{id}/scrub/ignores', { params: { path: { id: props.plan.id } } })
  ignores.value = data ?? []
}
watch(
  () => [props.plan.id, last.value?.id],
  () => void loadIgnores(),
  { immediate: true },
)

async function scrubNow() {
  busy.value = true
  const { error } = await api.POST('/plans/{id}/scrub', { params: { path: { id: props.plan.id } } })
  busy.value = false
  if (error) message.error(errorMessage(toApiError(error), t, te))
  else message.info(t('plans.scrub.queued'))
  emit('changed')
}

const restorable = computed(() => [
  ...suspects.value.map((f) => f.path),
  ...unreadable.value.flatMap((f) =>
    f.path && !suspects.value.some((x) => x.path === f.path) ? [f.path] : [],
  ),
])
function restore(files?: string[]) {
  const n = files?.length ?? restorable.value.length
  dialogs.info({
    title: t('plans.scrub.restoreAll'),
    content: t('plans.scrub.restoreConfirm', {
      n,
      time: summary.value?.baselineTime ? formatDateTime(summary.value.baselineTime) : '',
    }),
    positiveText: t('snapshot.restore'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { data, error } = await api.POST('/plans/{id}/scrub/restore', {
        params: { path: { id: props.plan.id } },
        body: files ? { files } : {},
      })
      if (error || !data) {
        message.error(errorMessage(toApiError(error), t, te))
        return
      }
      message.info(t('plans.scrub.restoreQueued'))
      void router.push({ name: 'run', params: { id: data.id } })
    },
  })
}

function ignore(path: string) {
  dialogs.warning({
    title: t('plans.scrub.ignore'),
    content: t('plans.scrub.ignoreConfirm', { path }),
    positiveText: t('plans.scrub.ignore'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { data, error } = await api.POST('/plans/{id}/scrub/ignores', {
        params: { path: { id: props.plan.id } },
        body: { files: [path] },
      })
      if (error || !data) {
        message.error(errorMessage(toApiError(error), t, te))
        return
      }
      ignores.value = data
      message.success(t('plans.scrub.ignored'))
    },
  })
}
const isIgnored = (path: string) => ignores.value.some((x) => x.path === path)

async function unignore(ig: ScrubIgnore) {
  const { error, response } = await api.DELETE('/plans/{id}/scrub/ignores/{ignoreId}', {
    params: { path: { id: props.plan.id, ignoreId: ig.id } },
  })
  if (error || !response.ok) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  await loadIgnores()
}

const resultLabel = computed(() => {
  const r = last.value
  if (!r) return ''
  if (r.status === 'failed') return t('plans.scrub.failed', { message: r.error ?? '' })
  if (r.status !== 'success' && r.status !== 'warning') return t(`run.status.${r.status}`)
  const s = summary.value
  const parts: string[] = []
  if (s?.suspectCount) parts.push(t('plans.scrub.found', { n: s.suspectCount }))
  if (s?.fileErrors) parts.push(t('plans.scrub.unreadable', { n: s.fileErrors }))
  return parts.length ? parts.join('，') : t('plans.scrub.clean')
})
</script>

<template>
  <section class="eb-card" data-test="scrub-card">
    <div class="card-head">
      <AppIcon name="verified_user" :size="18" class="eb-muted" />
      <h2 class="card-title">{{ t('plans.scrub.title') }}</h2>
      <span class="eb-grow" />
      <NButton size="small" :loading="busy" :disabled="running" data-test="scrub-now" @click="scrubNow">
        {{ t('plans.scrub.run') }}
      </NButton>
    </div>
    <div class="body">
      <div v-if="!plan.scrub?.enabled" class="eb-muted sub" data-test="scrub-off">
        {{ t('plans.scrub.off') }}
      </div>
      <div v-else class="sub">
        <div>
          {{ t('plans.scrub.schedule', { schedule: describeCron(plan.scrub.cron, t), repo: repoName }) }}
        </div>
        <div v-if="plan.nextScrubAt" class="eb-muted">
          {{ t('plans.scrub.next', { at: formatDateTime(plan.nextScrubAt) }) }}
        </div>
        <div v-else-if="!plan.enabled" class="eb-muted">{{ t('plans.disabled') }}</div>
      </div>

      <div v-if="!last" class="eb-muted sub">{{ t('plans.scrub.never') }}</div>
      <template v-else>
        <RouterLink class="result" :to="{ name: 'run', params: { id: last.id } }" data-test="scrub-result">
          <span class="eb-spill" :class="spillClass(last.status)">
            <span class="eb-dot" :class="dotClass(last.status)" />{{ resultLabel }}
          </span>
          <span class="eb-muted eb-mono">{{ formatDateTime(last.finishedAt ?? last.queuedAt) }}</span>
        </RouterLink>

        <template v-if="suspects.length">
          <NAlert type="warning" :show-icon="false" class="help">
            {{ t('plans.scrub.suspectsHelp') }}
            <div v-if="summary?.baselineId" class="eb-mono base">
              {{
                t('plans.scrub.baseline', {
                  time: summary.baselineTime ? formatDateTime(summary.baselineTime) : '',
                  id: summary.baselineId.slice(0, 8),
                })
              }}
            </div>
          </NAlert>
          <div class="files">
            <div v-for="f in suspects" :key="f.path" class="file" data-test="suspect">
              <span class="col">
                <span class="eb-mono path" :title="f.path">{{ f.path }}</span>
                <span class="eb-muted meta">{{ formatBytes(f.size) }} · {{ formatDateTime(f.mtime) }}</span>
              </span>
              <RoundIconButton
                icon="visibility"
                :label="t('files.preview')"
                variant="plain"
                :size="30"
                :icon-size="16"
                data-test="suspect-preview"
                @click="openPreview(f.path, ['current', 'baseline'])"
              />
              <RoundIconButton
                icon="content_copy"
                :label="t('files.copyPath')"
                variant="plain"
                :size="30"
                :icon-size="16"
                data-test="suspect-copy"
                @click="copyPath(f.path)"
              />
              <span v-if="isIgnored(f.path)" class="eb-spill">{{ t('plans.scrub.ignored') }}</span>
              <template v-else>
                <RoundIconButton
                  icon="restore"
                  :label="t('plans.scrub.restoreOne')"
                  variant="plain"
                  :size="30"
                  :icon-size="16"
                  data-test="suspect-restore"
                  @click="restore([f.path])"
                />
                <RoundIconButton
                  icon="visibility_off"
                  :label="t('plans.scrub.ignore')"
                  variant="plain"
                  :size="30"
                  :icon-size="16"
                  data-test="suspect-ignore"
                  @click="ignore(f.path)"
                />
              </template>
            </div>
            <div v-if="hidden > 0" class="eb-muted sub more">{{ t('plans.scrub.more', { n: hidden }) }}</div>
          </div>
        </template>

        <template v-if="unreadable.length">
          <div class="eb-section-label">{{ t('plans.scrub.fileErrors') }}</div>
          <div class="eb-muted sub">{{ t('plans.scrub.unreadableHelp') }}</div>
          <div class="files">
            <div v-for="e in unreadable" :key="e.line" class="file" data-test="unreadable">
              <span class="col">
                <span class="eb-mono path">{{ e.path ?? e.line }}</span>
                <span v-if="e.path" class="eb-muted meta">{{ e.message }}</span>
              </span>
              <template v-if="e.path">
                <RoundIconButton
                  icon="visibility"
                  :label="t('files.previewBaseline')"
                  variant="plain"
                  :size="30"
                  :icon-size="16"
                  data-test="unreadable-preview"
                  @click="openPreview(e.path, ['baseline', 'current'])"
                />
                <RoundIconButton
                  icon="content_copy"
                  :label="t('files.copyPath')"
                  variant="plain"
                  :size="30"
                  :icon-size="16"
                  data-test="unreadable-copy"
                  @click="copyPath(e.path)"
                />
                <RoundIconButton
                  v-if="summary?.baselineId"
                  icon="restore"
                  :label="t('plans.scrub.restoreOne')"
                  variant="plain"
                  :size="30"
                  :icon-size="16"
                  data-test="unreadable-restore"
                  @click="restore([e.path])"
                />
              </template>
            </div>
          </div>
        </template>

        <NButton
          v-if="restorable.length && summary?.baselineId"
          type="primary"
          secondary
          size="small"
          class="restore-all"
          data-test="restore-suspects"
          @click="restore()"
        >
          <template #icon><AppIcon name="restore" :size="16" /></template>
          {{ t('plans.scrub.restoreAll') }}
        </NButton>
      </template>

      <template v-if="ignores.length">
        <div class="eb-section-label">{{ t('plans.scrub.ignoredList') }}</div>
        <div class="files">
          <div v-for="ig in ignores" :key="ig.id" class="file" data-test="ignored">
            <span class="eb-mono path eb-grow" :title="ig.path">{{ ig.path }}</span>
            <NButton text type="primary" size="small" @click="unignore(ig)">{{
              t('plans.scrub.unignore')
            }}</NButton>
          </div>
        </div>
      </template>
    </div>
    <PreviewDialog :source="preview" @close="preview = undefined" />
  </section>
</template>

<style scoped>
.card-head {
  display: flex;
  align-items: center;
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
.body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px;
  font-size: 13px;
}
.sub {
  font-size: 12px;
  line-height: 18px;
}
.result {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  color: var(--eb-text);
  text-decoration: none;
}
.help {
  font-size: 12px;
  line-height: 18px;
}
.base {
  margin-top: 4px;
}
.files {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
  overflow: hidden;
}
.file {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
  min-height: 40px;
  padding: 4px 6px 4px 12px;
  border-top: 1px solid var(--eb-line);
}
.file:first-child {
  border-top: 0;
}
/* 窄屏上路径占满一行，按钮换到下一行 */
.col {
  display: flex;
  flex-direction: column;
  flex: 1 1 200px;
  min-width: 0;
}
.path {
  font-size: 12px;
  word-break: break-all;
}
.meta {
  font-size: 11px;
}
.restore-all {
  align-self: flex-start;
}
.more {
  padding: 8px 12px;
  border-top: 1px solid var(--eb-line);
}
</style>
