<script setup lang="ts">
import { NAlert, NButton, NEmpty, NSpin, useDialog, useMessage } from 'naive-ui'
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import ManageShell from '@/components/ManageShell.vue'
import StorageDialog from '@/components/StorageDialog.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import type { IconName } from '@/icons/material'

type Storage = components['schemas']['Storage']
type TestResult = components['schemas']['TestResult']

// 管理 · 存储（docs/04 §2.9）：每行是类型图标、名称和概要、类型、使用它的仓库数；右边是测试连接、编辑、删除。
const { t, te } = useI18n()
const message = useMessage()
const dialogs = useDialog()

const list = ref<Storage[]>([])
const loading = ref(true)
const loadError = ref('')
const dialog = ref(false)
const editing = ref<Storage>()
const testing = ref<string>()
const results = ref<Record<string, TestResult>>({})

const icons: Record<string, IconName> = {
  s3: 'cloud',
  webdav: 'folder',
  openlist: 'folder_open',
  rclone: 'settings_backup_restore',
}

async function load() {
  loadError.value = ''
  try {
    const { data, error } = await api.GET('/storages')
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
function openEdit(s: Storage) {
  editing.value = s
  dialog.value = true
}

async function test(s: Storage) {
  testing.value = s.id
  try {
    const { data, error } = await api.POST('/storages/{id}/test', { params: { path: { id: s.id } } })
    if (error || !data) throw toApiError(error)
    results.value = { ...results.value, [s.id]: data }
  } catch (e) {
    message.error(errorMessage(toApiError(e), t, te))
  } finally {
    testing.value = undefined
  }
}

async function remove(s: Storage) {
  const { error, response } = await api.DELETE('/storages/{id}', { params: { path: { id: s.id } } })
  if (error || !response.ok) {
    message.error(errorMessage(toApiError(error), t, te))
    return
  }
  message.success(t('storages.deleted'))
  await load()
}

function confirmRemove(s: Storage) {
  dialogs.warning({
    title: t('storages.deleteTitle'),
    content: t('storages.deleteConfirm', { name: s.name }),
    positiveText: t('common.delete'),
    negativeText: t('common.cancel'),
    onPositiveClick: () => remove(s),
  })
}

async function onSaved() {
  message.success(t('common.saved'))
  await load()
}
</script>

<template>
  <ManageShell :title="t('nav.storages')" :subtitle="t('storages.subtitle', { n: list.length })">
    <template #actions>
      <NButton type="primary" data-test="add-storage" @click="openAdd">
        <template #icon><AppIcon name="add" :size="18" /></template>
        {{ t('storages.add') }}
      </NButton>
    </template>

    <div v-if="loading" class="center"><NSpin /></div>
    <NAlert v-else-if="loadError" type="error" data-test="load-error">
      {{ loadError }}
      <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
    </NAlert>
    <div v-else-if="list.length === 0" class="eb-card empty">
      <NEmpty :description="t('storages.empty')">
        <template #extra>
          <NButton type="primary" @click="openAdd">{{ t('storages.add') }}</NButton>
        </template>
      </NEmpty>
    </div>
    <div v-else class="eb-card table">
      <div class="tr th">
        <span>{{ t('storages.columns.name') }}</span>
        <span>{{ t('storages.columns.type') }}</span>
        <span>{{ t('storages.columns.usage') }}</span>
        <span />
      </div>
      <div v-for="s in list" :key="s.id" class="tr" :data-test="`storage-${s.id}`">
        <span class="main">
          <span class="badge"><AppIcon :name="icons[s.type] ?? 'cloud'" :size="18" /></span>
          <span class="text">
            <span class="name">{{ s.name }}</span>
            <span class="eb-muted eb-mono sub"
              >{{ s.summary }}{{ s.basePath ? ` / ${s.basePath}` : '' }}</span
            >
            <span
              v-if="results[s.id]"
              class="result"
              :class="results[s.id]!.ok ? 'ok' : 'bad'"
              :data-test="`result-${s.id}`"
            >
              <span class="eb-dot" :class="results[s.id]!.ok ? 'success' : 'failed'" />
              {{
                results[s.id]!.ok
                  ? t('storages.testOk', { ms: results[s.id]!.durationMs })
                  : results[s.id]!.message
              }}
            </span>
          </span>
        </span>
        <span
          ><span class="eb-spill">{{ t(`storages.types.${s.type}`) }}</span></span
        >
        <span class="eb-muted">{{ t('storages.usedBy', { n: s.repositories }) }}</span>
        <span class="ops">
          <RoundIconButton
            icon="sync"
            :label="t('storages.test')"
            variant="plain"
            :size="34"
            :icon-size="17"
            :disabled="testing === s.id"
            :data-test="`test-${s.id}`"
            @click="test(s)"
          />
          <RoundIconButton
            icon="edit"
            :label="t('common.edit')"
            variant="plain"
            :size="34"
            :icon-size="17"
            :data-test="`edit-${s.id}`"
            @click="openEdit(s)"
          />
          <RoundIconButton
            icon="delete"
            :label="t('common.delete')"
            variant="plain"
            :size="34"
            :icon-size="17"
            :data-test="`delete-${s.id}`"
            @click="confirmRemove(s)"
          />
        </span>
      </div>
    </div>

    <StorageDialog v-model:show="dialog" :storage="editing" @saved="onSaved" />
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
.table {
  overflow-x: auto;
}
.tr {
  display: grid;
  grid-template-columns: minmax(260px, 1fr) 150px 120px 124px;
  align-items: center;
  gap: 14px;
  min-width: 720px;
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
</style>
