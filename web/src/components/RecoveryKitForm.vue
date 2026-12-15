<script setup lang="ts">
import { NAlert, NButton, NForm, NFormItem, NInput } from 'naive-ui'
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import AppIcon from '@/components/ui/AppIcon.vue'

type Repository = components['schemas']['Repository']

// 下载恢复凭据（docs/03 §3.4）：要再输一次管理员密码。内容只在下载时出现，不在页面上展示（docs/04 §4）。
const props = defineProps<{ repository: Repository }>()
const emit = defineEmits<{ downloaded: [] }>()
const { t, te } = useI18n()

const password = ref('')
const busy = ref(false)
const error = ref('')
const done = ref(false)

async function download() {
  busy.value = true
  error.value = ''
  try {
    const {
      data,
      error: e,
      response,
    } = await api.POST('/repositories/{id}/recovery-kit', {
      params: { path: { id: props.repository.id } },
      body: { password: password.value },
      parseAs: 'text',
    })
    if (e || data === undefined) throw toApiError(e)
    const name =
      /filename="([^"]+)"/.exec(response.headers.get('Content-Disposition') ?? '')?.[1] ??
      'easybackup-recovery.txt'
    const url = URL.createObjectURL(new Blob([data], { type: 'text/plain;charset=utf-8' }))
    const a = document.createElement('a')
    a.href = url
    a.download = name
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
    password.value = ''
    done.value = true
    emit('downloaded')
  } catch (e) {
    error.value = errorMessage(toApiError(e), t, te)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="kit">
    <p class="intro">{{ t('repositories.kitIntro') }}</p>
    <ul class="items">
      <li>{{ t('repositories.kitItems.url') }}</li>
      <li>{{ t('repositories.kitItems.storage') }}</li>
      <li>{{ t('repositories.kitItems.steps') }}</li>
    </ul>
    <NAlert type="warning" :show-icon="false">{{ t('repositories.kitWarning') }}</NAlert>
    <NForm :show-feedback="false" class="form" @submit.prevent="download">
      <NFormItem :label="t('repositories.kitPassword')">
        <div class="row">
          <NInput
            v-model:value="password"
            type="password"
            show-password-on="click"
            :input-props="{ autocomplete: 'current-password' }"
            data-test="kit-password"
          />
          <NButton
            type="primary"
            attr-type="submit"
            :loading="busy"
            :disabled="!password"
            data-test="kit-download"
          >
            <template #icon><AppIcon name="download" :size="18" /></template>
            {{ t('repositories.downloadKit') }}
          </NButton>
        </div>
      </NFormItem>
    </NForm>
    <NAlert v-if="error" type="error" data-test="kit-error">{{ error }}</NAlert>
    <NAlert v-if="done" type="success" data-test="kit-done">{{ t('repositories.kitDone') }}</NAlert>
  </div>
</template>

<style scoped>
.kit {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.intro {
  margin: 0;
}
.items {
  margin: 0;
  padding-left: 18px;
  font-size: 13px;
  line-height: 1.7;
  color: var(--eb-muted);
}
.row {
  display: flex;
  gap: 8px;
  width: 100%;
}
.row > :first-child {
  flex: 1;
}
</style>
