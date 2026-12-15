<script setup lang="ts">
import { NAlert, NButton, NCheckbox, NModal, NSpin } from 'naive-ui'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatBytes, formatDateTime } from '@/utils/format'

type Snapshot = components['schemas']['Snapshot']
type RestorePlan = components['schemas']['RestorePlan']

// 恢复（docs/04 §2.6）：显示快照的时间和总大小；选择恢复到新目录（默认，显示目标路径和可用空间）
// 或恢复到原位置（红色提示条说明会覆盖现有文件，要求再确认一次）；可以勾选恢复后校验。
// 确认后跳到这次运行的详情页看进度。
const props = defineProps<{ snapshot?: Snapshot }>()
const emit = defineEmits<{ close: [] }>()
const { t, te } = useI18n()
const router = useRouter()

const plan = ref<RestorePlan>()
const loading = ref(false)
const error = ref('')
const target = ref<'new' | 'original'>('new')
const verify = ref(false)
const confirmed = ref(false)
const starting = ref(false)

watch(
  () => props.snapshot,
  async (sn) => {
    plan.value = undefined
    error.value = ''
    target.value = 'new'
    verify.value = false
    confirmed.value = false
    if (!sn) return
    loading.value = true
    const { data, error: e } = await api.GET('/repositories/{id}/snapshots/{sid}/restore', {
      params: { path: { id: sn.repositoryId, sid: sn.id } },
    })
    loading.value = false
    if (e || !data) error.value = errorMessage(toApiError(e), t, te)
    else plan.value = data
  },
  { immediate: true },
)

const targets = computed(() => [
  { value: 'new' as const, label: t('restore.toNew'), test: 'target-new' },
  { value: 'original' as const, label: t('restore.toOriginal'), test: 'target-original' },
])
const free = computed(() => (target.value === 'new' ? plan.value?.restoreFree : plan.value?.sourceFree) ?? -1)
const tight = computed(
  () => !!plan.value && free.value >= 0 && plan.value.totalSize > 0 && free.value < plan.value.totalSize,
)
const canStart = computed(() => {
  if (!plan.value || starting.value) return false
  if (target.value === 'original') return plan.value.sourcesWritable && confirmed.value
  return true
})

async function start() {
  if (!props.snapshot) return
  starting.value = true
  error.value = ''
  const { data, error: e } = await api.POST('/repositories/{id}/snapshots/{sid}/restore', {
    params: { path: { id: props.snapshot.repositoryId, sid: props.snapshot.id } },
    body: { target: target.value, verify: verify.value },
  })
  starting.value = false
  if (e || !data) {
    error.value = errorMessage(toApiError(e), t, te)
    return
  }
  emit('close')
  void router.push({ name: 'run', params: { id: data.id } })
}
</script>

<template>
  <NModal
    :show="!!snapshot"
    preset="card"
    :title="t('restore.title')"
    class="restore-dialog"
    data-test="restore-dialog"
    @update:show="(v: boolean) => !v && emit('close')"
  >
    <div v-if="loading" class="center"><NSpin size="small" /></div>
    <div v-else-if="plan" class="form">
      <dl class="kv">
        <dt>{{ t('restore.snapshot') }}</dt>
        <dd>
          <span class="eb-mono">{{ formatDateTime(plan.snapshot.time) }}</span>
          <span class="eb-muted eb-mono"> · {{ plan.snapshot.shortId }}</span>
        </dd>
        <dt>{{ t('restore.size') }}</dt>
        <dd class="eb-mono" data-test="restore-size">
          {{ plan.totalSize > 0 ? formatBytes(plan.totalSize) : t('restore.sizeUnknown') }}
        </dd>
      </dl>

      <div class="field">
        <span class="eb-muted label">{{ t('restore.target') }}</span>
        <SegmentedControl v-model="target" :options="targets" :label="t('restore.target')" />
      </div>
      <div v-if="target === 'new'" class="eb-muted help" data-test="new-target">
        {{ t('restore.toNewHelp', { path: plan.newTarget }) }}
      </div>
      <template v-else>
        <NAlert v-if="!plan.sourcesWritable" type="warning" :show-icon="false" data-test="original-read-only">
          {{ t('restore.originalReadOnly') }}
        </NAlert>
        <template v-else>
          <NAlert type="error" :show-icon="false" data-test="original-warning">{{
            t('restore.originalWarning')
          }}</NAlert>
          <NCheckbox v-model:checked="confirmed" data-test="confirm-original">{{
            t('restore.confirmOriginal')
          }}</NCheckbox>
        </template>
      </template>

      <div class="eb-muted help" data-test="free">
        {{ free >= 0 ? t('restore.free', { free: formatBytes(free) }) : t('restore.freeUnknown') }}
      </div>
      <NAlert v-if="tight" type="warning" :show-icon="false" data-test="not-enough">
        {{ t('restore.notEnough', { free: formatBytes(free), size: formatBytes(plan.totalSize) }) }}
      </NAlert>

      <label class="verify">
        <NCheckbox v-model:checked="verify" data-test="verify" />
        <span class="col">
          <span>{{ t('restore.verify') }}</span>
          <span class="eb-muted help">{{ t('restore.verifyHelp') }}</span>
        </span>
      </label>
    </div>
    <NAlert v-if="error" type="error" class="error" data-test="error">{{ error }}</NAlert>

    <template #footer>
      <div class="footer">
        <span class="eb-grow" />
        <NButton @click="emit('close')">{{ t('common.cancel') }}</NButton>
        <NButton
          :type="target === 'original' ? 'error' : 'primary'"
          :disabled="!canStart"
          :loading="starting"
          data-test="start-restore"
          @click="start"
          >{{ t('restore.start') }}</NButton
        >
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.center {
  display: grid;
  place-items: center;
  min-height: 120px;
}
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
  word-break: break-all;
}
.verify {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  font-size: 13px;
  cursor: pointer;
}
.col {
  display: flex;
  flex-direction: column;
  gap: 2px;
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
.restore-dialog {
  width: min(560px, calc(100vw - 32px));
}
</style>
