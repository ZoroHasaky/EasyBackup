<script setup lang="ts">
import {
  NAlert,
  NButton,
  NCheckbox,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NModal,
  NSelect,
  NStep,
  NSteps,
  NSwitch,
} from 'naive-ui'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import DirTree from '@/components/DirTree.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import RoundIconButton from '@/components/ui/RoundIconButton.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatDateTime } from '@/utils/format'
import { CHANNEL_ICONS } from '@/utils/notify'
import { defaultSchedule, parseCron, toCron, type Schedule, type ScheduleKind } from '@/utils/schedule'

type Plan = components['schemas']['Plan']
type Repository = components['schemas']['Repository']
type Channel = components['schemas']['NotifyChannel']
type NotifyEvent = NonNullable<components['schemas']['NotifyRule']['events']>[number]

const DEFAULT_EVENTS: NotifyEvent[] = ['warning', 'failed', 'scrub']
// 源文件检查的默认计划：每月 1 日 04:00（docs/05 §14.4）
const defaultScrubSchedule = (): Schedule => ({
  ...defaultSchedule(),
  kind: 'monthly',
  day: 1,
  hour: 4,
  minute: 0,
})

// 新建和编辑备份任务（docs/04 §2.5）：
//   1. 源目录：名称；/sources 下的目录树，可以多选；排除规则；三个选项开关
//   2. 目标：勾选一个或多个仓库，可以调整顺序
//   3. 计划与保留：每小时、每天、每周、每月或自定义 cron，显示接下来 3 次运行的时刻；保留策略；
//      源文件检查（docs/05 §14.4）：默认关闭，每月 1 日 04:00，在哪个目标上检查
//   4. 通知：选择渠道和事件（docs/03 §10.2），默认只通知警告、失败和源文件检查的发现；启用开关
// plan 有值时是编辑，copy 为 true 时是以它为模板新建。
const props = defineProps<{ show: boolean; plan?: Plan; copy?: boolean; repositories: Repository[] }>()
const emit = defineEmits<{ 'update:show': [boolean]; saved: [Plan]; addRepository: [] }>()
const { t, te } = useI18n()

const step = ref(1)
const saving = ref(false)
const error = ref('')
const editing = computed(() => !!props.plan && !props.copy)
const sourceRoot = ref('/sources')

const form = reactive({
  name: '',
  enabled: true,
  sources: [] as string[],
  excludes: '',
  excludeCaches: false,
  oneFileSystem: false,
  ignoreInode: false,
  targets: [] as string[],
  schedule: defaultSchedule() as Schedule,
  retention: { last: 7, hourly: 0, daily: 7, weekly: 4, monthly: 6, yearly: 0 },
  channels: [] as string[],
  events: [...DEFAULT_EVENTS] as NotifyEvent[],
  scrubEnabled: false,
  scrubSchedule: defaultScrubSchedule() as Schedule,
  scrubRepository: '' as string,
})

watch(
  () => props.show,
  (open) => {
    if (!open) return
    step.value = 1
    error.value = ''
    const p = props.plan
    Object.assign(form, {
      name: p ? (props.copy ? t('plans.copyName', { name: p.name }) : p.name) : '',
      enabled: p?.enabled ?? true,
      sources: p ? [...p.sources] : [],
      excludes: p ? p.excludes.join('\n') : '',
      excludeCaches: p?.options.excludeCaches ?? false,
      oneFileSystem: p?.options.oneFileSystem ?? false,
      ignoreInode: p?.options.ignoreInode ?? false,
      targets: p
        ? p.targets.map((x) => x.repositoryId)
        : props.repositories.length === 1
          ? [props.repositories[0]!.id]
          : [],
      schedule: p ? parseCron(p.cron) : defaultSchedule(),
      retention: p
        ? {
            last: p.retention.last ?? 0,
            hourly: p.retention.hourly ?? 0,
            daily: p.retention.daily ?? 0,
            weekly: p.retention.weekly ?? 0,
            monthly: p.retention.monthly ?? 0,
            yearly: p.retention.yearly ?? 0,
          }
        : { last: 7, hourly: 0, daily: 7, weekly: 4, monthly: 6, yearly: 0 },
      channels: p ? [...p.notify.channels] : [],
      events: p ? [...(p.notify.events ?? DEFAULT_EVENTS)] : [...DEFAULT_EVENTS],
      scrubEnabled: p?.scrub?.enabled ?? false,
      scrubSchedule: p?.scrub?.cron ? parseCron(p.scrub.cron) : defaultScrubSchedule(),
      scrubRepository: p?.scrub?.repositoryId ?? '',
    })
    void preview()
    void loadChannels()
  },
)

// ---- 第 2 步：目标 ----
const repoName = (id: string) => props.repositories.find((r) => r.id === id)?.name ?? id
function toggleTarget(id: string, on: boolean) {
  form.targets = on ? [...form.targets.filter((x) => x !== id), id] : form.targets.filter((x) => x !== id)
}
function move(i: number, d: number) {
  const a = [...form.targets]
  const j = i + d
  if (j < 0 || j >= a.length) return
  ;[a[i], a[j]] = [a[j]!, a[i]!]
  form.targets = a
}

// ---- 第 3 步：计划 ----
const kinds = computed(() =>
  (['manual', 'hourly', 'daily', 'weekly', 'monthly', 'custom'] as ScheduleKind[]).map((k) => ({
    value: k,
    label: t(`planDialog.kinds.${k}`),
    test: `kind-${k}`,
  })),
)
const hours = Array.from({ length: 24 }, (_, i) => ({ value: i, label: String(i).padStart(2, '0') }))
const minutes = Array.from({ length: 60 }, (_, i) => ({ value: i, label: String(i).padStart(2, '0') }))
const weekdays = computed(() =>
  [1, 2, 3, 4, 5, 6, 0].map((d) => ({ value: d, label: t(`schedule.weekdays.${d}`) })),
)
const monthDays = Array.from({ length: 28 }, (_, i) => ({ value: i + 1, label: String(i + 1) }))
const cron = computed(() => toCron(form.schedule))
const nextRuns = ref<string[]>([])
const cronError = ref('')
const timezone = ref('')
let previewSeq = 0
async function preview() {
  const expr = cron.value
  const seq = ++previewSeq
  cronError.value = ''
  if (!expr) {
    nextRuns.value = []
    return
  }
  const { data, error: e } = await api.GET('/schedule/preview', {
    params: { query: { cron: expr, count: 3 } },
  })
  if (seq !== previewSeq) return
  if (e || !data) {
    nextRuns.value = []
    cronError.value = toApiError(e).message.replace(/^cron: /, '')
    return
  }
  nextRuns.value = data.next
  timezone.value = data.timezone
}
let timer: ReturnType<typeof setTimeout> | undefined
watch(cron, () => {
  clearTimeout(timer)
  timer = setTimeout(() => void preview(), 300)
})

const retentionKeys = ['last', 'hourly', 'daily', 'weekly', 'monthly', 'yearly'] as const

// 源文件检查的计划不能是“手动”：关闭用开关
const scrubKinds = computed(() =>
  kinds.value.filter((k) => k.value !== 'manual').map((k) => ({ ...k, test: `scrub-${k.test}` })),
)
const scrubCron = computed(() => toCron(form.scrubSchedule))
const scrubRepoOptions = computed(() => form.targets.map((id) => ({ value: id, label: repoName(id) })))
// 选的仓库被移出目标时回到第一个目标（服务端也这样处理）
watch(
  () => form.targets,
  (ts) => {
    if (form.scrubRepository && !ts.includes(form.scrubRepository)) form.scrubRepository = ''
  },
)

// ---- 第 4 步：通知 ----
const channels = ref<Channel[]>([])
async function loadChannels() {
  const { data } = await api.GET('/notify/channels')
  channels.value = data ?? []
}
const notifyEvents: NotifyEvent[] = ['success', 'warning', 'failed', 'scrub']
function toggle<T>(list: T[], v: T, on: boolean): T[] {
  return on ? [...list.filter((x) => x !== v), v] : list.filter((x) => x !== v)
}

// ---- 校验和保存 ----
function validate(s: number): string {
  if (s === 1) {
    if (!form.name.trim()) return t('planDialog.nameRequired')
    if (form.sources.length === 0) return t('planDialog.sourcesRequired')
  }
  if (s === 2 && form.targets.length === 0) return t('planDialog.targetsRequired')
  if (s === 3 && form.schedule.kind === 'custom' && cronError.value)
    return t('planDialog.cronInvalid', { message: cronError.value })
  if (s === 3 && form.scrubEnabled && !scrubCron.value) return t('planDialog.cronInvalid', { message: '' })
  return ''
}
function next() {
  error.value = validate(step.value)
  if (!error.value) step.value++
}

// 服务端按字段报错时回到对应的一步
const fieldStep: Record<string, number> = {
  name: 1,
  sources: 1,
  excludes: 1,
  targets: 2,
  cron: 3,
  retention: 3,
  'scrub.cron': 3,
  'scrub.repositoryId': 3,
  notify: 4,
}

async function save() {
  for (const s of [1, 2, 3]) {
    const msg = validate(s)
    if (msg) {
      step.value = s
      error.value = msg
      return
    }
  }
  saving.value = true
  error.value = ''
  const body = {
    name: form.name.trim(),
    enabled: form.enabled,
    sources: form.sources,
    excludes: form.excludes
      .split('\n')
      .map((x) => x.trim())
      .filter(Boolean),
    options: {
      excludeCaches: form.excludeCaches,
      oneFileSystem: form.oneFileSystem,
      ignoreInode: form.ignoreInode,
    },
    cron: cron.value,
    retention: { ...form.retention },
    targets: form.targets,
    // 已删除的渠道不再提交
    notify: {
      channels: form.channels.filter((id) => channels.value.some((c) => c.id === id)),
      events: notifyEvents.filter((e) => form.events.includes(e)),
    },
    scrub: {
      enabled: form.scrubEnabled,
      cron: scrubCron.value,
      ...(form.scrubRepository ? { repositoryId: form.scrubRepository } : {}),
    },
  }
  try {
    const r = editing.value
      ? await api.PUT('/plans/{id}', { params: { path: { id: props.plan!.id } }, body })
      : await api.POST('/plans', { body })
    if (r.error || !r.data) throw toApiError(r.error)
    emit('saved', r.data)
    emit('update:show', false)
  } catch (e) {
    const err = toApiError(e)
    const f = String(err.details?.field ?? '')
    if (fieldStep[f]) step.value = fieldStep[f]
    error.value = errorMessage(err, t, te)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="editing ? t('planDialog.editTitle') : t('planDialog.addTitle')"
    class="plan-dialog"
    :mask-closable="false"
    data-test="plan-dialog"
    @update:show="(v: boolean) => emit('update:show', v)"
  >
    <NSteps :current="step" size="small" class="steps">
      <NStep :title="t('planDialog.steps.sources')" />
      <NStep :title="t('planDialog.steps.targets')" />
      <NStep :title="t('planDialog.steps.schedule')" />
      <NStep :title="t('planDialog.steps.notify')" />
    </NSteps>

    <!-- 1. 源目录 -->
    <NForm v-show="step === 1" :show-feedback="false" class="form" @submit.prevent="next">
      <NFormItem :label="t('planDialog.name')">
        <NInput
          v-model:value="form.name"
          :maxlength="64"
          :placeholder="t('planDialog.namePlaceholder')"
          data-test="plan-name"
        />
      </NFormItem>
      <NFormItem :label="t('planDialog.sources')">
        <div class="col">
          <DirTree v-if="show" v-model="form.sources" @loaded="(root: string) => (sourceRoot = root)">
            <template #empty="{ root }">
              <NAlert type="warning" :show-icon="false" data-test="no-sources">{{
                t('planDialog.noSources', { root: root || sourceRoot })
              }}</NAlert>
            </template>
          </DirTree>
          <div class="eb-muted help">
            <span v-if="form.sources.length" class="eb-mono" data-test="selected-sources">{{
              form.sources.map((s) => `${sourceRoot}/${s}`).join('、')
            }}</span>
            <span v-else>{{ t('planDialog.sourcesHelp', { root: sourceRoot }) }}</span>
          </div>
        </div>
      </NFormItem>
      <NFormItem :label="t('planDialog.excludes')">
        <div class="col">
          <NInput
            v-model:value="form.excludes"
            type="textarea"
            :autosize="{ minRows: 3, maxRows: 8 }"
            class="eb-mono"
            :input-props="{ spellcheck: false }"
            placeholder="*.tmp&#10;node_modules"
            data-test="plan-excludes"
          />
          <div class="eb-muted help">{{ t('planDialog.excludesHelp') }}</div>
        </div>
      </NFormItem>
      <div class="switches">
        <label
          v-for="k in ['excludeCaches', 'oneFileSystem', 'ignoreInode'] as const"
          :key="k"
          class="switch-row"
        >
          <NSwitch v-model:value="form[k]" :data-test="`opt-${k}`" />
          <span class="col">
            <span>{{ t(`planDialog.${k}`) }}</span>
            <span class="eb-muted help">{{ t(`planDialog.${k}Help`) }}</span>
          </span>
        </label>
      </div>
    </NForm>

    <!-- 2. 目标 -->
    <div v-show="step === 2" class="form">
      <NAlert v-if="repositories.length === 0" type="info" :show-icon="false">
        {{ t('planDialog.noRepositories') }}
        <NButton text type="primary" @click="emit('addRepository')">{{
          t('planDialog.addRepository')
        }}</NButton>
      </NAlert>
      <template v-else>
        <div class="eb-muted help">{{ t('planDialog.targetsHelp') }}</div>
        <div class="targets">
          <label v-for="r in repositories" :key="r.id" class="target" :data-test="`target-${r.id}`">
            <NCheckbox
              :checked="form.targets.includes(r.id)"
              @update:checked="(v: boolean) => toggleTarget(r.id, v)"
            />
            <span class="col">
              <span class="tname">{{ r.name }}</span>
              <span class="eb-muted eb-mono help">{{ r.url }}</span>
            </span>
          </label>
        </div>
        <div v-if="form.targets.length > 1" class="order" data-test="target-order">
          <div class="eb-section-label">{{ t('planDialog.targets') }}</div>
          <div v-for="(id, i) in form.targets" :key="id" class="order-row">
            <span class="eb-muted idx">{{ i + 1 }}</span>
            <span class="eb-grow">{{ repoName(id) }}</span>
            <RoundIconButton
              icon="expand_more"
              class="up"
              :label="t('planDialog.moveUp')"
              variant="plain"
              :size="28"
              :icon-size="16"
              :disabled="i === 0"
              @click="move(i, -1)"
            />
            <RoundIconButton
              icon="expand_more"
              :label="t('planDialog.moveDown')"
              variant="plain"
              :size="28"
              :icon-size="16"
              :disabled="i === form.targets.length - 1"
              @click="move(i, 1)"
            />
          </div>
        </div>
      </template>
    </div>

    <!-- 3. 计划与保留 -->
    <NForm v-show="step === 3" :show-feedback="false" class="form">
      <NFormItem :label="t('planDialog.scheduleKind')">
        <SegmentedControl
          v-model="form.schedule.kind"
          :options="kinds"
          :label="t('planDialog.scheduleKind')"
        />
      </NFormItem>
      <div v-if="form.schedule.kind === 'manual'" class="eb-muted help">{{ t('planDialog.manualHelp') }}</div>
      <div v-else-if="form.schedule.kind !== 'custom'" class="when">
        <NFormItem v-if="form.schedule.kind === 'weekly'" :label="t('planDialog.weekday')">
          <NSelect
            v-model:value="form.schedule.weekday"
            :options="weekdays"
            class="sel"
            data-test="weekday"
          />
        </NFormItem>
        <NFormItem v-if="form.schedule.kind === 'monthly'" :label="t('planDialog.monthDay')">
          <NSelect v-model:value="form.schedule.day" :options="monthDays" class="sel" />
        </NFormItem>
        <NFormItem v-if="form.schedule.kind !== 'hourly'" :label="t('planDialog.atTime')">
          <div class="time">
            <NSelect v-model:value="form.schedule.hour" :options="hours" class="sel" data-test="hour" />
            <span>:</span>
            <NSelect v-model:value="form.schedule.minute" :options="minutes" class="sel" data-test="minute" />
          </div>
        </NFormItem>
        <NFormItem v-else :label="t('planDialog.atMinute')">
          <NSelect v-model:value="form.schedule.minute" :options="minutes" class="sel" data-test="minute" />
        </NFormItem>
      </div>
      <NFormItem v-else :label="t('planDialog.cron')">
        <div class="col">
          <NInput
            v-model:value="form.schedule.cron"
            class="eb-mono"
            placeholder="0 2 * * *"
            :input-props="{ spellcheck: false }"
            data-test="cron"
          />
          <div class="eb-muted help">{{ t('planDialog.cronHelp', { tz: timezone || 'UTC' }) }}</div>
        </div>
      </NFormItem>
      <div v-if="cron" class="next" data-test="next-runs">
        <span class="eb-muted">{{ t('planDialog.nextRuns') }}</span>
        <span v-if="cronError" class="bad">{{ t('planDialog.cronInvalid', { message: cronError }) }}</span>
        <span v-for="n in nextRuns" v-else :key="n" class="eb-mono">{{
          formatDateTime(n, timezone || undefined)
        }}</span>
      </div>
      <NFormItem :label="t('planDialog.retention')">
        <div class="col">
          <div class="retention">
            <label v-for="k in retentionKeys" :key="k" class="ret">
              <span class="eb-muted">{{ t(`retention.${k}`) }}</span>
              <NInputNumber
                v-model:value="form.retention[k]"
                :min="0"
                :max="10000"
                :show-button="false"
                size="small"
                :data-test="`keep-${k}`"
                @update:value="(v: number | null) => (form.retention[k] = v ?? 0)"
              >
                <template #suffix>{{ t('retention.unit') }}</template>
              </NInputNumber>
            </label>
          </div>
          <div class="eb-muted help">{{ t('planDialog.retentionHelp') }}</div>
        </div>
      </NFormItem>
      <div class="scrub" data-test="scrub-section">
        <label class="switch-row">
          <NSwitch v-model:value="form.scrubEnabled" data-test="scrub-enabled" />
          <span class="col">
            <span>{{ t('planDialog.scrubEnabled') }}</span>
            <span class="eb-muted help">{{ t('planDialog.scrubHelp') }}</span>
          </span>
        </label>
        <template v-if="form.scrubEnabled">
          <NFormItem :label="t('planDialog.scrubWhen')">
            <SegmentedControl
              v-model="form.scrubSchedule.kind"
              :options="scrubKinds"
              :label="t('planDialog.scrubWhen')"
            />
          </NFormItem>
          <div v-if="form.scrubSchedule.kind !== 'custom'" class="when">
            <NFormItem v-if="form.scrubSchedule.kind === 'weekly'" :label="t('planDialog.weekday')">
              <NSelect v-model:value="form.scrubSchedule.weekday" :options="weekdays" class="sel" />
            </NFormItem>
            <NFormItem v-if="form.scrubSchedule.kind === 'monthly'" :label="t('planDialog.monthDay')">
              <NSelect
                v-model:value="form.scrubSchedule.day"
                :options="monthDays"
                class="sel"
                data-test="scrub-day"
              />
            </NFormItem>
            <NFormItem v-if="form.scrubSchedule.kind !== 'hourly'" :label="t('planDialog.atTime')">
              <div class="time">
                <NSelect v-model:value="form.scrubSchedule.hour" :options="hours" class="sel" />
                <span>:</span>
                <NSelect v-model:value="form.scrubSchedule.minute" :options="minutes" class="sel" />
              </div>
            </NFormItem>
            <NFormItem v-else :label="t('planDialog.atMinute')">
              <NSelect v-model:value="form.scrubSchedule.minute" :options="minutes" class="sel" />
            </NFormItem>
          </div>
          <NFormItem v-else :label="t('planDialog.cron')">
            <NInput
              v-model:value="form.scrubSchedule.cron"
              class="eb-mono"
              placeholder="0 4 1 * *"
              :input-props="{ spellcheck: false }"
              data-test="scrub-cron"
            />
          </NFormItem>
          <NFormItem v-if="form.targets.length > 1" :label="t('planDialog.scrubRepository')">
            <div class="col">
              <NSelect
                :value="form.scrubRepository || form.targets[0]"
                :options="scrubRepoOptions"
                data-test="scrub-repository"
                @update:value="(v: string) => (form.scrubRepository = v === form.targets[0] ? '' : v)"
              />
              <div class="eb-muted help">{{ t('planDialog.scrubRepositoryHelp') }}</div>
            </div>
          </NFormItem>
          <div class="eb-muted help">{{ t('planDialog.scrubCost') }}</div>
        </template>
      </div>
    </NForm>

    <!-- 4. 通知 -->
    <NForm v-show="step === 4" :show-feedback="false" class="form">
      <NFormItem :label="t('planDialog.notifyChannels')" :show-feedback="false">
        <div class="col">
          <div v-if="channels.length === 0" class="eb-muted help" data-test="no-channels">
            {{ t('planDialog.noChannels') }}
            <RouterLink :to="{ name: 'notifications' }" class="eb-link" @click="emit('update:show', false)">{{
              t('nav.notifications')
            }}</RouterLink>
          </div>
          <label v-for="c in channels" :key="c.id" class="check-row" :data-test="`channel-${c.id}`">
            <NCheckbox
              :checked="form.channels.includes(c.id)"
              @update:checked="(v: boolean) => (form.channels = toggle(form.channels, c.id, v))"
            />
            <AppIcon :name="CHANNEL_ICONS[c.type]" :size="16" class="eb-muted" />
            <span>{{ c.name }}</span>
            <span class="eb-muted sub">{{ t(`notify.types.${c.type}`) }}</span>
            <span v-if="!c.enabled" class="eb-spill">{{ t('planDialog.channelDisabled') }}</span>
          </label>
        </div>
      </NFormItem>
      <NFormItem :label="t('planDialog.notifyEvents')" :show-feedback="false">
        <div class="col">
          <div class="events">
            <label v-for="e in notifyEvents" :key="e" class="check-row" :data-test="`event-${e}`">
              <NCheckbox
                :checked="form.events.includes(e)"
                @update:checked="(v: boolean) => (form.events = toggle(form.events, e, v))"
              />
              <span>{{ t(`planDialog.events.${e}`) }}</span>
            </label>
          </div>
          <div class="eb-muted help">{{ t('planDialog.notifyHelp') }}</div>
        </div>
      </NFormItem>
      <label class="switch-row">
        <NSwitch v-model:value="form.enabled" data-test="plan-enabled" />
        <span>{{ t('planDialog.enabled') }}</span>
      </label>
    </NForm>

    <NAlert v-if="error" type="error" class="error" data-test="error">{{ error }}</NAlert>

    <template #footer>
      <div class="footer">
        <NButton v-if="step > 1" :disabled="saving" @click="step--">{{ t('common.back') }}</NButton>
        <span class="eb-grow" />
        <NButton v-if="editing && step < 4" :loading="saving" data-test="save-now" @click="save">{{
          t('planDialog.save')
        }}</NButton>
        <NButton v-if="step < 4" type="primary" data-test="next" @click="next">{{
          t('common.next')
        }}</NButton>
        <NButton v-else type="primary" :loading="saving" data-test="save" @click="save">
          <template #icon><AppIcon name="check" :size="18" /></template>
          {{ editing ? t('planDialog.save') : t('planDialog.create') }}
        </NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.check-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
  font-size: 14px;
  cursor: pointer;
}
.check-row .sub {
  font-size: 12px;
}
.events {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 20px;
}
.steps {
  margin-bottom: 20px;
}
.form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.col {
  display: flex;
  flex-direction: column;
  gap: 6px;
  width: 100%;
  min-width: 0;
}
.help {
  font-size: 12px;
  line-height: 18px;
}
.switches {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.switch-row {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  cursor: pointer;
  font-size: 13px;
}
.targets {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
  overflow: hidden;
}
.target {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 14px;
  border-top: 1px solid var(--eb-line);
  cursor: pointer;
}
.target:first-child {
  border-top: 0;
}
.target:hover {
  background: var(--eb-surface-subtle);
}
.tname {
  font-weight: 600;
}
.order {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.order-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 6px 4px 12px;
  background: var(--eb-surface-subtle);
  border-radius: var(--eb-r-sm);
}
.idx {
  width: 16px;
  font-variant-numeric: tabular-nums;
}
.up :deep(svg) {
  transform: rotate(180deg);
}
.when {
  display: flex;
  gap: 16px;
  flex-wrap: wrap;
}
.time {
  display: flex;
  align-items: center;
  gap: 6px;
}
.sel {
  width: 96px;
}
.next {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 14px;
  font-size: 13px;
}
.bad {
  color: var(--eb-danger);
}
.retention {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px 14px;
}
.ret {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
}
.error {
  margin-top: 14px;
}
.scrub {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 14px;
  border-top: 1px solid var(--eb-line);
}
.footer {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>

<style>
.plan-dialog {
  width: min(680px, calc(100vw - 32px));
}
</style>
