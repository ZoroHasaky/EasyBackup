<script setup lang="ts">
import { NButton } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import type { components } from '@/api/schema'
import { formatBytes, formatDateTime } from '@/utils/format'
import { dotClass, groupStatus, runDuration, spillClass } from '@/utils/runs'

type Run = components['schemas']['Run']

// 运行记录的列表（docs/04 §2.7）：每行是状态、类型和对象、触发方式、开始时间、耗时、摘要。
// 一次任务运行备份到多个目标时合成一组，可以展开。运行记录页和概览页的“最近运行”共用。
const props = defineProps<{
  runs: Run[]
  names: { plans: Record<string, string>; repos: Record<string, string> }
}>()
const { t } = useI18n()
const expanded = ref<Set<string>>(new Set())

interface Row {
  key: string
  runs: Run[]
  status: string
  head: Run
}
// 同一个 groupId 的记录合成一组（各目标按入队顺序）
const rows = computed<Row[]>(() => {
  const out: Row[] = []
  const byGroup = new Map<string, Row>()
  for (const r of props.runs) {
    const g = r.groupId
    if (g && byGroup.has(g)) {
      byGroup.get(g)!.runs.unshift(r)
      continue
    }
    const row: Row = { key: g ?? r.id, runs: [r], status: r.status, head: r }
    if (g) byGroup.set(g, row)
    out.push(row)
  }
  for (const row of out) {
    row.status = groupStatus(row.runs.map((r) => r.status))
    row.head = row.runs[0]!
  }
  return out
})

function toggle(key: string) {
  const s = new Set(expanded.value)
  if (s.has(key)) s.delete(key)
  else s.add(key)
  expanded.value = s
}

function objectName(r: Run): string {
  const plan = r.planId ? (props.names.plans[r.planId] ?? t('runs.deletedPlan')) : ''
  const repo = r.repositoryId ? (props.names.repos[r.repositoryId] ?? t('runs.deletedRepository')) : ''
  return [plan, repo].filter(Boolean).join(' → ')
}
function rowObject(row: Row): string {
  if (row.runs.length === 1) return objectName(row.head)
  const plan = row.head.planId ? (props.names.plans[row.head.planId] ?? t('runs.deletedPlan')) : ''
  return `${plan} · ${t('runs.targets', { n: row.runs.length })}`
}

interface BackupSummary {
  backup?: { files_new?: number; data_added?: number }
}
interface OtherSummary {
  restore?: { files_restored?: number; bytes_restored?: number }
  prune?: { bytes?: { remove_total?: number } }
  check?: { num_errors?: number }
  // 源文件检查（ScrubSummary）
  suspectCount?: number
  fileErrors?: number
  // 覆盖源文件（kind 是 restore）
  mode?: string
  files?: { error?: string }[]
}
function summaryText(rs: Run[]): string {
  const first = rs[0]
  if (!first) return ''
  const o = first.summary as OtherSummary
  if (first.kind === 'restore' && o.mode === 'replace')
    return t('runs.summaryReplace', { n: (o.files ?? []).filter((f) => !f.error).length })
  if (first.kind === 'restore' && o.restore)
    return t('runs.summaryRestore', {
      files: o.restore.files_restored ?? 0,
      bytes: formatBytes(o.restore.bytes_restored ?? 0),
    })
  if (first.kind === 'prune' && o.prune)
    return t('runs.summaryPrune', { bytes: formatBytes(o.prune.bytes?.remove_total ?? 0) })
  if (first.kind === 'check' && o.check)
    return o.check.num_errors
      ? t('runs.summaryCheckErrors', { n: o.check.num_errors })
      : t('runs.summaryCheck')
  if (first.kind === 'scrub' && (first.status === 'success' || first.status === 'warning')) {
    const parts: string[] = []
    if (o.suspectCount) parts.push(t('runs.summaryScrubFound', { n: o.suspectCount }))
    if (o.fileErrors) parts.push(t('runs.summaryScrubUnreadable', { n: o.fileErrors }))
    const files = (first.summary as BackupSummary & { backup?: { total_files_processed?: number } }).backup
      ?.total_files_processed
    return parts.length ? parts.join(' · ') : t('runs.summaryScrub', { files: files ?? 0 })
  }
  if (first.kind !== 'backup') return ''
  let files = 0
  let bytes = 0
  let any = false
  for (const r of rs) {
    const b = (r.summary as BackupSummary).backup
    if (b) {
      any = true
      files += b.files_new ?? 0
      bytes += b.data_added ?? 0
    }
  }
  return any ? t('runs.summaryBackup', { files, bytes: formatBytes(bytes) }) : ''
}

function rowTime(rs: Run[]) {
  const started = rs
    .map((r) => r.startedAt)
    .filter(Boolean)
    .sort()[0]
  const finished = rs.every((r) => r.finishedAt)
    ? rs
        .map((r) => r.finishedAt!)
        .sort()
        .at(-1)
    : undefined
  return { startedAt: started, finishedAt: finished }
}
</script>

<template>
  <div class="list">
    <template v-for="row in rows" :key="row.key">
      <div class="tr" :data-test="`run-row-${row.head.id}`">
        <span class="st">
          <span class="eb-spill" :class="spillClass(row.status)">
            <span class="eb-dot" :class="dotClass(row.status)" />{{ t(`run.status.${row.status}`) }}
          </span>
        </span>
        <span class="obj">
          <RouterLink :to="{ name: 'run', params: { id: row.head.id } }" class="kind">{{
            t(`run.kind.${row.head.kind}`)
          }}</RouterLink>
          <span class="eb-muted sub">{{ rowObject(row) }}</span>
        </span>
        <span class="eb-muted trig">{{ t(`runs.trigger.${row.head.trigger}`) }}</span>
        <span class="eb-mono time">{{
          formatDateTime(rowTime(row.runs).startedAt ?? row.head.queuedAt)
        }}</span>
        <span class="eb-mono eb-muted dur">{{ runDuration(rowTime(row.runs), t) }}</span>
        <span class="eb-muted sub sum">{{ summaryText(row.runs) }}</span>
        <span class="ops">
          <NButton
            v-if="row.runs.length > 1"
            text
            size="small"
            :data-test="`expand-${row.head.id}`"
            @click="toggle(row.key)"
          >
            {{ expanded.has(row.key) ? t('runs.collapse') : t('runs.expand') }}
          </NButton>
        </span>
      </div>
      <template v-if="row.runs.length > 1 && expanded.has(row.key)">
        <div v-for="r in row.runs" :key="r.id" class="tr child" :data-test="`run-child-${r.id}`">
          <span class="st">
            <span class="eb-spill" :class="spillClass(r.status)">
              <span class="eb-dot" :class="dotClass(r.status)" />{{ t(`run.status.${r.status}`) }}
            </span>
          </span>
          <span class="obj">
            <RouterLink :to="{ name: 'run', params: { id: r.id } }" class="kind">{{
              r.repositoryId ? (names.repos[r.repositoryId] ?? t('runs.deletedRepository')) : ''
            }}</RouterLink>
          </span>
          <span class="trig" />
          <span class="eb-mono time">{{ r.startedAt ? formatDateTime(r.startedAt) : '' }}</span>
          <span class="eb-mono eb-muted dur">{{ runDuration(r, t) }}</span>
          <span class="eb-muted sub sum">{{ summaryText([r]) || r.error }}</span>
          <span class="ops" />
        </div>
      </template>
    </template>
    <slot />
  </div>
</template>

<style scoped>
.tr {
  display: grid;
  grid-template-columns: 110px minmax(220px, 1.4fr) 60px 140px 100px minmax(160px, 1fr) 60px;
  align-items: center;
  gap: 12px;
  min-height: 60px;
  padding: 8px 16px;
  font-size: 13px;
  border-top: 1px solid var(--eb-line);
}
.tr:first-child {
  border-top: 0;
}
.tr:hover {
  background: var(--eb-surface-subtle);
}
.tr.child {
  min-height: 44px;
  padding-left: 40px;
  background: var(--eb-surface-subtle);
}
.obj {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.kind {
  font-weight: 600;
  color: var(--eb-text);
  text-decoration: none;
}
.kind:hover {
  color: var(--eb-primary-text);
}
.sub {
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ops {
  display: flex;
  justify-content: flex-end;
}

/* 中等宽度：去掉触发方式和摘要 */
@media (max-width: 1099px) {
  .tr {
    grid-template-columns: 110px minmax(0, 1fr) 140px 90px 60px;
  }
  .trig,
  .sum {
    display: none;
  }
}
/* 手机（docs/04 §2.2）：两行。第一行是类型和对象，第二行是状态、开始时间和耗时 */
@media (max-width: 599px) {
  .tr {
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-areas:
      'obj ops'
      'st meta';
    row-gap: 6px;
    padding: 10px 14px;
  }
  .tr.child {
    padding-left: 26px;
  }
  .obj {
    grid-area: obj;
  }
  .ops {
    grid-area: ops;
  }
  .st {
    grid-area: st;
  }
  .time {
    grid-area: meta;
    justify-self: end;
    font-size: 12px;
  }
  .dur {
    display: none;
  }
}
</style>
