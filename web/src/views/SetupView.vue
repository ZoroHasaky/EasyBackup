<script setup lang="ts">
import { NAlert, NButton, NForm, NFormItem, NInput, NSpin, NStep, NSteps, useMessage } from 'naive-ui'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { api, toApiError, type ApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import BrandHeader from '@/components/BrandHeader.vue'
import CenteredCard from '@/components/CenteredCard.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { useSessionStore } from '@/stores/session'

// 初始化向导（docs/04 §2.11）：初始化码 → 管理员 → 实例。完成后服务端直接登录，进入概览。
const { t, te } = useI18n()
const router = useRouter()
const message = useMessage()
const session = useSessionStore()

const USERNAME = /^[a-z0-9][a-z0-9._-]{2,31}$/

const status = ref<components['schemas']['SetupStatus']>()
const loadError = ref('')
const step = ref(1)
const busy = ref(false)
const errors = ref<Record<number, string>>({})
const locked = ref(false)

const code = ref('')
const username = ref('')
const password = ref('')
const confirm = ref('')
const instanceName = ref('')

const normalizedCode = computed(() => code.value.toUpperCase().replace(/[^0-9A-Z]/g, ''))
const normalizedUsername = computed(() => username.value.trim().toLowerCase())
const sources = computed(() => status.value?.sources ?? [])

async function loadStatus() {
  loadError.value = ''
  try {
    const { data, error } = await api.GET('/setup/status')
    if (error || !data) throw toApiError(error)
    if (!data.setupRequired) {
      await session.loadInfo()
      await router.replace({ name: 'login' })
      return
    }
    status.value = data
    locked.value = !!data.codeLocked
    if (locked.value) errors.value[1] = t('errors.setup_code_locked')
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  }
}

onMounted(loadStatus)

function validate(n: number): string {
  if (n === 1 && normalizedCode.value.length !== 8) return t('setup.code.required')
  if (n === 2) {
    if (!USERNAME.test(normalizedUsername.value)) return t('errors.invalid_username')
    if ([...password.value].length < 8) return t('errors.weak_password.too_short')
    if (password.value.toLowerCase() === normalizedUsername.value)
      return t('errors.weak_password.same_as_username')
    if (password.value !== confirm.value) return t('setup.admin.mismatch')
  }
  if (n === 3 && [...instanceName.value.trim()].length > 32) return t('errors.instance_name')
  return ''
}

// 服务端返回的错误放回对应的步骤显示
function stepOf(e: ApiError): number {
  switch (e.code) {
    case 'setup_code_invalid':
    case 'setup_code_locked':
      return 1
    case 'invalid_username':
    case 'weak_password':
      return 2
    default:
      return 3
  }
}

function showError(e: ApiError) {
  if (e.code === 'setup_code_locked') locked.value = true
  const n = stepOf(e)
  errors.value[n] = errorMessage(e, t, te)
  step.value = n
}

// 第一步在服务端校验初始化码，输错时当场提示，不用等到最后一步
async function checkCode() {
  const err = validate(1)
  errors.value[1] = err
  if (err) return
  busy.value = true
  try {
    const { error, response } = await api.POST('/setup/verify-code', {
      body: { setupCode: normalizedCode.value },
    })
    if (error || !response.ok) throw toApiError(error)
    errors.value[1] = ''
    step.value = 2
  } catch (e) {
    const apiErr = toApiError(e)
    if (apiErr.code === 'already_setup') {
      await router.replace({ name: 'login' })
      return
    }
    showError(apiErr)
  } finally {
    busy.value = false
  }
}

function next() {
  const err = validate(step.value)
  errors.value[step.value] = err
  if (!err) step.value++
}

async function submit() {
  const err = validate(3)
  errors.value[3] = err
  if (err) return
  busy.value = true
  try {
    await session.setup({
      setupCode: normalizedCode.value,
      username: normalizedUsername.value,
      password: password.value,
      instanceName: instanceName.value.trim() || undefined,
    })
  } catch (e) {
    const apiErr = toApiError(e)
    if (apiErr.code === 'already_setup') {
      await router.replace({ name: 'login' })
      return
    }
    showError(apiErr)
    return
  } finally {
    busy.value = false
  }
  message.success(t('setup.done'))
  await router.replace({ name: 'overview' })
}
</script>

<template>
  <CenteredCard :width="500">
    <BrandHeader :title="t('setup.title')" :subtitle="t('setup.subtitle')" />
    <template v-if="loadError">
      <NAlert type="error" class="alert" data-test="load-error">{{ loadError }}</NAlert>
      <div class="actions">
        <NButton @click="loadStatus">{{ t('common.retry') }}</NButton>
      </div>
    </template>
    <div v-else-if="!status" class="loading"><NSpin /></div>
    <template v-else>
      <NSteps :current="step" size="small" class="steps">
        <NStep :title="t('setup.steps.code')" />
        <NStep :title="t('setup.steps.admin')" />
        <NStep :title="t('setup.steps.instance')" />
      </NSteps>
      <NAlert v-if="errors[step]" type="error" class="alert" data-test="error">{{ errors[step] }}</NAlert>

      <NForm v-show="step === 1" @submit.prevent="checkCode">
        <NFormItem :label="t('setup.code.label')" :show-feedback="false" class="item">
          <NInput
            v-model:value="code"
            size="large"
            :placeholder="t('setup.code.placeholder')"
            :maxlength="9"
            :disabled="locked"
            :input-props="{
              autocomplete: 'one-time-code',
              autocapitalize: 'characters',
              spellcheck: false,
            }"
            class="code"
            data-test="code"
          />
        </NFormItem>
        <div class="help">
          <p>{{ t('setup.code.help') }}</p>
          <code>docker exec easybackup easybackup setup-code</code>
        </div>
        <div class="actions">
          <NButton
            type="primary"
            size="large"
            attr-type="submit"
            :disabled="locked"
            :loading="busy && step === 1"
            data-test="next"
            >{{ t('common.next') }}</NButton
          >
        </div>
      </NForm>

      <NForm v-show="step === 2" @submit.prevent="next">
        <NFormItem :label="t('setup.admin.username')" :feedback="t('setup.admin.usernameHelp')" class="item">
          <NInput
            v-model:value="username"
            :input-props="{ autocomplete: 'username', autocapitalize: 'off', spellcheck: false }"
            data-test="username"
          />
        </NFormItem>
        <NFormItem :label="t('setup.admin.password')" :feedback="t('setup.admin.passwordHelp')" class="item">
          <NInput
            v-model:value="password"
            type="password"
            show-password-on="click"
            :input-props="{ autocomplete: 'new-password' }"
            data-test="password"
          />
        </NFormItem>
        <NFormItem :label="t('setup.admin.confirm')" :show-feedback="false" class="item">
          <NInput
            v-model:value="confirm"
            type="password"
            show-password-on="click"
            :input-props="{ autocomplete: 'new-password' }"
            data-test="confirm"
          />
        </NFormItem>
        <div class="actions">
          <NButton @click="step = 1">{{ t('common.back') }}</NButton>
          <NButton type="primary" attr-type="submit" data-test="next">{{ t('common.next') }}</NButton>
        </div>
      </NForm>

      <NForm v-show="step === 3" @submit.prevent="submit">
        <NFormItem :label="t('setup.instance.name')" :feedback="t('setup.instance.nameHelp')" class="item">
          <NInput
            v-model:value="instanceName"
            :placeholder="t('setup.instance.namePlaceholder')"
            :maxlength="32"
            data-test="instance-name"
          />
        </NFormItem>
        <NFormItem :label="t('setup.instance.timezone')" :show-feedback="false" class="item">
          <div class="box">
            <div class="box-head">
              <AppIcon name="schedule" :size="18" class="box-icon" />
              <code class="dir-code" data-test="timezone">{{ status.timezone }}</code>
            </div>
            <p class="box-help">{{ t('setup.instance.timezoneHelp') }}</p>
          </div>
        </NFormItem>
        <NFormItem :label="t('setup.instance.sources')" :show-feedback="false" class="item">
          <div class="box">
            <ul v-if="sources.length" class="dirs" data-test="sources">
              <li v-for="d in sources" :key="d.name">
                <AppIcon name="folder" :size="18" class="box-icon" />
                <code class="dir-code">{{ status.sourceRoot }}/{{ d.name }}</code>
                <span class="eb-spill" :class="d.readOnly ? 'ok' : 'warn'">{{
                  t(d.readOnly ? 'setup.instance.readOnly' : 'setup.instance.writable')
                }}</span>
              </li>
            </ul>
            <p class="box-help">{{ t('setup.instance.sourcesHelp', { root: status.sourceRoot }) }}</p>
          </div>
        </NFormItem>
        <NAlert v-if="!sources.length" type="warning" class="alert" data-test="no-sources">{{
          t('setup.instance.noSources', { root: status.sourceRoot })
        }}</NAlert>
        <NFormItem :label="t('setup.instance.restore')" :show-feedback="false" class="item">
          <div class="box">
            <div class="box-head">
              <AppIcon
                :name="status.restoreWritable ? 'check_circle' : 'warning'"
                :size="18"
                :class="status.restoreWritable ? 'ok-icon' : 'warn-icon'"
              />
              <span data-test="restore">{{
                t(status.restoreWritable ? 'setup.instance.restoreOk' : 'setup.instance.restoreNotWritable', {
                  root: status.restoreRoot,
                })
              }}</span>
            </div>
          </div>
        </NFormItem>
        <div class="actions">
          <NButton @click="step = 2">{{ t('common.back') }}</NButton>
          <NButton type="primary" attr-type="submit" :loading="busy" data-test="submit">{{
            t('setup.submit')
          }}</NButton>
        </div>
      </NForm>
    </template>
  </CenteredCard>
</template>

<style scoped>
.loading {
  display: flex;
  justify-content: center;
  padding: 28px;
}
.steps {
  margin-bottom: 22px;
}
.alert {
  margin-bottom: 16px;
}
.item {
  margin-bottom: 10px;
}
.code :deep(input) {
  font-family: var(--eb-mono);
  font-size: 16px;
  font-weight: 600;
  letter-spacing: 0.16em;
  text-transform: uppercase;
}
.help {
  margin: 8px 0 20px;
  padding: 12px 14px;
  color: var(--eb-muted);
  font-size: 12px;
  line-height: 1.65;
  background: var(--eb-field);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
}
.help p {
  margin: 0 0 6px;
}
.help code {
  display: block;
  padding: 6px 8px;
  font-family: var(--eb-mono);
  font-size: 12px;
  word-break: break-all;
  color: var(--eb-text);
  background: var(--eb-surface);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-sm);
}
.box {
  width: 100%;
  padding: 12px 14px;
  background: var(--eb-field);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
}
.box-head,
.dirs li {
  display: flex;
  align-items: center;
  gap: 8px;
}
.dirs {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.dirs .dir-code {
  flex: 1;
  min-width: 0;
}
.box-icon {
  color: var(--eb-primary-text);
}
.ok-icon {
  color: var(--eb-success);
}
.warn-icon {
  color: var(--eb-warning);
}
.dir-code {
  font-family: var(--eb-mono);
  font-size: 13px;
  font-weight: 600;
  word-break: break-all;
  color: var(--eb-text);
}
.box-help {
  margin: 6px 0 0;
  font-size: 12px;
  line-height: 1.6;
  color: var(--eb-muted);
}
.actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 12px;
}
</style>
