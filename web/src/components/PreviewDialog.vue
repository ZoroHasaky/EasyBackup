<script setup lang="ts">
import { NAlert, NButton, NModal, NSpin } from 'naive-ui'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { API_BASE, toApiError, type ApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { previewKind } from '@/utils/files'
import { formatBytes } from '@/utils/format'

// 预览一个文件（docs/05 §14.12）：源文件检查报告的文件（现在的 / 快照里的版本），或恢复出来的文件。
// 先用 fetch 取回来，出错时（读不了、仓库忙）能显示原因；取回后用 blob 地址显示，浏览器显示不了的格式只给下载。
export type PreviewSource =
  | {
      kind: 'scrub'
      planId: string
      path: string
      versions: ('current' | 'baseline')[]
      baselineLabel?: string
    }
  | { kind: 'restored'; runId: string; path: string }
const props = defineProps<{ source?: PreviewSource }>()
const emit = defineEmits<{ close: [] }>()
const { t, te } = useI18n()

// 预览最多取回这么大的文件，再大的只给下载（视频、大 PDF 取回来要很久）
const MAX_PREVIEW = 64 * 1024 ** 2

const version = ref<'current' | 'baseline'>('current')
const loading = ref(false)
const error = ref('')
const blobUrl = ref('')
const text = ref('')
const tooLarge = ref(0)
let ctrl: AbortController | undefined

const kind = computed(() => (props.source ? previewKind(props.source.path) : 'other'))
const name = computed(() => props.source?.path.split('/').pop() ?? '')

function url(download = false): string {
  const s = props.source
  if (!s) return ''
  const q = new URLSearchParams({ path: s.path })
  if (s.kind === 'scrub') q.set('version', version.value)
  if (download) q.set('download', 'true')
  return s.kind === 'scrub'
    ? `${API_BASE}/plans/${encodeURIComponent(s.planId)}/scrub/file?${q}`
    : `${API_BASE}/runs/${encodeURIComponent(s.runId)}/file?${q}`
}

function reset() {
  ctrl?.abort()
  if (blobUrl.value) URL.revokeObjectURL(blobUrl.value)
  blobUrl.value = ''
  text.value = ''
  error.value = ''
  tooLarge.value = 0
}

async function load() {
  reset()
  // PDF 在新标签页里用浏览器自己的阅读器打开，不放进对话框（全站的 CSP 不允许嵌入页面）
  if (!props.source || kind.value === 'other' || kind.value === 'pdf') return
  ctrl = new AbortController()
  const c = ctrl
  loading.value = true
  try {
    const res = await fetch(
      new Request(new URL(url(), location.origin), { credentials: 'same-origin', signal: c.signal }),
    )
    if (!res.ok) {
      let body: ApiError | undefined
      try {
        body = (await res.json()) as ApiError
      } catch {
        body = undefined
      }
      error.value = errorMessage(toApiError(body), t, te)
      return
    }
    const size = Number(res.headers.get('Content-Length'))
    if (size > MAX_PREVIEW) {
      tooLarge.value = size
      c.abort()
      return
    }
    const blob = await res.blob()
    if (c.signal.aborted) return
    if (kind.value === 'text') text.value = (await blob.slice(0, 256 * 1024).text()) || t('preview.empty')
    else blobUrl.value = URL.createObjectURL(blob)
  } catch (e) {
    if (!c.signal.aborted) error.value = errorMessage(toApiError(e), t, te)
  } finally {
    if (ctrl === c) loading.value = false
  }
}

watch(
  () => props.source,
  (s) => {
    version.value = s?.kind === 'scrub' ? (s.versions[0] ?? 'current') : 'current'
    void load()
  },
  { immediate: true },
)
watch(version, () => void load())
onBeforeUnmount(reset)

const versions = computed(() => {
  const s = props.source
  if (s?.kind !== 'scrub') return []
  return s.versions.map((v) => ({
    value: v,
    label: v === 'current' ? t('preview.current') : t('preview.baseline', { label: s.baselineLabel ?? '' }),
    test: `version-${v}`,
  }))
})

function download() {
  const a = document.createElement('a')
  a.href = url(true)
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}
// 图片解码失败：文件坏了，或浏览器不支持这种格式（例如 Chrome 里的 HEIC）
const broken = ref(false)
watch(blobUrl, () => (broken.value = false))
</script>

<template>
  <NModal
    :show="!!source"
    preset="card"
    :title="name"
    class="preview-dialog"
    data-test="preview-dialog"
    @update:show="(v: boolean) => !v && (reset(), emit('close'))"
  >
    <div v-if="source" class="body">
      <div class="eb-mono eb-muted path">{{ source.path }}</div>
      <SegmentedControl
        v-if="versions.length > 1"
        v-model="version"
        :options="versions"
        :label="t('preview.version')"
      />
      <div class="stage">
        <NSpin v-if="loading" size="small" />
        <NAlert v-else-if="error" type="error" :show-icon="false" data-test="preview-error">{{
          error
        }}</NAlert>
        <div v-else-if="kind === 'pdf'" class="note">
          <a class="eb-link" :href="url()" target="_blank" rel="noopener" data-test="preview-pdf">{{
            t('preview.openPdf')
          }}</a>
        </div>
        <div v-else-if="kind === 'other'" class="eb-muted note" data-test="preview-unsupported">
          {{ t('preview.unsupported') }}
        </div>
        <div v-else-if="tooLarge" class="eb-muted note">
          {{ t('preview.tooLarge', { size: formatBytes(tooLarge) }) }}
        </div>
        <template v-else-if="blobUrl">
          <template v-if="kind === 'image'">
            <img
              v-show="!broken"
              :src="blobUrl"
              :alt="name"
              data-test="preview-image"
              @error="broken = true"
            />
            <NAlert v-if="broken" type="warning" :show-icon="false" data-test="preview-broken">{{
              t('preview.broken')
            }}</NAlert>
          </template>
          <video v-else-if="kind === 'video'" :src="blobUrl" controls />
          <audio v-else-if="kind === 'audio'" :src="blobUrl" controls />
        </template>
        <pre v-else-if="text" class="text">{{ text }}</pre>
      </div>
    </div>
    <template #footer>
      <div class="foot">
        <NButton data-test="preview-download" @click="download">{{ t('preview.download') }}</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.path {
  font-size: 12px;
  word-break: break-all;
}
.stage {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 160px;
  max-height: 70vh;
  overflow: auto;
  background: var(--eb-field);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
}
.stage img,
.stage video {
  display: block;
  max-width: 100%;
  max-height: 68vh;
  object-fit: contain;
}
.stage audio {
  width: 90%;
}
.note {
  padding: 24px;
  font-size: 13px;
  text-align: center;
}
.text {
  align-self: stretch;
  margin: 0;
  padding: 12px;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-all;
}
.foot {
  display: flex;
  justify-content: flex-end;
}
</style>

<style>
.preview-dialog {
  width: min(860px, calc(100vw - 32px));
}
</style>
