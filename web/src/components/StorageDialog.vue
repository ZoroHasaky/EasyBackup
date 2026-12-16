<script setup lang="ts">
import { NAlert, NButton, NForm, NFormItem, NInput, NInputNumber, NModal, NSelect, useDialog } from 'naive-ui'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import AppIcon from '@/components/ui/AppIcon.vue'
import type { IconName } from '@/icons/material'

type Storage = components['schemas']['Storage']
type StorageInput = components['schemas']['StorageInput']
type StorageType = components['schemas']['StorageType']
type S3Preset = NonNullable<components['schemas']['S3Config']['preset']>
type TestResult = components['schemas']['TestResult']

// 新建和编辑存储（docs/04 §2.9）：先选类型（新建时），再填对应的表单，带“测试连接”。
// 测试没有通过时仍然可以保存，但要确认一次。敏感字段不回显，编辑时留空表示保持原值。
const props = defineProps<{ show: boolean; storage?: Storage }>()
const emit = defineEmits<{ 'update:show': [boolean]; saved: [Storage] }>()
const { t, te } = useI18n()
const dialogs = useDialog()

const editing = computed(() => !!props.storage)
const type = ref<StorageType>()
const form = reactive({
  name: '',
  basePath: '',
  proxy: '',
  tpsLimit: 0,
  preset: 'aws' as S3Preset,
  endpoint: '',
  region: '',
  bucket: '',
  accessKey: '',
  secretKey: '',
  bucketLookup: '' as '' | 'auto' | 'dns' | 'path',
  url: '',
  vendor: 'other',
  user: '',
  password: '',
  rcloneConfig: '',
})
const busy = ref(false)
const testing = ref(false)
const test = ref<TestResult>()
const error = ref('')
const errorField = ref('')

const types: { value: StorageType; icon: IconName }[] = [
  { value: 's3', icon: 'cloud' },
  { value: 'webdav', icon: 'folder' },
  { value: 'openlist', icon: 'folder_open' },
  { value: 'rclone', icon: 'settings_backup_restore' },
]
const presets: S3Preset[] = ['aws', 'aliyun', 'tencent', 'r2', 'b2', 'minio', 'custom']
const presetOptions = computed(() => presets.map((p) => ({ value: p, label: t(`storages.s3.presets.${p}`) })))
const lookupOptions = computed(() => [
  { value: '', label: t('storages.s3.lookupByPreset') },
  { value: 'auto', label: 'auto' },
  { value: 'dns', label: 'dns' },
  { value: 'path', label: 'path' },
])
const vendorOptions = [
  'other',
  'nextcloud',
  'owncloud',
  'sharepoint',
  'sharepoint-ntlm',
  'fastmail',
  'infinitescale',
  'rclone',
].map((v) => ({ value: v, label: v }))
const usesRclone = computed(() => type.value !== 's3')

watch(
  () => props.show,
  (open) => {
    if (!open) return
    const s = props.storage
    type.value = s?.type
    Object.assign(form, {
      name: s?.name ?? '',
      basePath: s?.basePath ?? '',
      proxy: s?.proxy ?? '',
      tpsLimit: s?.tpsLimit ?? 0,
      preset: s?.s3?.preset ?? 'aws',
      endpoint: s?.s3?.endpoint ?? '',
      region: s?.s3?.region ?? '',
      bucket: s?.s3?.bucket ?? '',
      accessKey: s?.s3?.accessKey ?? '',
      bucketLookup: s?.s3?.bucketLookup ?? '',
      url: s?.webdav?.url ?? '',
      vendor: s?.webdav?.vendor ?? 'other',
      user: s?.webdav?.user ?? '',
      secretKey: '',
      password: '',
      rcloneConfig: '',
    })
    test.value = undefined
    error.value = ''
    errorField.value = ''
  },
)

function input(): StorageInput {
  const body: StorageInput = {
    name: form.name.trim(),
    type: type.value!,
    basePath: form.basePath.trim(),
    proxy: form.proxy.trim(),
    tpsLimit: usesRclone.value ? form.tpsLimit || 0 : 0,
  }
  if (type.value === 's3') {
    body.s3 = {
      preset: form.preset,
      endpoint: form.endpoint.trim(),
      region: form.region.trim(),
      bucket: form.bucket.trim(),
      accessKey: form.accessKey.trim(),
      bucketLookup: form.bucketLookup || undefined,
    }
    if (form.secretKey) body.secretKey = form.secretKey
  } else if (type.value === 'webdav' || type.value === 'openlist') {
    body.webdav = { url: form.url.trim(), vendor: form.vendor as never, user: form.user.trim() }
    if (form.password) body.password = form.password
  } else if (type.value === 'rclone' && form.rcloneConfig.trim()) {
    body.rcloneConfig = form.rcloneConfig
  }
  return body
}

function showError(e: unknown) {
  const err = toApiError(e)
  errorField.value = String(err.details?.field ?? '')
  error.value = errorMessage(err, t, te)
}

async function runTest(): Promise<TestResult | undefined> {
  testing.value = true
  error.value = ''
  errorField.value = ''
  test.value = undefined
  try {
    const body = { ...input(), storageId: props.storage?.id }
    const { data, error: e } = await api.POST('/storages/test', { body })
    if (e || !data) throw toApiError(e)
    test.value = data
    return data
  } catch (e) {
    showError(e)
    return undefined
  } finally {
    testing.value = false
  }
}

async function persist() {
  busy.value = true
  error.value = ''
  try {
    const body = input()
    const res = props.storage
      ? await api.PUT('/storages/{id}', { params: { path: { id: props.storage.id } }, body })
      : await api.POST('/storages', { body })
    if (res.error || !res.data) throw toApiError(res.error)
    emit('saved', res.data)
    emit('update:show', false)
  } catch (e) {
    showError(e)
  } finally {
    busy.value = false
  }
}

// 保存前先测试；测试没有通过时确认一次（docs/04 §2.9）
async function save() {
  const result = test.value ?? (await runTest())
  if (!result) return
  if (result.ok) return persist()
  dialogs.warning({
    title: t('storages.saveAnywayTitle'),
    content: t('storages.saveAnywayBody'),
    positiveText: t('storages.saveAnyway'),
    negativeText: t('common.cancel'),
    onPositiveClick: () => persist(),
  })
}

// 表单改动后，之前的测试结果作废
watch(form, () => (test.value = undefined), { deep: true })

const title = computed(() => (editing.value ? t('storages.editTitle') : t('storages.addTitle')))
const fieldError = (f: string) => (errorField.value === f ? 'error' : undefined)
const secretPlaceholder = computed(() => (editing.value ? t('storages.keepSecret') : ''))
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="title"
    class="storage-dialog"
    :mask-closable="false"
    data-test="storage-dialog"
    @update:show="emit('update:show', $event)"
  >
    <!-- 新建时先选类型 -->
    <div v-if="!type" class="types">
      <button
        v-for="o in types"
        :key="o.value"
        type="button"
        class="type"
        :data-test="`type-${o.value}`"
        @click="type = o.value"
      >
        <span class="type-icon"><AppIcon :name="o.icon" :size="22" /></span>
        <span class="type-text">
          <strong>{{ t(`storages.types.${o.value}`) }}</strong>
          <span class="eb-muted">{{ t(`storages.typeHelp.${o.value}`) }}</span>
        </span>
        <AppIcon name="chevron_right" :size="18" class="eb-muted" />
      </button>
    </div>

    <NForm v-else :show-feedback="false" class="form" @submit.prevent="save">
      <div class="type-line">
        <span class="eb-spill">{{ t(`storages.types.${type}`) }}</span>
        <button v-if="!editing" type="button" class="eb-link" @click="type = undefined">
          {{ t('storages.changeType') }}
        </button>
      </div>

      <NAlert
        v-if="type === 'openlist'"
        type="info"
        :show-icon="false"
        class="guide"
        data-test="openlist-guide"
      >
        <div class="guide-title">{{ t('storages.openlist.guideTitle') }}</div>
        <ol>
          <li>{{ t('storages.openlist.step1') }}</li>
          <li>{{ t('storages.openlist.step2') }}</li>
          <li>{{ t('storages.openlist.step3') }}</li>
          <li>{{ t('storages.openlist.step4') }}</li>
        </ol>
        <p class="guide-note">{{ t('storages.openlist.note') }}</p>
      </NAlert>
      <NAlert v-if="type === 'rclone'" type="info" :show-icon="false" class="guide" data-test="rclone-guide">
        <div class="guide-title">{{ t('storages.rclone.guideTitle') }}</div>
        <ol>
          <li>{{ t('storages.rclone.step1') }}</li>
          <li>{{ t('storages.rclone.step2') }} <code>rclone config</code></li>
          <li>
            {{ t('storages.rclone.step3') }}
            <code>rclone config show &lt;{{ t('storages.rclone.remoteName') }}&gt;</code>
          </li>
          <li>{{ t('storages.rclone.step4') }}</li>
        </ol>
        <details class="providers" data-test="rclone-providers">
          <summary>{{ t('storages.rclone.providers') }}</summary>
          <ul>
            <li>{{ t('storages.rclone.onedrive') }}</li>
            <li>{{ t('storages.rclone.drive') }}</li>
            <li>{{ t('storages.rclone.dropbox') }}</li>
          </ul>
        </details>
        <p class="guide-note">{{ t('storages.rclone.tokenNote') }}</p>
      </NAlert>

      <NFormItem :label="t('storages.name')">
        <NInput v-model:value="form.name" :maxlength="64" data-test="name" :status="fieldError('name')" />
      </NFormItem>

      <template v-if="type === 's3'">
        <div class="grid-2">
          <NFormItem :label="t('storages.s3.preset')">
            <NSelect v-model:value="form.preset" :options="presetOptions" data-test="preset" />
          </NFormItem>
          <NFormItem :label="t('storages.s3.endpoint')">
            <NInput
              v-model:value="form.endpoint"
              :placeholder="t(`storages.s3.endpointExample.${form.preset}`)"
              data-test="endpoint"
              :status="fieldError('endpoint')"
            />
          </NFormItem>
          <NFormItem :label="t('storages.s3.region')">
            <NInput v-model:value="form.region" data-test="region" />
          </NFormItem>
          <NFormItem :label="t('storages.s3.bucket')">
            <NInput v-model:value="form.bucket" data-test="bucket" :status="fieldError('bucket')" />
          </NFormItem>
          <NFormItem :label="t('storages.s3.accessKey')">
            <NInput
              v-model:value="form.accessKey"
              :input-props="{ autocomplete: 'off', spellcheck: false }"
              data-test="access-key"
              :status="fieldError('accessKey')"
            />
          </NFormItem>
          <NFormItem :label="t('storages.s3.secretKey')">
            <NInput
              v-model:value="form.secretKey"
              type="password"
              show-password-on="click"
              :placeholder="secretPlaceholder"
              :input-props="{ autocomplete: 'new-password' }"
              data-test="secret-key"
              :status="fieldError('secretKey')"
            />
          </NFormItem>
        </div>
        <NFormItem :label="t('storages.s3.bucketLookup')">
          <NSelect v-model:value="form.bucketLookup" :options="lookupOptions" class="narrow" />
        </NFormItem>
      </template>

      <template v-if="type === 'webdav' || type === 'openlist'">
        <NFormItem :label="t('storages.webdav.url')">
          <NInput
            v-model:value="form.url"
            :placeholder="type === 'openlist' ? 'http://openlist:5244/dav' : 'https://dav.jianguoyun.com/dav'"
            data-test="url"
            :status="fieldError('url')"
          />
        </NFormItem>
        <div class="grid-2">
          <NFormItem :label="t('storages.webdav.user')">
            <NInput
              v-model:value="form.user"
              :input-props="{ autocomplete: 'off', spellcheck: false }"
              data-test="user"
            />
          </NFormItem>
          <NFormItem :label="t('storages.webdav.password')">
            <NInput
              v-model:value="form.password"
              type="password"
              show-password-on="click"
              :placeholder="secretPlaceholder"
              :input-props="{ autocomplete: 'new-password' }"
              data-test="password"
            />
          </NFormItem>
        </div>
        <NFormItem v-if="type === 'webdav'" :label="t('storages.webdav.vendor')">
          <NSelect v-model:value="form.vendor" :options="vendorOptions" class="narrow" />
        </NFormItem>
      </template>

      <NFormItem v-if="type === 'rclone'" :label="t('storages.rclone.config')">
        <NInput
          v-model:value="form.rcloneConfig"
          type="textarea"
          :autosize="{ minRows: 6, maxRows: 14 }"
          :placeholder="
            editing
              ? t('storages.rclone.keepConfig', { type: storage?.rcloneType })
              : '[onedrive]\ntype = onedrive\ntoken = {...}'
          "
          class="mono"
          data-test="rclone-config"
          :status="fieldError('rclone')"
        />
      </NFormItem>

      <div class="grid-2">
        <NFormItem :label="t('storages.basePath')">
          <NInput
            v-model:value="form.basePath"
            :placeholder="
              type === 'openlist' ? t('storages.openlist.basePathHelp') : t('storages.basePathHelp')
            "
            data-test="base-path"
            :status="fieldError('basePath')"
          />
        </NFormItem>
        <NFormItem :label="t('storages.proxy')">
          <NInput
            v-model:value="form.proxy"
            placeholder="http://192.168.1.2:7890"
            data-test="proxy"
            :status="fieldError('proxy')"
          />
        </NFormItem>
      </div>
      <NFormItem v-if="usesRclone" :label="t('storages.tpsLimit')">
        <div class="row">
          <NInputNumber
            v-model:value="form.tpsLimit"
            :min="0"
            :max="1000"
            :step="1"
            class="narrow"
            data-test="tps"
          />
          <span class="eb-muted help">{{ t('storages.tpsHelp') }}</span>
        </div>
      </NFormItem>

      <NAlert v-if="test" :type="test.ok ? 'success' : 'error'" class="result" data-test="test-result">
        <template v-if="test.ok">{{ t('storages.testOk', { ms: test.durationMs }) }}</template>
        <template v-else>
          <div>{{ t('storages.testFailed') }}</div>
          <pre class="message">{{ test.message }}</pre>
        </template>
      </NAlert>
      <NAlert v-if="error" type="error" class="result" data-test="error">{{ error }}</NAlert>
    </NForm>

    <template v-if="type" #footer>
      <div class="footer">
        <NButton :loading="testing" :disabled="busy" data-test="test" @click="runTest">
          <template #icon><AppIcon name="sync" :size="18" /></template>
          {{ t('storages.test') }}
        </NButton>
        <span class="eb-grow" />
        <NButton @click="emit('update:show', false)">{{ t('common.cancel') }}</NButton>
        <NButton type="primary" :loading="busy" :disabled="testing" data-test="save" @click="save">
          {{ t('common.save') }}
        </NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.types {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.type {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 14px 16px;
  font: inherit;
  text-align: left;
  color: var(--eb-text);
  background: var(--eb-surface);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
  cursor: pointer;
}
.type:hover {
  border-color: var(--eb-primary);
  background: var(--eb-surface-subtle);
}
.type-icon {
  display: grid;
  place-items: center;
  width: 42px;
  height: 42px;
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
  border-radius: 12px;
}
.type-text {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.type-text .eb-muted {
  font-size: 12px;
}
.form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.type-line {
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 13px;
}
.grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 14px 12px;
}
.narrow {
  width: 220px;
}
.row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
}
.help {
  font-size: 12px;
}
.guide ol {
  margin: 6px 0 0;
  padding-left: 18px;
  line-height: 1.7;
}
.guide-title {
  font-weight: 600;
}
.guide-note {
  margin: 8px 0 0;
  font-size: 12px;
  line-height: 1.6;
}
.providers {
  margin-top: 6px;
}
.providers summary {
  cursor: pointer;
  font-weight: 500;
}
.providers ul {
  margin: 4px 0 0;
  padding-left: 18px;
  line-height: 1.7;
}
.guide code,
.mono :deep(textarea) {
  font-family: var(--eb-mono);
  font-size: 12px;
}
.message {
  margin: 6px 0 0;
  font-family: var(--eb-mono);
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}
.footer {
  display: flex;
  align-items: center;
  gap: 8px;
}
@media (max-width: 640px) {
  .grid-2 {
    grid-template-columns: 1fr;
  }
}
</style>

<style>
.storage-dialog {
  width: min(720px, calc(100vw - 32px));
}
</style>
