<script setup lang="ts">
import { NAlert, NButton, NModal } from 'naive-ui'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, API_BASE, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatBytes, formatDateTime } from '@/utils/format'

type Snapshot = components['schemas']['Snapshot']
type Format = 'zip' | 'tar'

// 下载快照（docs/04 §2.6）：选 zip 或 tar，先检查一次能不能开始（仓库忙时在这里提示），
// 再用链接交给浏览器下载。压缩包是边从仓库读取边生成的，浏览器显示下载进度，事先不知道总大小。
const props = defineProps<{ snapshot?: Snapshot }>()
const emit = defineEmits<{ close: [] }>()
const { t, te } = useI18n()

const format = ref<Format>('zip')
const error = ref('')
const starting = ref(false)

watch(
  () => props.snapshot,
  () => {
    format.value = 'zip'
    error.value = ''
  },
)

const formats = computed(() => [
  { value: 'zip' as const, label: 'ZIP', test: 'format-zip' },
  { value: 'tar' as const, label: 'TAR', test: 'format-tar' },
])
const size = computed(() => props.snapshot?.summary?.totalBytesProcessed ?? 0)

async function start() {
  const sn = props.snapshot
  if (!sn) return
  starting.value = true
  error.value = ''
  const path = { id: sn.repositoryId, sid: sn.id }
  const { error: e, response } = await api.GET('/repositories/{id}/snapshots/{sid}/download', {
    params: { path, query: { format: format.value, check: true } },
    parseAs: 'text',
  })
  starting.value = false
  if (e || response.status !== 204) {
    error.value = errorMessage(toApiError(e), t, te)
    return
  }
  const a = document.createElement('a')
  a.href = `${API_BASE}/repositories/${encodeURIComponent(sn.repositoryId)}/snapshots/${sn.id}/download?format=${format.value}`
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  emit('close')
}
</script>

<template>
  <NModal
    :show="!!snapshot"
    preset="card"
    :title="t('download.title')"
    class="download-dialog"
    data-test="download-dialog"
    @update:show="(v: boolean) => !v && emit('close')"
  >
    <div v-if="snapshot" class="form">
      <dl class="kv">
        <dt>{{ t('restore.snapshot') }}</dt>
        <dd>
          <span class="eb-mono">{{ formatDateTime(snapshot.time) }}</span>
          <span class="eb-muted eb-mono"> · {{ snapshot.shortId }}</span>
        </dd>
        <dt>{{ t('restore.size') }}</dt>
        <dd class="eb-mono" data-test="download-size">
          {{ size > 0 ? formatBytes(size) : t('restore.sizeUnknown') }}
        </dd>
      </dl>
      <div class="field">
        <span class="eb-muted label">{{ t('download.format') }}</span>
        <SegmentedControl v-model="format" :options="formats" :label="t('download.format')" />
      </div>
      <div class="eb-muted help" data-test="format-help">
        {{ format === 'zip' ? t('download.zipHelp') : t('download.tarHelp') }}
      </div>
      <div class="eb-muted help">{{ t('download.help') }}</div>
    </div>
    <NAlert v-if="error" type="error" class="error" data-test="error">{{ error }}</NAlert>

    <template #footer>
      <div class="footer">
        <span class="eb-grow" />
        <NButton @click="emit('close')">{{ t('common.cancel') }}</NButton>
        <NButton type="primary" :loading="starting" data-test="start-download" @click="start">{{
          t('download.start')
        }}</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.kv {
  display: grid;
  grid-template-columns: 72px minmax(0, 1fr);
  gap: 8px 12px;
  margin: 0;
  font-size: 13px;
}
.kv dt {
  color: var(--eb-muted);
}
.kv dd {
  margin: 0;
}
.field {
  display: flex;
  align-items: center;
  gap: 12px;
}
.label {
  font-size: 13px;
}
.help {
  font-size: 12px;
  line-height: 18px;
}
.error {
  margin-top: 14px;
}
.footer {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>

<style>
.download-dialog {
  width: min(520px, calc(100vw - 32px));
}
</style>
