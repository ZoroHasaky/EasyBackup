<script setup lang="ts">
import { NAlert, NButton, useDialog, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PreviewDialog, { type PreviewSource } from '@/components/PreviewDialog.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import { copyText, mountOf } from '@/utils/files'

type Run = components['schemas']['Run']

// 只恢复几个文件的恢复（源文件检查发起的，docs/05 §14.12）：逐个列出恢复出来的文件，可以预览、复制路径、覆盖源文件。
// 覆盖源文件的运行（summary.mode = replace）列出每个文件的结果和留下的原文件副本。
const props = defineProps<{ run: Run }>()
const { t, te } = useI18n()
const router = useRouter()
const message = useMessage()
const dialogs = useDialog()

interface ReplaceSummary {
  mode: string
  restoreRunId?: string
  files?: { path: string; backup?: string; backupError?: string; error?: string }[]
}
const s = computed(() => (props.run.summary ?? {}) as { mode?: string; target?: string; files?: unknown[] })
const isReplace = computed(() => s.value.mode === 'replace')
const restored = computed(() => (isReplace.value ? [] : ((s.value.files ?? []) as string[])))
const replaced = computed(() => (isReplace.value ? ((s.value as ReplaceSummary).files ?? []) : []))
const target = computed(() => s.value.target ?? '')
const done = computed(() => props.run.status === 'success')

// 恢复出来的文件在 /restore 下的位置：restic 按快照里的绝对路径建目录
const restoredPath = (f: string) => `${target.value.replace(/\/$/, '')}${f}`

const preview = ref<PreviewSource>()
async function copyPath(path: string) {
  const mount = mountOf(path)
  if (await copyText(path))
    message.success(mount ? t('files.copiedMount', { mount }) : t('common.copied'), { duration: 5000 })
  else message.info(t('files.copyManually', { path }), { duration: 8000 })
}

function replace(files?: string[]) {
  dialogs.warning({
    title: t('files.replace'),
    content: t('files.replaceConfirm', { n: files?.length ?? restored.value.length }),
    positiveText: t('files.replace'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { data, error } = await api.POST('/runs/{id}/replace', {
        params: { path: { id: props.run.id } },
        body: files ? { files } : {},
      })
      if (error || !data) {
        const e = toApiError(error)
        if (e.code === 'sources_read_only')
          dialogs.info({ title: t('files.replace'), content: t('files.readOnly') })
        else message.error(errorMessage(e, t, te))
        return
      }
      message.info(t('files.replaceQueued'))
      void router.push({ name: 'run', params: { id: data.id } })
    },
  })
}
</script>

<template>
  <section v-if="restored.length" class="eb-card block" data-test="restored-files">
    <h2 class="card-title">{{ t('runs.restoredOnly') }}</h2>
    <div class="files">
      <div v-for="f in restored" :key="f" class="file" data-test="restored-file">
        <span class="col">
          <span class="eb-mono path">{{ restoredPath(f) }}</span>
          <span class="eb-muted meta">{{ t('runs.restoredFrom', { path: f }) }}</span>
        </span>
        <template v-if="done">
          <RoundIconButton
            icon="visibility"
            :label="t('files.preview')"
            variant="plain"
            :size="30"
            :icon-size="16"
            data-test="restored-preview"
            @click="preview = { kind: 'restored', runId: run.id, path: f }"
          />
          <RoundIconButton
            icon="content_copy"
            :label="t('files.copyPath')"
            variant="plain"
            :size="30"
            :icon-size="16"
            data-test="restored-copy"
            @click="copyPath(restoredPath(f))"
          />
          <RoundIconButton
            icon="settings_backup_restore"
            :label="t('files.replace')"
            variant="plain"
            :size="30"
            :icon-size="16"
            data-test="restored-replace"
            @click="replace([f])"
          />
        </template>
      </div>
    </div>
    <NButton
      v-if="done && restored.length > 1"
      type="primary"
      secondary
      size="small"
      class="all"
      data-test="replace-all"
      @click="replace()"
    >
      <template #icon><AppIcon name="settings_backup_restore" :size="16" /></template>
      {{ t('files.replaceAll') }}
    </NButton>
  </section>

  <section v-if="isReplace" class="eb-card block" data-test="replace-stats">
    <h2 class="card-title">{{ t('runs.replaceTitle') }}</h2>
    <div class="files">
      <div v-for="f in replaced" :key="f.path" class="file" data-test="replaced-file">
        <span class="col">
          <span class="eb-mono path">{{ f.path }}</span>
          <span v-if="f.error" class="meta err">{{ f.error }}</span>
          <template v-else>
            <span v-if="f.backup" class="eb-muted meta">{{
              t('files.replacedFrom', { path: f.backup })
            }}</span>
            <span v-else-if="f.backupError" class="eb-muted meta">{{
              t('files.replacedNoCopy', { message: f.backupError })
            }}</span>
          </template>
        </span>
        <span v-if="!f.error" class="eb-spill">{{ t('files.replaced') }}</span>
        <RoundIconButton
          v-if="f.backup"
          icon="content_copy"
          :label="t('files.copyPath')"
          variant="plain"
          :size="30"
          :icon-size="16"
          @click="copyPath(f.backup)"
        />
      </div>
    </div>
    <NAlert v-if="replaced.some((f) => f.backup)" type="info" :show-icon="false" class="note">{{
      t('runs.replaceNote')
    }}</NAlert>
  </section>
  <PreviewDialog :source="preview" @close="preview = undefined" />
</template>

<style scoped>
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
  word-break: break-all;
}
.err {
  color: var(--eb-danger);
}
.all {
  align-self: flex-start;
}
.note {
  font-size: 12px;
}
</style>
