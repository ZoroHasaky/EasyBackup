<script setup lang="ts">
import { NAlert, NButton, NForm, NFormItem, NInput, NInputNumber, NSelect, NSpin, useMessage } from 'naive-ui'
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import ApiTokensCard from '@/components/ApiTokensCard.vue'
import ManageShell from '@/components/ManageShell.vue'
import { useSessionStore } from '@/stores/session'
import { formatBytes } from '@/utils/format'

type Status = components['schemas']['SystemStatus']
type Channel = components['schemas']['NotifyChannel']
type DirUsage = components['schemas']['DirUsage']

// 管理 · 系统（docs/04 §2.10）：
//   实例：名称、时区（只读）、EasyBackup 和 restic、rclone 的版本
//   运行：并发上限、日志保留天数、校验和清理的通知渠道
//   目录：/sources 下的挂载和是否只读、/restore 的可用空间、/data 和 /cache 的占用
//   主密钥：来源和备份 /data 的提醒
//   API 令牌：ApiTokensCard
const { t, te } = useI18n()
const message = useMessage()
const session = useSessionStore()

const status = ref<Status>()
const channels = ref<Channel[]>([])
const loading = ref(true)
const loadError = ref('')
const saving = ref(false)
const saveError = ref('')
const errorField = ref('')
const form = reactive({
  instanceName: '',
  concurrency: 1,
  logRetentionDays: 30,
  maintenanceChannels: [] as string[],
})

async function load() {
  loadError.value = ''
  try {
    const [st, se, ch] = await Promise.all([
      api.GET('/system/status'),
      api.GET('/settings'),
      api.GET('/notify/channels'),
    ])
    if (st.error || !st.data) throw toApiError(st.error)
    if (se.error || !se.data) throw toApiError(se.error)
    status.value = st.data
    channels.value = ch.data ?? []
    Object.assign(form, {
      ...se.data,
      // 已删除的渠道不显示
      maintenanceChannels: se.data.maintenanceChannels.filter((id) =>
        channels.value.some((c) => c.id === id),
      ),
    })
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}
onMounted(load)

async function save() {
  saving.value = true
  saveError.value = ''
  errorField.value = ''
  try {
    const { data, error } = await api.PUT('/settings', {
      body: { ...form, instanceName: form.instanceName.trim() },
    })
    if (error || !data) throw toApiError(error)
    Object.assign(form, data)
    // 顶栏的实例名随之更新
    if (session.info) session.info = { ...session.info, name: data.instanceName }
    message.success(t('common.saved'))
  } catch (e) {
    const err = toApiError(e)
    errorField.value = String(err.details?.field ?? '')
    saveError.value = errorMessage(err, t, te)
  } finally {
    saving.value = false
  }
}

const channelOptions = computed(() =>
  channels.value.map((c) => ({
    value: c.id,
    label: c.enabled ? c.name : `${c.name}（${t('planDialog.channelDisabled')}）`,
  })),
)
const fieldError = (f: string) => (errorField.value === f ? 'error' : undefined)
const free = (n: number) => (n < 0 ? t('system.freeUnknown') : t('system.free', { size: formatBytes(n) }))
const used = (u: DirUsage) =>
  u.complete ? formatBytes(u.size) : t('system.atLeast', { size: formatBytes(u.size) })
</script>

<template>
  <ManageShell :title="t('nav.system')" :subtitle="t('system.subtitle')">
    <div v-if="loading" class="center"><NSpin /></div>
    <NAlert v-else-if="loadError" type="error" data-test="load-error">
      {{ loadError }}
      <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
    </NAlert>
    <template v-else-if="status">
      <div class="grid">
        <!-- 实例与运行 -->
        <section class="eb-card section-card">
          <div class="sc-head">
            <h3>{{ t('system.settings') }}</h3>
          </div>
          <NForm :show-feedback="false" class="sc-body form" @submit.prevent="save">
            <NFormItem :label="t('system.instanceName')">
              <div class="col">
                <NInput
                  v-model:value="form.instanceName"
                  :maxlength="64"
                  data-test="instance-name"
                  :status="fieldError('instanceName')"
                />
                <span class="eb-muted help">{{ t('system.instanceNameHelp') }}</span>
              </div>
            </NFormItem>
            <div class="grid-2">
              <NFormItem :label="t('system.concurrency')">
                <div class="col">
                  <NInputNumber
                    v-model:value="form.concurrency"
                    :min="1"
                    :max="8"
                    data-test="concurrency"
                    :status="fieldError('concurrency')"
                    @update:value="(v: number | null) => (form.concurrency = v ?? 1)"
                  />
                  <span class="eb-muted help">{{ t('system.concurrencyHelp') }}</span>
                </div>
              </NFormItem>
              <NFormItem :label="t('system.logRetention')">
                <div class="col">
                  <NInputNumber
                    v-model:value="form.logRetentionDays"
                    :min="1"
                    :max="3650"
                    data-test="log-retention"
                    :status="fieldError('logRetentionDays')"
                    @update:value="(v: number | null) => (form.logRetentionDays = v ?? 30)"
                  >
                    <template #suffix>{{ t('system.days') }}</template>
                  </NInputNumber>
                  <span class="eb-muted help">{{ t('system.logRetentionHelp') }}</span>
                </div>
              </NFormItem>
            </div>
            <NFormItem :label="t('system.maintenanceChannels')">
              <div class="col">
                <NSelect
                  v-model:value="form.maintenanceChannels"
                  multiple
                  :options="channelOptions"
                  :placeholder="channels.length ? t('system.noMaintenanceChannels') : t('system.noChannels')"
                  data-test="maintenance-channels"
                  :status="fieldError('maintenanceChannels')"
                />
                <span class="eb-muted help">{{ t('system.maintenanceHelp') }}</span>
              </div>
            </NFormItem>
            <NAlert v-if="saveError" type="error" data-test="save-error">{{ saveError }}</NAlert>
            <div>
              <NButton type="primary" attr-type="submit" :loading="saving" data-test="save">{{
                t('common.save')
              }}</NButton>
            </div>
          </NForm>
        </section>

        <div class="col-right">
          <section class="eb-card section-card" data-test="instance">
            <div class="sc-head">
              <h3>{{ t('system.instance') }}</h3>
            </div>
            <dl class="sc-body kv">
              <dt>{{ t('system.timezone') }}</dt>
              <dd class="eb-mono" data-test="timezone">{{ status.timezone }}</dd>
              <dt>EasyBackup</dt>
              <dd class="eb-mono">{{ status.version }}</dd>
              <dt>restic</dt>
              <dd class="eb-mono">{{ status.resticVersion }}</dd>
              <dt>rclone</dt>
              <dd class="eb-mono">{{ status.rcloneVersion }}</dd>
            </dl>
            <p class="sc-foot eb-muted">{{ t('system.timezoneHelp') }}</p>
          </section>

          <section class="eb-card section-card" data-test="master-key">
            <div class="sc-head">
              <h3>{{ t('system.masterKey') }}</h3>
            </div>
            <div class="sc-body">
              <div class="key-source">{{ t(`system.keySource.${status.masterKeySource}`) }}</div>
              <NAlert
                :type="
                  status.masterKeySource === 'env' || status.masterKeySource === 'file' ? 'info' : 'warning'
                "
                :show-icon="false"
                class="key-alert"
              >
                {{ t('system.keyBackup', { dir: status.dataDir }) }}
              </NAlert>
            </div>
          </section>

          <ApiTokensCard :time-zone="status.timezone" />
        </div>
      </div>

      <!-- 目录 -->
      <section class="eb-card section-card" data-test="dirs">
        <div class="sc-head">
          <h3>{{ t('system.dirs') }}</h3>
        </div>
        <div class="sc-body dirs">
          <div class="dir">
            <div class="dir-head">
              <span class="eb-mono">{{ status.sourceRoot }}</span>
              <span class="eb-muted">{{ t('system.sourcesRole') }}</span>
            </div>
            <div v-if="status.sources.length === 0" class="eb-muted sub">{{ t('system.noSources') }}</div>
            <div v-for="d in status.sources" :key="d.name" class="mount" :data-test="`mount-${d.name}`">
              <span class="eb-mono">{{ d.name }}</span>
              <span class="eb-spill" :class="d.readOnly ? 'ok' : 'warn'">{{
                d.readOnly ? t('system.readOnly') : t('system.writable')
              }}</span>
            </div>
          </div>
          <div class="dir" data-test="restore-dir">
            <div class="dir-head">
              <span class="eb-mono">{{ status.restoreRoot }}</span>
              <span class="eb-muted">{{ t('system.restoreRole') }}</span>
            </div>
            <div class="sub">
              <span :class="status.restoreWritable ? 'eb-muted' : 'bad'">{{
                status.restoreWritable ? free(status.restoreFree) : t('system.restoreNotWritable')
              }}</span>
            </div>
          </div>
          <div class="dir" data-test="data-dir">
            <div class="dir-head">
              <span class="eb-mono">{{ status.dataDir }}</span>
              <span class="eb-muted">{{ t('system.dataRole') }}</span>
            </div>
            <div class="sub eb-muted">
              {{ t('system.used', { size: used(status.data) }) }} · {{ free(status.data.free) }}
            </div>
          </div>
          <div class="dir" data-test="cache-dir">
            <div class="dir-head">
              <span class="eb-mono">{{ status.cacheDir }}</span>
              <span class="eb-muted">{{ t('system.cacheRole') }}</span>
            </div>
            <div class="sub eb-muted">
              {{ t('system.used', { size: used(status.cache) }) }} · {{ free(status.cache.free) }}
            </div>
          </div>
        </div>
      </section>
    </template>
  </ManageShell>
</template>

<style scoped>
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}
.grid {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) minmax(0, 1fr);
  gap: var(--eb-s4);
  align-items: start;
}
.col-right {
  display: flex;
  flex-direction: column;
  gap: var(--eb-s4);
  min-width: 0;
}
.section-card {
  overflow: hidden;
}
.sc-head {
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
.sc-foot {
  margin: 0;
  padding: 0 18px 14px;
  font-size: 12px;
  line-height: 1.6;
}
.form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 14px 12px;
}
.col {
  display: flex;
  flex-direction: column;
  gap: 6px;
  width: 100%;
}
.help {
  font-size: 12px;
  line-height: 1.6;
}
.kv {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 8px 16px;
  margin: 0;
  font-size: 13px;
}
.kv dt {
  color: var(--eb-muted);
}
.kv dd {
  margin: 0;
  text-align: right;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.key-source {
  margin-bottom: 10px;
  font-weight: 600;
}
.key-alert {
  font-size: 13px;
}
.dirs {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--eb-s4);
}
.dir {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.dir-head {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: 13px;
}
.dir-head .eb-mono {
  font-weight: 600;
}
.dir-head .eb-muted,
.sub {
  font-size: 12px;
}
.mount {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 13px;
}
.bad {
  color: var(--eb-danger);
}
@media (max-width: 1099px) {
  .grid {
    grid-template-columns: minmax(0, 1fr);
  }
  .dirs {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 599px) {
  .grid-2,
  .dirs {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
