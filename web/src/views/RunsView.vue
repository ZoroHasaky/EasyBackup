<script setup lang="ts">
import { NAlert, NButton, NSelect, NSpin } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'
import type { components } from '@/api/schema'
import PageHeader from '@/components/PageHeader.vue'
import RunList from '@/components/RunList.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { useLiveStore } from '@/stores/live'

type Run = components['schemas']['Run']
type RunKind = components['schemas']['RunKind']
type RunStatus = components['schemas']['RunStatus']

// 运行记录（docs/04 §2.7）：标题旁是类型筛选胶囊，右边按状态筛选。每行是状态、类型和对象、触发方式、
// 开始时间、耗时、摘要。一次任务运行备份到多个目标时合成一组，可以展开。底部“加载更多”。
const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const live = useLiveStore()

const PAGE = 50
const runs = ref<Run[]>([])
const names = ref<{ plans: Record<string, string>; repos: Record<string, string> }>({ plans: {}, repos: {} })
const loading = ref(true)
const loadingMore = ref(false)
const hasMore = ref(false)
const loadError = ref('')

const kind = computed(() => (route.query.kind as RunKind | undefined) ?? undefined)
const status = computed(() => (route.query.status as RunStatus | undefined) ?? undefined)
const planId = computed(() => (route.query.planId as string | undefined) ?? undefined)
const repositoryId = computed(() => (route.query.repositoryId as string | undefined) ?? undefined)

const kinds = ['backup', 'restore', 'prune', 'check', 'selftest', 'scrub'] as const
const statusOptions = computed(() => [
  { value: '', label: t('runs.anyStatus') },
  ...(['running', 'queued', 'success', 'warning', 'failed', 'cancelled', 'interrupted'] as const).map(
    (s) => ({
      value: s,
      label: t(`run.status.${s}`),
    }),
  ),
])

function setQuery(q: Record<string, string | undefined>) {
  void router.replace({ query: { ...route.query, ...q } })
}

async function fetchPage(before?: string): Promise<Run[]> {
  const { data, error } = await api.GET('/runs', {
    params: {
      query: {
        kind: kind.value,
        status: status.value,
        planId: planId.value,
        repositoryId: repositoryId.value,
        before,
        limit: PAGE,
      },
    },
  })
  if (error || !data) throw toApiError(error)
  return data
}

async function loadNames() {
  const [p, r] = await Promise.all([api.GET('/plans'), api.GET('/repositories')])
  names.value = {
    plans: Object.fromEntries((p.data ?? []).map((x) => [x.id, x.name])),
    repos: Object.fromEntries((r.data ?? []).map((x) => [x.id, x.name])),
  }
}

async function load() {
  loadError.value = ''
  try {
    const page = await fetchPage()
    runs.value = page
    hasMore.value = page.length === PAGE
  } catch (e) {
    loadError.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
}
async function more() {
  const last = runs.value.at(-1)
  if (!last) return
  loadingMore.value = true
  try {
    const page = await fetchPage(last.queuedAt)
    runs.value = [...runs.value, ...page]
    hasMore.value = page.length === PAGE
  } finally {
    loadingMore.value = false
  }
}
onMounted(() => {
  void loadNames()
  void load()
})
watch(
  () => route.query,
  () => void load(),
)

// 推送来的记录：已经在列表里的就地更新，新的插到最前面（符合当前筛选时）
const offEvents = live.on((e) => {
  if (e.type !== 'run.updated') return
  const r = e.data
  const i = runs.value.findIndex((x) => x.id === r.id)
  if (i >= 0) {
    runs.value = runs.value.map((x) => (x.id === r.id ? r : x))
    return
  }
  const match =
    (!kind.value || r.kind === kind.value) &&
    (!status.value || r.status === status.value) &&
    (!planId.value || r.planId === planId.value) &&
    (!repositoryId.value || r.repositoryId === repositoryId.value)
  if (match) runs.value = [r, ...runs.value].sort((a, b) => b.queuedAt.localeCompare(a.queuedAt))
  if (r.planId && !names.value.plans[r.planId]) void loadNames()
})
const offReconnect = live.onReconnect(() => void load())
onBeforeUnmount(() => {
  offEvents()
  offReconnect()
})

const filterLabel = computed(() => {
  if (planId.value) return names.value.plans[planId.value] ?? ''
  if (repositoryId.value) return names.value.repos[repositoryId.value] ?? ''
  return ''
})
</script>

<template>
  <PageHeader :title="t('nav.runs')" mobile-only />
  <div class="eb-body">
    <div class="page">
      <div class="head">
        <h1 class="title">{{ t('nav.runs') }}</h1>
        <div class="eb-fpills" data-test="kind-filters">
          <button
            type="button"
            class="eb-fpill"
            :class="{ on: !kind }"
            @click="setQuery({ kind: undefined })"
          >
            {{ t('runs.filters.all') }}
          </button>
          <button
            v-for="k in kinds"
            :key="k"
            type="button"
            class="eb-fpill"
            :class="{ on: kind === k }"
            :data-test="`kind-${k}`"
            @click="setQuery({ kind: k })"
          >
            {{ t(`runs.filters.${k}`) }}
          </button>
        </div>
        <span class="eb-grow" />
        <span v-if="filterLabel" class="eb-pill">
          {{ filterLabel }}
          <button
            type="button"
            class="clear"
            @click="setQuery({ planId: undefined, repositoryId: undefined })"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </span>
        <NSelect
          :value="status ?? ''"
          :options="statusOptions"
          class="status"
          size="small"
          data-test="status-filter"
          @update:value="(v: string) => setQuery({ status: v || undefined })"
        />
      </div>

      <div v-if="loading" class="center"><NSpin /></div>
      <NAlert v-else-if="loadError" type="error" data-test="load-error">
        {{ loadError }}
        <NButton text type="primary" @click="load">{{ t('common.retry') }}</NButton>
      </NAlert>
      <div v-else-if="runs.length === 0" class="eb-card empty eb-muted" data-test="runs-empty">
        {{ t('runs.empty') }}
      </div>
      <RunList v-else :runs="runs" :names="names" class="eb-card">
        <div v-if="hasMore" class="more">
          <NButton text type="primary" :loading="loadingMore" data-test="load-more" @click="more">{{
            t('runs.loadMore')
          }}</NButton>
        </div>
      </RunList>
    </div>
  </div>
</template>

<style scoped>
.page {
  display: flex;
  flex-direction: column;
  gap: var(--eb-s4);
  max-width: 1360px;
  margin: 0 auto;
}
.head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
}
.title {
  margin: 0 8px 0 0;
  font-size: var(--eb-fs-title);
  line-height: var(--eb-lh-title);
  font-weight: 600;
  letter-spacing: -0.3px;
}
.status {
  width: 140px;
}
.clear {
  display: inline-grid;
  place-items: center;
  padding: 0;
  color: var(--eb-muted);
  background: none;
  border: 0;
  cursor: pointer;
}
.center {
  min-height: 36vh;
  display: grid;
  place-items: center;
}
.empty {
  padding: 48px 24px;
  text-align: center;
}
.more {
  display: flex;
  justify-content: center;
  padding: 12px;
  border-top: 1px solid var(--eb-line);
}
@media (max-width: 599px) {
  .title {
    display: none;
  }
  .head {
    flex-wrap: nowrap;
    overflow-x: auto;
  }
}
</style>
