<script setup lang="ts">
import { NAlert, NButton, NForm, NFormItem, NInput, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import PageHeader from '@/components/PageHeader.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import type { IconName } from '@/icons/material'
import { useSessionStore } from '@/stores/session'
import { THEME_MODES, useTheme } from '@/theme/mode'

// “我的”（docs/04 §2.10）：外观主题、修改密码、关于、退出登录。手机上多一个“管理”入口。
// 桌面端是两栏：左栏是身份卡、外观主题和关于，右栏是修改密码；手机端单列。
const { t, te } = useI18n()
const router = useRouter()
const message = useMessage()
const session = useSessionStore()

const username = computed(() => session.user?.username ?? '')
const initial = computed(() => [...username.value][0]?.toUpperCase() ?? '')

async function logout() {
  await session.logout()
  message.success(t('account.loggedOut'))
  await router.replace({ name: 'login' })
}

const { mode, setMode } = useTheme()
const themeOptions = computed(() =>
  THEME_MODES.map((m) => ({ value: m, label: t(`theme.${m}`), test: `theme-${m}` })),
)

const manage = computed<{ name: string; icon: IconName; label: string }[]>(() => [
  { name: 'repositories', icon: 'inventory_2', label: t('nav.repositories') },
  { name: 'storages', icon: 'cloud', label: t('nav.storages') },
  { name: 'notifications', icon: 'notifications', label: t('nav.notifications') },
  { name: 'system', icon: 'settings', label: t('nav.system') },
])

const current = ref('')
const next = ref('')
const confirm = ref('')
const busy = ref(false)
const pwError = ref('')
async function changePassword() {
  pwError.value = ''
  if (next.value !== confirm.value) {
    pwError.value = t('account.mismatch')
    return
  }
  busy.value = true
  try {
    const { error, response } = await api.PUT('/me/password', {
      body: { currentPassword: current.value, newPassword: next.value },
    })
    if (error || !response.ok) throw toApiError(error)
    message.success(t('account.passwordChanged'))
    current.value = next.value = confirm.value = ''
  } catch (e) {
    pwError.value = errorMessage(toApiError(e), t, te)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <PageHeader :title="t('nav.me')" mobile-only />
  <div class="eb-body">
    <section class="hub" data-test="account-page">
      <div class="col-left">
        <div class="eb-card profile">
          <div class="profile-hero">
            <span class="avatar">
              <span v-if="initial">{{ initial }}</span>
              <AppIcon v-else name="person" :size="24" />
            </span>
            <div class="who">
              <div class="display-name" data-test="username">{{ username }}</div>
              <div class="user-sub">{{ session.info?.name }}</div>
            </div>
          </div>
          <div class="profile-foot">
            <button type="button" class="logout-btn" data-test="logout" @click="logout">
              <AppIcon name="logout" :size="17" />
              <span>{{ t('account.logout') }}</span>
            </button>
          </div>
        </div>

        <!-- 手机上没有顶栏的“管理”，从这里进 -->
        <nav class="eb-card manage" :aria-label="t('nav.manage')">
          <RouterLink v-for="m in manage" :key="m.name" :to="{ name: m.name }" class="menu-row">
            <span class="menu-badge"><AppIcon :name="m.icon" :size="18" /></span>
            <span class="eb-grow">{{ m.label }}</span>
            <AppIcon name="chevron_right" :size="18" class="eb-muted" />
          </RouterLink>
        </nav>

        <div class="eb-card section-card">
          <div class="sc-head">
            <h3>{{ t('theme.title') }}</h3>
          </div>
          <div class="sc-body">
            <SegmentedControl
              :options="themeOptions"
              :model-value="mode"
              :label="t('theme.title')"
              block
              @update:model-value="setMode"
            />
            <p class="eb-muted help">{{ t('theme.help') }}</p>
          </div>
        </div>

        <div class="eb-card section-card" data-test="about">
          <div class="sc-head">
            <h3>{{ t('account.about') }}</h3>
          </div>
          <div class="sc-body">
            <dl class="about-dl">
              <div>
                <dt>{{ t('app.name') }}</dt>
                <dd class="eb-mono" data-test="version">{{ session.info?.version }}</dd>
              </div>
            </dl>
          </div>
        </div>
      </div>

      <div class="col-right">
        <div class="eb-card section-card">
          <div class="sc-head">
            <h3>{{ t('account.password') }}</h3>
          </div>
          <div class="sc-body">
            <NForm :show-feedback="false" class="form" @submit.prevent="changePassword">
              <NFormItem :label="t('account.current')">
                <NInput
                  v-model:value="current"
                  type="password"
                  show-password-on="click"
                  :input-props="{ autocomplete: 'current-password' }"
                  data-test="pw-current"
                />
              </NFormItem>
              <div class="pw-row">
                <NFormItem :label="t('account.new')">
                  <NInput
                    v-model:value="next"
                    type="password"
                    show-password-on="click"
                    :input-props="{ autocomplete: 'new-password' }"
                    data-test="pw-new"
                  />
                </NFormItem>
                <NFormItem :label="t('account.confirm')">
                  <NInput
                    v-model:value="confirm"
                    type="password"
                    show-password-on="click"
                    :input-props="{ autocomplete: 'new-password' }"
                    data-test="pw-confirm"
                  />
                </NFormItem>
              </div>
              <NAlert v-if="pwError" type="error" :show-icon="false" data-test="pw-error">{{
                pwError
              }}</NAlert>
              <div class="pw-actions">
                <NButton
                  type="primary"
                  attr-type="submit"
                  :loading="busy"
                  :disabled="!current || next.length < 8"
                  data-test="pw-save"
                >
                  {{ t('account.change') }}
                </NButton>
                <span class="eb-muted">{{ t('account.changeHelp') }}</span>
              </div>
            </NForm>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.hub {
  display: grid;
  grid-template-columns: 356px minmax(0, 1fr);
  gap: var(--eb-s5);
  align-items: start;
  max-width: 1120px;
  margin: 0 auto;
}
.col-left,
.col-right {
  display: flex;
  flex-direction: column;
  gap: var(--eb-s4);
  min-width: 0;
}

/* 身份卡 */
.profile {
  overflow: hidden;
}
.profile-hero {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 18px;
}
.avatar {
  flex: none;
  display: grid;
  place-items: center;
  width: 52px;
  height: 52px;
  font-size: 20px;
  font-weight: 700;
  color: var(--eb-on-primary);
  background: var(--eb-primary);
  border-radius: 16px;
}
.who {
  min-width: 0;
}
.display-name {
  font-size: 18px;
  line-height: 24px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.user-sub {
  margin-top: 4px;
  font-size: 12px;
  color: var(--eb-muted);
}
.profile-foot {
  padding: 10px 14px;
  border-top: 1px solid var(--eb-line);
  background: var(--eb-surface-subtle);
}
.logout-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  width: 100%;
  height: 38px;
  font: inherit;
  font-size: 14px;
  font-weight: 500;
  color: var(--eb-danger);
  background: none;
  border: 1px solid transparent;
  border-radius: var(--eb-r-md);
  cursor: pointer;
  transition: background-color 0.15s ease;
}
.logout-btn:hover {
  background: var(--eb-danger-soft);
}

/* 分区卡片 */
.section-card {
  overflow: hidden;
}
.sc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 13px 18px;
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
  padding: 16px 18px;
}
.help {
  margin: 10px 0 0;
  font-size: 12px;
  line-height: 1.65;
}

/* 手机上的管理入口 */
.manage {
  display: none;
  padding: 4px 12px;
}
.menu-row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 54px;
  font-size: 15px;
  font-weight: 500;
  text-decoration: none;
}
.menu-row + .menu-row {
  border-top: 1px solid var(--eb-line);
}
.menu-badge {
  display: grid;
  place-items: center;
  width: 34px;
  height: 34px;
  color: var(--eb-primary-text);
  background: var(--eb-primary-soft);
  border-radius: 10px;
}

/* 关于 */
.about-dl {
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.about-dl > div {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  font-size: 13px;
}
dt {
  flex: none;
  color: var(--eb-muted);
}
dd {
  margin: 0;
  text-align: right;
  word-break: break-all;
  font-weight: 500;
}

/* 修改密码 */
.form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.pw-row {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}
.pw-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  font-size: 12px;
}

@media (max-width: 899px) {
  .hub {
    grid-template-columns: minmax(0, 1fr);
  }
}
@media (max-width: 599px) {
  .manage {
    display: block;
  }
  .pw-row {
    grid-template-columns: 1fr;
  }
}
</style>
