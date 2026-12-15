<script setup lang="ts">
import { NAlert, NButton, NForm, NFormItem, NInput, NInputNumber, NModal, NSelect } from 'naive-ui'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import AppIcon from '@/components/ui/AppIcon.vue'
import { CHANNEL_ICONS, CHANNEL_TYPES } from '@/utils/notify'

type Channel = components['schemas']['NotifyChannel']
type ChannelInput = components['schemas']['NotifyChannelInput']
type ChannelType = components['schemas']['NotifyChannelType']
type TestResult = components['schemas']['TestResult']

// 新建和编辑通知渠道（docs/04 §2.10）：新建时先选类型，再填表单，带“发送测试”。
// 预设只是替用户填好地址格式（docs/03 §10.1）。敏感字段不回显，编辑时留空表示保持原值。
const props = defineProps<{ show: boolean; channel?: Channel }>()
const emit = defineEmits<{ 'update:show': [boolean]; saved: [Channel] }>()
const { t, te } = useI18n()

const editing = computed(() => !!props.channel)
const type = ref<ChannelType>()
const form = reactive({
  name: '',
  host: '',
  port: null as number | null,
  security: 'ssl' as 'ssl' | 'starttls' | 'none',
  username: '',
  password: '',
  from: '',
  to: '',
  url: '',
  signSecret: '',
  server: '',
  group: '',
  deviceKey: '',
  botToken: '',
  chatId: '',
  topic: '',
  token: '',
  method: 'POST',
  contentType: '',
  bodyTemplate: '',
  headers: '',
})
const busy = ref(false)
const testing = ref(false)
const test = ref<TestResult>()
const error = ref('')
const errorField = ref('')

const securityOptions = computed(() =>
  (['ssl', 'starttls', 'none'] as const).map((v) => ({ value: v, label: t(`notify.smtp.security.${v}`) })),
)
const methodOptions = ['POST', 'PUT'].map((v) => ({ value: v, label: v }))

watch(
  () => props.show,
  (open) => {
    if (!open) return
    const c = props.channel
    const cfg = c?.config ?? {}
    type.value = c?.type
    Object.assign(form, {
      name: c?.name ?? '',
      host: cfg.host ?? '',
      port: cfg.port ?? null,
      security: cfg.security ?? 'ssl',
      username: cfg.username ?? '',
      from: cfg.from ?? '',
      to: (cfg.to ?? []).join('\n'),
      server: cfg.server ?? '',
      group: cfg.group ?? '',
      chatId: cfg.chatId ?? '',
      method: cfg.method ?? 'POST',
      contentType: cfg.contentType ?? '',
      bodyTemplate: cfg.bodyTemplate ?? '',
      password: '',
      url: '',
      signSecret: '',
      deviceKey: '',
      botToken: '',
      topic: '',
      token: '',
      headers: '',
    })
    test.value = undefined
    error.value = ''
    errorField.value = ''
  },
)

/** 请求头每行一个，“名称: 值” */
function parseHeaders(text: string): Record<string, string> | undefined {
  const lines = text.split('\n').filter((l) => l.trim())
  if (!lines.length) return undefined
  const out: Record<string, string> = {}
  for (const l of lines) {
    const i = l.indexOf(':')
    if (i <= 0) out[l.trim()] = ''
    else out[l.slice(0, i).trim()] = l.slice(i + 1).trim()
  }
  return out
}

function input(): ChannelInput {
  const s = (v: string) => v.trim() || undefined
  const body: ChannelInput = {
    name: form.name.trim(),
    type: type.value!,
    enabled: props.channel?.enabled ?? true,
  }
  switch (type.value) {
    case 'smtp':
      body.config = {
        host: form.host.trim(),
        port: form.port ?? undefined,
        security: form.security,
        username: s(form.username),
        from: form.from.trim(),
        to: form.to
          .split(/[\n,;]/)
          .map((x) => x.trim())
          .filter(Boolean),
      }
      body.secret = { password: form.password || undefined }
      break
    case 'wecom':
    case 'dingtalk':
    case 'feishu':
      body.secret = { url: s(form.url), signSecret: s(form.signSecret) }
      break
    case 'bark':
      body.config = { server: s(form.server), group: s(form.group) }
      body.secret = { deviceKey: s(form.deviceKey) }
      break
    case 'telegram':
      body.config = { server: s(form.server), chatId: form.chatId.trim() }
      body.secret = { botToken: s(form.botToken) }
      break
    case 'ntfy':
      body.config = { server: s(form.server) }
      body.secret = { topic: s(form.topic), token: s(form.token) }
      break
    case 'webhook':
      body.config = {
        method: form.method,
        contentType: s(form.contentType),
        bodyTemplate: s(form.bodyTemplate),
      }
      body.secret = { url: s(form.url), headers: parseHeaders(form.headers) }
      break
  }
  return body
}

function showError(e: unknown) {
  const err = toApiError(e)
  errorField.value = String(err.details?.field ?? '')
  error.value = errorMessage(err, t, te)
}

async function runTest() {
  testing.value = true
  error.value = ''
  errorField.value = ''
  test.value = undefined
  try {
    const { data, error: e } = await api.POST('/notify/channels/test', {
      body: { ...input(), channelId: props.channel?.id },
    })
    if (e || !data) throw toApiError(e)
    test.value = data
  } catch (e) {
    showError(e)
  } finally {
    testing.value = false
  }
}

async function save() {
  busy.value = true
  error.value = ''
  errorField.value = ''
  try {
    const body = input()
    const res = props.channel
      ? await api.PUT('/notify/channels/{id}', { params: { path: { id: props.channel.id } }, body })
      : await api.POST('/notify/channels', { body })
    if (res.error || !res.data) throw toApiError(res.error)
    emit('saved', res.data)
    emit('update:show', false)
  } catch (e) {
    showError(e)
  } finally {
    busy.value = false
  }
}

// 表单改动后，之前的测试结果作废
watch(form, () => (test.value = undefined), { deep: true })

const title = computed(() => (editing.value ? t('notify.editTitle') : t('notify.addTitle')))
const fieldError = (f: string) => (errorField.value === f ? 'error' : undefined)
const isSet = (f: string) => props.channel?.secretSet.includes(f) ?? false
const keep = (f: string, placeholder = '') => (isSet(f) ? t('notify.keepSecret') : placeholder)
// 模板的写法里有花括号，不能直接写进文案（vue-i18n 会当成插值）
const bodyHelp = computed(() =>
  t('notify.webhook.bodyHelp', {
    fields: ['.Title', '.Text', '.Event', '.Level', '.Instance', '.Plan'].map((f) => `{{${f}}}`).join('、'),
    json: '{{json .Text}}',
  }),
)
const defaultPort = computed(() => ({ ssl: 465, starttls: 587, none: 25 })[form.security])
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="title"
    class="channel-dialog"
    :mask-closable="false"
    data-test="channel-dialog"
    @update:show="emit('update:show', $event)"
  >
    <!-- 新建时先选类型 -->
    <div v-if="!type" class="types">
      <button
        v-for="v in CHANNEL_TYPES"
        :key="v"
        type="button"
        class="type"
        :data-test="`type-${v}`"
        @click="type = v"
      >
        <span class="type-icon"><AppIcon :name="CHANNEL_ICONS[v]" :size="20" /></span>
        <span class="type-text">
          <strong>{{ t(`notify.types.${v}`) }}</strong>
          <span class="eb-muted">{{ t(`notify.typeHelp.${v}`) }}</span>
        </span>
      </button>
    </div>

    <NForm v-else :show-feedback="false" class="form" @submit.prevent="save">
      <div class="type-line">
        <span class="eb-spill">{{ t(`notify.types.${type}`) }}</span>
        <button v-if="!editing" type="button" class="eb-link" @click="type = undefined">
          {{ t('notify.changeType') }}
        </button>
      </div>

      <NFormItem :label="t('notify.name')">
        <NInput v-model:value="form.name" :maxlength="64" data-test="name" :status="fieldError('name')" />
      </NFormItem>

      <template v-if="type === 'smtp'">
        <div class="grid-3">
          <NFormItem :label="t('notify.smtp.host')" class="span-2">
            <NInput
              v-model:value="form.host"
              placeholder="smtp.qq.com"
              data-test="host"
              :status="fieldError('host')"
            />
          </NFormItem>
          <NFormItem :label="t('notify.smtp.port')">
            <NInputNumber
              v-model:value="form.port"
              :min="1"
              :max="65535"
              :show-button="false"
              :placeholder="String(defaultPort)"
              data-test="port"
              :status="fieldError('port')"
            />
          </NFormItem>
        </div>
        <NFormItem :label="t('notify.smtp.securityLabel')">
          <NSelect
            v-model:value="form.security"
            :options="securityOptions"
            class="narrow"
            data-test="security"
          />
        </NFormItem>
        <div class="grid-2">
          <NFormItem :label="t('notify.smtp.username')">
            <NInput
              v-model:value="form.username"
              :input-props="{ autocomplete: 'off', spellcheck: false }"
              data-test="username"
            />
          </NFormItem>
          <NFormItem :label="t('notify.smtp.password')">
            <NInput
              v-model:value="form.password"
              type="password"
              show-password-on="click"
              :placeholder="keep('password')"
              :input-props="{ autocomplete: 'new-password' }"
              data-test="password"
              :status="fieldError('password')"
            />
          </NFormItem>
        </div>
        <NFormItem :label="t('notify.smtp.from')">
          <NInput
            v-model:value="form.from"
            placeholder="EasyBackup <me@example.com>"
            data-test="from"
            :status="fieldError('from')"
          />
        </NFormItem>
        <NFormItem :label="t('notify.smtp.to')">
          <NInput
            v-model:value="form.to"
            type="textarea"
            :autosize="{ minRows: 2, maxRows: 6 }"
            :placeholder="t('notify.smtp.toHelp')"
            data-test="to"
            :status="fieldError('to')"
          />
        </NFormItem>
      </template>

      <template v-if="type === 'wecom' || type === 'dingtalk' || type === 'feishu' || type === 'webhook'">
        <NFormItem :label="t('notify.url')">
          <NInput
            v-model:value="form.url"
            :placeholder="keep('url', t(`notify.urlExample.${type}`))"
            :input-props="{ autocomplete: 'off', spellcheck: false }"
            data-test="url"
            :status="fieldError('url')"
          />
        </NFormItem>
      </template>
      <NFormItem v-if="type === 'dingtalk' || type === 'feishu'" :label="t(`notify.signSecret.${type}`)">
        <NInput
          v-model:value="form.signSecret"
          type="password"
          show-password-on="click"
          :placeholder="keep('signSecret', t('notify.optional'))"
          :input-props="{ autocomplete: 'new-password' }"
          data-test="sign-secret"
        />
      </NFormItem>

      <template v-if="type === 'bark' || type === 'telegram' || type === 'ntfy'">
        <NFormItem :label="t('notify.server')">
          <NInput
            v-model:value="form.server"
            :placeholder="t(`notify.serverDefault.${type}`)"
            data-test="server"
            :status="fieldError('server')"
          />
        </NFormItem>
      </template>
      <template v-if="type === 'bark'">
        <div class="grid-2">
          <NFormItem :label="t('notify.bark.deviceKey')">
            <NInput
              v-model:value="form.deviceKey"
              type="password"
              show-password-on="click"
              :placeholder="keep('deviceKey')"
              data-test="device-key"
              :status="fieldError('deviceKey')"
            />
          </NFormItem>
          <NFormItem :label="t('notify.bark.group')">
            <NInput v-model:value="form.group" placeholder="EasyBackup" data-test="group" />
          </NFormItem>
        </div>
      </template>
      <template v-if="type === 'telegram'">
        <div class="grid-2">
          <NFormItem :label="t('notify.telegram.botToken')">
            <NInput
              v-model:value="form.botToken"
              type="password"
              show-password-on="click"
              :placeholder="keep('botToken', '123456:ABC-DEF…')"
              data-test="bot-token"
              :status="fieldError('botToken')"
            />
          </NFormItem>
          <NFormItem :label="t('notify.telegram.chatId')">
            <NInput
              v-model:value="form.chatId"
              placeholder="-1001234567890"
              data-test="chat-id"
              :status="fieldError('chatId')"
            />
          </NFormItem>
        </div>
      </template>
      <template v-if="type === 'ntfy'">
        <div class="grid-2">
          <NFormItem :label="t('notify.ntfy.topic')">
            <NInput
              v-model:value="form.topic"
              type="password"
              show-password-on="click"
              :placeholder="keep('topic')"
              data-test="topic"
              :status="fieldError('topic')"
            />
          </NFormItem>
          <NFormItem :label="t('notify.ntfy.token')">
            <NInput
              v-model:value="form.token"
              type="password"
              show-password-on="click"
              :placeholder="keep('token', t('notify.optional'))"
              data-test="token"
            />
          </NFormItem>
        </div>
        <p class="eb-muted help">{{ t('notify.ntfy.help') }}</p>
      </template>

      <template v-if="type === 'webhook'">
        <div class="grid-2">
          <NFormItem :label="t('notify.webhook.method')">
            <NSelect v-model:value="form.method" :options="methodOptions" data-test="method" />
          </NFormItem>
          <NFormItem :label="t('notify.webhook.contentType')">
            <NInput
              v-model:value="form.contentType"
              placeholder="application/json"
              data-test="content-type"
            />
          </NFormItem>
        </div>
        <NFormItem :label="t('notify.webhook.headers')">
          <NInput
            v-model:value="form.headers"
            type="textarea"
            :autosize="{ minRows: 2, maxRows: 6 }"
            :placeholder="isSet('headers') ? t('notify.keepHeaders') : 'Authorization: Bearer …'"
            class="mono"
            data-test="headers"
            :status="fieldError('headers')"
          />
        </NFormItem>
        <NFormItem :label="t('notify.webhook.body')">
          <NInput
            v-model:value="form.bodyTemplate"
            type="textarea"
            :autosize="{ minRows: 3, maxRows: 10 }"
            :placeholder="t('notify.webhook.bodyDefault')"
            class="mono"
            data-test="body-template"
            :status="fieldError('bodyTemplate')"
          />
        </NFormItem>
        <p class="eb-muted help">
          {{ bodyHelp }}
        </p>
      </template>

      <NAlert v-if="test" :type="test.ok ? 'success' : 'error'" data-test="test-result">
        <template v-if="test.ok">{{ t('notify.testOk', { ms: test.durationMs }) }}</template>
        <template v-else>
          <div>{{ t('notify.testFailed') }}</div>
          <pre class="message">{{ test.message }}</pre>
        </template>
      </NAlert>
      <NAlert v-if="error" type="error" data-test="error">{{ error }}</NAlert>
    </NForm>

    <template v-if="type" #footer>
      <div class="footer">
        <NButton :loading="testing" :disabled="busy" data-test="test" @click="runTest">
          <template #icon><AppIcon name="notifications" :size="18" /></template>
          {{ t('notify.test') }}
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
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
}
.type {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 14px;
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
  flex: none;
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
  border-radius: 11px;
}
.type-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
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
.grid-3 {
  display: grid;
  grid-template-columns: 1fr 1fr 1fr;
  gap: 14px 12px;
}
.span-2 {
  grid-column: span 2;
}
.narrow {
  width: 220px;
}
.help {
  margin: -6px 0 0;
  font-size: 12px;
  line-height: 1.6;
}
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
  .types,
  .grid-2,
  .grid-3 {
    grid-template-columns: 1fr;
  }
  .span-2 {
    grid-column: auto;
  }
}
</style>

<style>
.channel-dialog {
  width: min(680px, calc(100vw - 32px));
}
</style>
