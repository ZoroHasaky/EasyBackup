<script setup lang="ts">
import {
  NAlert,
  NButton,
  NForm,
  NFormItem,
  NInput,
  NModal,
  NSelect,
  NSpin,
  NStep,
  NSteps,
  useDialog,
} from 'naive-ui'
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import RecoveryKitForm from '@/components/RecoveryKitForm.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { useLiveStore } from '@/stores/live'

type Storage = components['schemas']['Storage']
type Repository = components['schemas']['Repository']
type Probe = components['schemas']['RepositoryProbe']
type Run = components['schemas']['Run']

// 新建仓库（docs/04 §2.8）：
//   1. 选择存储和仓库路径；2. 密码：系统生成或自己填写；
//   3. 检查并初始化：显示这是新仓库还是已有仓库，然后逐项显示初始化和自检的进展；
//   4. 下载恢复凭据。没有下载就关闭时再提醒一次。
const props = defineProps<{ show: boolean; storages: Storage[] }>()
const emit = defineEmits<{ 'update:show': [boolean]; created: [Repository]; addStorage: [] }>()
const { t, te } = useI18n()
const dialogs = useDialog()
const live = useLiveStore()

const step = ref(1)
const form = reactive({ name: '', storageId: '' as string | null, path: '', password: '', generated: true })
const probe = ref<Probe>()
const probing = ref(false)
const creating = ref(false)
const error = ref('')
const repo = ref<Repository>()
const createdNew = ref(false)
const selftest = ref<Run>()
const selftestStep = ref('')
const kitDownloaded = ref(false)

const storageOptions = computed(() =>
  props.storages.map((s) => ({ value: s.id, label: `${s.name} · ${s.summary}` })),
)
const storage = computed(() => props.storages.find((s) => s.id === form.storageId))

async function newPassword() {
  const { data } = await api.GET('/repositories/password')
  if (data) form.password = data.password
}

watch(
  () => props.show,
  (open) => {
    if (!open) return
    step.value = 1
    Object.assign(form, {
      name: '',
      storageId: props.storages[0]?.id ?? null,
      path: '',
      password: '',
      generated: true,
    })
    probe.value = undefined
    error.value = ''
    repo.value = undefined
    selftest.value = undefined
    selftestStep.value = ''
    kitDownloaded.value = false
    void newPassword()
  },
)

// 自检的进展从实时推送里取
const off = live.on((e) => {
  const id = selftest.value?.id
  if (!id) return
  if (e.type === 'run.updated' && e.data.id === id) selftest.value = e.data
  if (e.type === 'run.progress' && e.data.id === id && typeof e.data.step === 'string')
    selftestStep.value = e.data.step
})
onBeforeUnmount(off)

function validStep1(): string {
  if (!form.name.trim()) return t('repositories.nameRequired')
  if (!form.storageId) return t('repositories.storageRequired')
  if (!form.path.trim()) return t('repositories.pathRequired')
  return ''
}

function next1() {
  error.value = validStep1()
  if (!error.value) step.value = 2
}

async function next2() {
  error.value = ''
  if ([...form.password].length < 8) {
    error.value = t('repositories.passwordTooShort')
    return
  }
  step.value = 3
  await runProbe()
}

async function runProbe() {
  probing.value = true
  probe.value = undefined
  error.value = ''
  try {
    const { data, error: e } = await api.POST('/repositories/probe', {
      body: { storageId: form.storageId!, path: form.path.trim(), password: form.password },
    })
    if (e || !data) throw toApiError(e)
    probe.value = data
  } catch (e) {
    error.value = errorMessage(toApiError(e), t, te)
  } finally {
    probing.value = false
  }
}

async function create() {
  creating.value = true
  error.value = ''
  try {
    const { data, error: e } = await api.POST('/repositories', {
      body: {
        name: form.name.trim(),
        storageId: form.storageId!,
        path: form.path.trim(),
        password: form.password,
        selftest: true,
      },
    })
    if (e || !data) throw toApiError(e)
    repo.value = data.repository
    createdNew.value = data.created
    emit('created', data.repository)
    if (data.selftestRunId) {
      const r = await api.GET('/runs/{id}', { params: { path: { id: data.selftestRunId } } })
      selftest.value = r.data
    }
  } catch (e) {
    error.value = errorMessage(toApiError(e), t, te)
  } finally {
    creating.value = false
  }
}

const selftestDone = computed(
  () => !!selftest.value && !['queued', 'running'].includes(selftest.value.status),
)
const selftestSteps = computed(() => {
  const done =
    (selftest.value?.summary?.steps as { name: string; ok: boolean; message?: string }[] | undefined) ?? []
  return ['backup', 'restore', 'forget'].map((name) => {
    const d = done.find((s) => s.name === name)
    const state = d
      ? d.ok
        ? 'ok'
        : 'bad'
      : selftestStep.value === name && !selftestDone.value
        ? 'run'
        : 'wait'
    return { name, state, message: d?.message }
  })
})

function close() {
  // 仓库已经建好、还没有下载恢复凭据时再提醒一次（docs/04 §2.8）
  if (repo.value && !kitDownloaded.value) {
    dialogs.warning({
      title: t('repositories.kitReminderTitle'),
      content: t('repositories.kitReminderBody'),
      positiveText: t('repositories.closeAnyway'),
      negativeText: t('repositories.downloadKit'),
      onPositiveClick: () => emit('update:show', false),
      onNegativeClick: () => {
        step.value = 4
      },
    })
    return
  }
  emit('update:show', false)
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="t('repositories.addTitle')"
    class="repo-dialog"
    :mask-closable="false"
    data-test="repo-dialog"
    @update:show="(v: boolean) => (v ? emit('update:show', true) : close())"
  >
    <NSteps :current="step" size="small" class="steps">
      <NStep :title="t('repositories.steps.location')" />
      <NStep :title="t('repositories.steps.password')" />
      <NStep :title="t('repositories.steps.init')" />
      <NStep :title="t('repositories.steps.kit')" />
    </NSteps>

    <!-- 1. 存储和路径 -->
    <NForm v-if="step === 1" :show-feedback="false" class="form" @submit.prevent="next1">
      <template v-if="storages.length === 0">
        <NAlert type="info" :show-icon="false">
          {{ t('repositories.noStorage') }}
          <NButton text type="primary" @click="emit('addStorage')">{{ t('storages.add') }}</NButton>
        </NAlert>
      </template>
      <template v-else>
        <NFormItem :label="t('repositories.name')">
          <NInput
            v-model:value="form.name"
            :maxlength="64"
            :placeholder="t('repositories.namePlaceholder')"
            data-test="repo-name"
          />
        </NFormItem>
        <NFormItem :label="t('repositories.storage')">
          <NSelect v-model:value="form.storageId" :options="storageOptions" data-test="repo-storage" />
        </NFormItem>
        <NFormItem :label="t('repositories.path')">
          <NInput
            v-model:value="form.path"
            :placeholder="t('repositories.pathPlaceholder')"
            data-test="repo-path"
          />
        </NFormItem>
        <p class="eb-muted help">{{ t('repositories.pathHelp', { base: storage?.basePath || '/' }) }}</p>
      </template>
    </NForm>

    <!-- 2. 密码 -->
    <NForm v-else-if="step === 2" :show-feedback="false" class="form" @submit.prevent="next2">
      <NAlert type="warning" :title="t('repositories.passwordWarningTitle')" data-test="password-warning">
        {{ t('repositories.passwordWarning') }}
      </NAlert>
      <NFormItem :label="t('repositories.password')">
        <div class="pw-row">
          <NInput
            v-model:value="form.password"
            type="password"
            show-password-on="click"
            class="eb-mono pw"
            :input-props="{ autocomplete: 'new-password', spellcheck: false }"
            data-test="repo-password"
          />
          <NButton @click="newPassword">
            <template #icon><AppIcon name="refresh" :size="18" /></template>
            {{ t('repositories.generate') }}
          </NButton>
        </div>
      </NFormItem>
      <p class="eb-muted help">{{ t('repositories.passwordHelp') }}</p>
    </NForm>

    <!-- 3. 检查并初始化 -->
    <div v-else-if="step === 3" class="form">
      <div v-if="probing" class="probing"><NSpin size="small" />{{ t('repositories.probing') }}</div>
      <template v-else-if="probe && !repo">
        <NAlert v-if="probe.state === 'empty'" type="info" data-test="probe-empty">{{
          t('repositories.probeEmpty')
        }}</NAlert>
        <NAlert v-else-if="probe.state === 'existing'" type="success" data-test="probe-existing">{{
          t('repositories.probeExisting')
        }}</NAlert>
        <NAlert v-else-if="probe.state === 'wrong_password'" type="error" data-test="probe-wrong-password">{{
          t('repositories.probeWrongPassword')
        }}</NAlert>
        <NAlert v-else type="error" data-test="probe-error">
          <div>{{ t('repositories.probeError') }}</div>
          <pre class="message">{{ probe.message }}</pre>
        </NAlert>
        <div class="kv">
          <span class="eb-muted">{{ t('repositories.url') }}</span>
          <code class="eb-mono">{{ probe.url }}</code>
        </div>
      </template>
      <template v-if="repo">
        <NAlert type="success" data-test="created">{{
          createdNew ? t('repositories.initialized') : t('repositories.connected')
        }}</NAlert>
        <div class="selftest" data-test="selftest">
          <div class="eb-section-label">{{ t('repositories.selftest') }}</div>
          <div v-for="s in selftestSteps" :key="s.name" class="st-row" :data-test="`selftest-${s.name}`">
            <span
              class="eb-dot"
              :class="{ success: s.state === 'ok', failed: s.state === 'bad', running: s.state === 'run' }"
            />
            <span>{{ t(`repositories.selftestSteps.${s.name}`) }}</span>
            <span v-if="s.message" class="st-msg">{{ s.message }}</span>
          </div>
          <NAlert v-if="selftestDone && selftest?.status === 'success'" type="success" :show-icon="false">{{
            t('repositories.selftestOk')
          }}</NAlert>
          <NAlert v-else-if="selftestDone" type="error" :show-icon="false" data-test="selftest-failed">
            {{ t('repositories.selftestFailed') }}
            <pre v-if="selftest?.error" class="message">{{ selftest.error }}</pre>
          </NAlert>
        </div>
      </template>
    </div>

    <!-- 4. 恢复凭据 -->
    <div v-else-if="step === 4 && repo" class="form">
      <RecoveryKitForm :repository="repo" @downloaded="kitDownloaded = true" />
    </div>

    <NAlert v-if="error" type="error" class="error" data-test="error">{{ error }}</NAlert>

    <template #footer>
      <div class="footer">
        <NButton v-if="step === 2 || (step === 3 && !repo)" :disabled="probing || creating" @click="step--">{{
          t('common.back')
        }}</NButton>
        <span class="eb-grow" />
        <NButton
          v-if="step === 1"
          type="primary"
          :disabled="storages.length === 0"
          data-test="next"
          @click="next1"
          >{{ t('common.next') }}</NButton
        >
        <NButton v-else-if="step === 2" type="primary" data-test="next" @click="next2">{{
          t('repositories.check')
        }}</NButton>
        <template v-else-if="step === 3 && !repo">
          <NButton
            v-if="probe?.state === 'error' || probe?.state === 'wrong_password'"
            :loading="probing"
            @click="runProbe"
            >{{ t('common.retry') }}</NButton
          >
          <NButton
            type="primary"
            :loading="creating"
            :disabled="probing || !probe || (probe.state !== 'empty' && probe.state !== 'existing')"
            data-test="create"
            @click="create"
            >{{
              probe?.state === 'existing' ? t('repositories.connect') : t('repositories.initialize')
            }}</NButton
          >
        </template>
        <NButton v-else-if="step === 3 && repo" type="primary" data-test="to-kit" @click="step = 4">{{
          t('common.next')
        }}</NButton>
        <NButton v-else-if="step === 4" type="primary" data-test="done" @click="close">{{
          t('repositories.done')
        }}</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.steps {
  margin-bottom: 20px;
}
.form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.help {
  margin: -6px 0 0;
  font-size: 12px;
}
.pw-row {
  display: flex;
  gap: 8px;
  width: 100%;
}
.pw {
  flex: 1;
}
.probing {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px;
  color: var(--eb-muted);
  background: var(--eb-field);
  border-radius: var(--eb-r-md);
}
.kv {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
}
.kv code {
  word-break: break-all;
}
.selftest {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 14px 16px;
  background: var(--eb-surface-subtle);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
}
.st-row {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}
.st-msg {
  font-size: 12px;
  color: var(--eb-danger);
}
.message {
  margin: 6px 0 0;
  font-family: var(--eb-mono);
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}
.error {
  margin-top: 14px;
  /* 连不上仓库时，restic 的报错和原因说明分段显示 */
  white-space: pre-line;
}
.footer {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>

<style>
.repo-dialog {
  width: min(640px, calc(100vw - 32px));
}
</style>
