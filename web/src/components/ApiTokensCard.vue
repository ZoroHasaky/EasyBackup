<script setup lang="ts">
import { NAlert, NButton, NInput, NModal, useDialog, useMessage } from 'naive-ui'
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import { formatDateTime } from '@/utils/format'

type Token = components['schemas']['ApiToken']

// 系统页的 API 令牌（docs/03 §9、docs/04 §2.10）：列表、生成、吊销。
// 新令牌只在生成后的对话框里显示一次，关掉后再也看不到。
const props = defineProps<{ timeZone?: string }>()
const { t, te } = useI18n()
const message = useMessage()
const dialogs = useDialog()

const tokens = ref<Token[]>([])
const loadError = ref('')
const creating = ref(false)
const showCreate = ref(false)
const name = ref('')
const createError = ref('')
const created = ref('')
const tokenInput = ref<InstanceType<typeof NInput>>()

async function load() {
  loadError.value = ''
  const { data, error } = await api.GET('/tokens')
  if (error || !data) {
    loadError.value = errorMessage(toApiError(error), t, te)
    return
  }
  tokens.value = data
}
onMounted(load)

function openCreate() {
  name.value = ''
  createError.value = ''
  created.value = ''
  showCreate.value = true
}

async function create() {
  creating.value = true
  createError.value = ''
  try {
    const { data, error } = await api.POST('/tokens', { body: { name: name.value.trim() } })
    if (error || !data) throw toApiError(error)
    created.value = data.token
    await load()
  } catch (e) {
    createError.value = errorMessage(toApiError(e), t, te)
  } finally {
    creating.value = false
  }
}

// 经 http 访问局域网地址时浏览器不提供剪贴板接口，这时选中文字让用户自己复制
async function copy() {
  try {
    await navigator.clipboard.writeText(created.value)
    message.success(t('common.copied'))
  } catch {
    tokenInput.value?.select()
    message.info(t('tokens.copyManually'))
  }
}

function revoke(tk: Token) {
  dialogs.warning({
    title: t('tokens.revokeTitle'),
    content: t('tokens.revokeConfirm', { name: tk.name }),
    positiveText: t('tokens.revoke'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { error, response } = await api.DELETE('/tokens/{id}', { params: { path: { id: tk.id } } })
      if (error || !response.ok) {
        message.error(errorMessage(toApiError(error), t, te))
        return
      }
      message.success(t('tokens.revoked'))
      await load()
    },
  })
}

const origin = window.location.origin
const when = (ms: number) => formatDateTime(new Date(ms), props.timeZone)
</script>

<template>
  <section class="eb-card section-card" data-test="api-tokens">
    <div class="sc-head">
      <h3>{{ t('tokens.title') }}</h3>
      <NButton size="small" data-test="token-new" @click="openCreate">{{ t('tokens.new') }}</NButton>
    </div>
    <div class="sc-body">
      <NAlert v-if="loadError" type="error">{{ loadError }}</NAlert>
      <div v-else-if="tokens.length === 0" class="eb-muted empty" data-test="token-empty">
        {{ t('tokens.empty') }}
      </div>
      <div v-for="tk in tokens" :key="tk.id" class="row" :data-test="`token-${tk.name}`">
        <div class="main">
          <div class="name">{{ tk.name }}</div>
          <div class="eb-muted sub">
            <span class="eb-mono">{{ tk.prefix }}…</span>
            · {{ t('tokens.createdAt', { at: when(tk.createdAt) }) }} ·
            {{ tk.lastUsedAt ? t('tokens.lastUsed', { at: when(tk.lastUsedAt) }) : t('tokens.neverUsed') }}
          </div>
        </div>
        <NButton size="small" quaternary type="error" data-test="token-revoke" @click="revoke(tk)">{{
          t('tokens.revoke')
        }}</NButton>
      </div>
    </div>
    <p class="sc-foot eb-muted">{{ t('tokens.help') }}</p>

    <NModal
      v-model:show="showCreate"
      preset="card"
      :title="t('tokens.new')"
      class="token-modal"
      :mask-closable="!created"
      data-test="token-dialog"
    >
      <form v-if="!created" class="col" @submit.prevent="create">
        <NInput
          v-model:value="name"
          :maxlength="64"
          :placeholder="t('tokens.namePlaceholder')"
          data-test="token-name"
        />
        <NAlert v-if="createError" type="error" data-test="token-error">{{ createError }}</NAlert>
        <div class="actions">
          <NButton @click="showCreate = false">{{ t('common.cancel') }}</NButton>
          <NButton
            type="primary"
            attr-type="submit"
            :loading="creating"
            :disabled="!name.trim()"
            data-test="token-create"
            >{{ t('tokens.create') }}</NButton
          >
        </div>
      </form>
      <div v-else class="col">
        <NAlert type="warning" :show-icon="false">{{ t('tokens.showOnce') }}</NAlert>
        <NInput ref="tokenInput" :value="created" readonly class="eb-mono" data-test="token-value" />
        <pre class="eb-mono example">
curl -H "Authorization: Bearer {{ created }}" {{ origin }}/api/v1/overview</pre>
        <div class="actions">
          <NButton @click="copy">{{ t('common.copy') }}</NButton>
          <NButton type="primary" data-test="token-done" @click="showCreate = false">{{
            t('tokens.done')
          }}</NButton>
        </div>
      </div>
    </NModal>
  </section>
</template>

<style scoped>
.section-card {
  overflow: hidden;
}
.sc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 18px;
  background: var(--eb-surface-subtle);
  border-bottom: 1px solid var(--eb-line);
}
.sc-head h3 {
  margin: 0;
  font-size: 15px;
  line-height: 21px;
  font-weight: 600;
}
.sc-body {
  padding: 8px 18px;
}
.sc-foot {
  margin: 0;
  padding: 0 18px 14px;
  font-size: 12px;
  line-height: 1.6;
}
.empty {
  padding: 8px 0;
  font-size: 13px;
}
.row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 0;
  border-bottom: 1px solid var(--eb-line);
}
.row:last-child {
  border-bottom: 0;
}
.main {
  flex: 1;
  min-width: 0;
}
.name {
  font-weight: 600;
  font-size: 13px;
}
.sub {
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.col {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
.example {
  margin: 0;
  padding: 10px 12px;
  border-radius: var(--eb-r-sm);
  background: var(--eb-surface-subtle);
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-all;
}
:global(.token-modal) {
  width: min(560px, calc(100vw - 32px));
}
</style>
