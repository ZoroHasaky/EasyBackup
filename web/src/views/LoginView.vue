<script setup lang="ts">
import { NAlert, NButton, NCheckbox, NForm, NFormItem, NInput } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import BrandHeader from '@/components/BrandHeader.vue'
import CenteredCard from '@/components/CenteredCard.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { safeRedirect } from '@/router'
import { useSessionStore } from '@/stores/session'

// 登录页（docs/04 §2.11）：用户名、密码、“30 天内免登录”；“忘记密码？”展开后显示 reset-password 命令。
const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()

const username = ref('')
const password = ref('')
const remember = ref(false)
const busy = ref(false)
const error = ref('')
const showForgot = ref(false)
const expired = computed(() => route.query.expired === '1' && !error.value)

async function submit() {
  if (!username.value.trim() || !password.value) return
  busy.value = true
  error.value = ''
  try {
    await session.login(username.value, password.value, remember.value)
    await router.replace(safeRedirect(route.query.redirect))
  } catch (e) {
    error.value = errorMessage(toApiError(e), t, te)
    password.value = ''
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <CenteredCard :width="420" :badge="session.info?.name">
    <BrandHeader :title="t('login.title')" :subtitle="session.info?.name" />
    <NAlert v-if="expired" type="info" class="alert">{{ t('login.expired') }}</NAlert>
    <NAlert v-if="error" type="error" class="alert" data-test="error">{{ error }}</NAlert>
    <NForm @submit.prevent="submit">
      <NFormItem :label="t('login.username')" :show-feedback="false" class="item">
        <NInput
          v-model:value="username"
          size="large"
          :placeholder="t('login.usernamePlaceholder')"
          :input-props="{ autocomplete: 'username', autocapitalize: 'off', spellcheck: false }"
          data-test="username"
          autofocus
        >
          <template #prefix><AppIcon name="person" class="field-icon" /></template>
        </NInput>
      </NFormItem>
      <NFormItem :label="t('login.password')" :show-feedback="false" class="item">
        <NInput
          v-model:value="password"
          size="large"
          type="password"
          show-password-on="click"
          :placeholder="t('login.passwordPlaceholder')"
          :input-props="{ autocomplete: 'current-password' }"
          data-test="password"
        >
          <template #prefix><AppIcon name="key" class="field-icon" /></template>
        </NInput>
      </NFormItem>
      <div class="row">
        <NCheckbox v-model:checked="remember">{{ t('login.remember') }}</NCheckbox>
        <button type="button" class="eb-link" @click="showForgot = !showForgot">
          {{ t('login.forgot') }}
        </button>
      </div>
      <div v-if="showForgot" class="help">
        <p>{{ t('login.forgotHelp') }}</p>
        <code>docker exec -it easybackup easybackup reset-password</code>
      </div>
      <NButton
        type="primary"
        size="large"
        attr-type="submit"
        block
        :loading="busy"
        :disabled="!username.trim() || !password"
        data-test="submit"
      >
        {{ t('login.submit') }}
      </NButton>
    </NForm>
  </CenteredCard>
</template>

<style scoped>
.alert {
  margin-bottom: 16px;
}
.item {
  margin-bottom: 16px;
}
.field-icon {
  margin-right: 4px;
  color: var(--eb-muted);
}
.row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 20px;
  font-size: 13px;
}
.help {
  margin: -6px 0 20px;
  padding: 12px 14px;
  font-size: 12px;
  line-height: 1.65;
  color: var(--eb-muted);
  background: var(--eb-field);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
}
.help p {
  margin: 0 0 6px;
}
code {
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
</style>
