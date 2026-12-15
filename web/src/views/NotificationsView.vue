<script setup lang="ts">
import { NAlert, NButton, NEmpty, NSpin, NSwitch, useDialog, useMessage } from 'naive-ui'
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import ChannelDialog from '@/components/ChannelDialog.vue'
import ManageShell from '@/components/ManageShell.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import { CHANNEL_ICONS } from '@/utils/notify'

type Channel = components['schemas']['NotifyChannel']
type TestResult = components['schemas']['TestResult']

// 管理 · 通知（docs/04 §2.10）：渠道列表，每行是类型图标、名称、类型、启用开关，右边是发送测试、编辑、删除。
const { t, te } = useI18n()
const message = useMessage()
const dialogs = useDialog()

const list = ref<Channel[]>([])
const loading = ref(true)
const loadError = ref('')
const dialog = ref(false)
const editing = ref<Channel>()
const testing = ref<string>()
const results = ref<Record<string, TestResult>>({})

async function load() {
  loadError.value = ''
  try {
    const { data, error } = await api.GET('/notify/channels')
    if (error || !data) throw toApiError(error)
    list.value = data
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}
onMounted(load)

function openAdd() {
  editing.value = undefined
  dialog.value = true
}
function openEdit(c: Channel) {
  editing.value = c
  dialog.value = true
}

async function test(c: Channel) {
  testing.value = c.id
  try {
    const { data, error } = await api.POST('/notify/channels/{id}/test', { params: { path: { id: c.id } } })
    if (error || !data) throw toApiError(error)
    results.value = { ...results.value, [c.id]: data }
  } catch (e) {
    message.error(errorMessage(toApiError(e), t, te))
  } finally {
    testing.value = undefined
  }
}

async function setEnabled(c: Channel, enabled: boolean) {
  const { data, error } = await api.PUT('/notify/channels/{id}/enabled', {
    params: { path: { id: c.id } },
    body: { enabled },
  })
  if (error || !data) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  list.value = list.value.map((x) => (x.id === c.id ? data : x))
}

function confirmRemove(c: Channel) {
  dialogs.warning({
    title: t('notify.deleteTitle'),
    content: t('notify.deleteConfirm', { name: c.name }),
    positiveText: t('common.delete'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      const { error, response } = await api.DELETE('/notify/channels/{id}', {
        params: { path: { id: c.id } },
      })
      if (error || !response.ok) {
        message.error(errorMessage(toApiError(error), t, te))
        return
      }
      message.success(t('notify.deleted'))
      await load()
    },
  })
}

async function onSaved() {
  message.success(t('common.saved'))
  await load()
}
</script>

<template>
  <ManageShell :title="t('nav.notifications')" :subtitle="t('notify.subtitle', { n: list.length })">
    <template #actions>
      <NButton type="primary" data-test="add-channel" @click="openAdd">
        <template #icon><AppIcon name="add" :size="18" /></template>
        {{ t('notify.add') }}
      </NButton>
    </template>

    <div v-if="loading" class="center"><NSpin /></div>
    <NAlert v-else-if="loadError" type="error" data-test="load-error">
      {{ loadError }}
      <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
    </NAlert>
    <div v-else-if="list.length === 0" class="eb-card empty">
      <NEmpty :description="t('notify.empty')">
        <template #extra>
          <p class="eb-muted help">{{ t('notify.emptyHelp') }}</p>
          <NButton type="primary" @click="openAdd">{{ t('notify.add') }}</NButton>
        </template>
      </NEmpty>
    </div>
    <div v-else class="eb-card table">
      <div class="tr th">
        <span>{{ t('notify.columns.name') }}</span>
        <span>{{ t('notify.columns.type') }}</span>
        <span>{{ t('notify.columns.enabled') }}</span>
        <span />
      </div>
      <div v-for="c in list" :key="c.id" class="tr" :data-test="`channel-${c.id}`">
        <span class="main">
          <span class="badge"><AppIcon :name="CHANNEL_ICONS[c.type]" :size="18" /></span>
          <span class="text">
            <span class="name">{{ c.name }}</span>
            <span class="eb-muted eb-mono sub">{{ c.summary }}</span>
            <span
              v-if="results[c.id]"
              class="result"
              :class="results[c.id]!.ok ? 'ok' : 'bad'"
              :data-test="`result-${c.id}`"
            >
              <span class="eb-dot" :class="results[c.id]!.ok ? 'success' : 'failed'" />
              {{
                results[c.id]!.ok
                  ? t('notify.testOk', { ms: results[c.id]!.durationMs })
                  : results[c.id]!.message
              }}
            </span>
          </span>
        </span>
        <span class="type"
          ><span class="eb-spill">{{ t(`notify.types.${c.type}`) }}</span></span
        >
        <span class="switch">
          <NSwitch
            :value="c.enabled"
            :data-test="`enabled-${c.id}`"
            @update:value="(v: boolean) => setEnabled(c, v)"
          />
        </span>
        <span class="ops">
          <RoundIconButton
            icon="send"
            :label="t('notify.test')"
            variant="plain"
            :size="34"
            :icon-size="17"
            :disabled="testing === c.id"
            :data-test="`test-${c.id}`"
            @click="test(c)"
          />
          <RoundIconButton
            icon="edit"
            :label="t('common.edit')"
            variant="plain"
            :size="34"
            :icon-size="17"
            :data-test="`edit-${c.id}`"
            @click="openEdit(c)"
          />
          <RoundIconButton
            icon="delete"
            :label="t('common.delete')"
            variant="plain"
            :size="34"
            :icon-size="17"
            :data-test="`delete-${c.id}`"
            @click="confirmRemove(c)"
          />
        </span>
      </div>
    </div>

    <ChannelDialog v-model:show="dialog" :channel="editing" @saved="onSaved" />
  </ManageShell>
</template>

<style scoped>
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}
.empty {
  padding: 48px 24px;
}
.help {
  margin: 0 0 12px;
  max-width: 420px;
  font-size: 13px;
  text-align: center;
}
.tr {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 150px 80px 124px;
  align-items: center;
  gap: 14px;
  min-height: 70px;
  padding: 10px 16px;
  border-top: 1px solid var(--eb-line);
}
.tr:not(.th):hover {
  background: var(--eb-surface-subtle);
}
.tr.th {
  min-height: 40px;
  border-top: 0;
  font-size: var(--eb-fs-caption);
  font-weight: 600;
  color: var(--eb-muted);
  background: var(--eb-surface-subtle);
}
.main {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}
.badge {
  flex: none;
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
  border-radius: 11px;
}
.text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.name {
  font-weight: 600;
}
.sub {
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.result {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}
.result.bad {
  color: var(--eb-danger);
}
.result.ok {
  color: var(--eb-success);
}
.ops {
  display: flex;
  justify-content: flex-end;
  gap: 6px;
}
/* 手机：名称占一行，类型、开关、操作在下面一行 */
@media (max-width: 599px) {
  .tr.th {
    display: none;
  }
  .tr {
    grid-template-columns: auto minmax(0, 1fr) auto;
    grid-template-areas:
      'main main main'
      'switch type ops';
    row-gap: 8px;
    padding: 12px 14px;
  }
  .main {
    grid-area: main;
  }
  .type {
    grid-area: type;
  }
  .switch {
    grid-area: switch;
  }
  .ops {
    grid-area: ops;
  }
}
</style>
