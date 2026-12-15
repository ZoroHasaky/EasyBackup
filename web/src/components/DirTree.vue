<script setup lang="ts">
import { NSpin, NTree, type TreeOption } from 'naive-ui'
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, toApiError } from '@/api/client'
import { errorMessage } from '@/api/errors'

// 目录树（docs/04 §2.5 第 1 步）：只列出 /sources 下的目录，展开时再向服务端要下一级（GET /fs），可以多选。
// 勾选是独立的：勾了父目录不会自动勾子目录，服务端会去掉嵌在别的源目录里面的。
const props = defineProps<{ modelValue: string[] }>()
const emit = defineEmits<{ 'update:modelValue': [string[]]; loaded: [root: string, count: number] }>()
const { t, te } = useI18n()

const data = ref<TreeOption[]>([])
const loading = ref(true)
const error = ref('')
const root = ref('')

async function list(path: string): Promise<TreeOption[]> {
  const { data: d, error: e } = await api.GET('/fs', { params: { query: { root: 'sources', path } } })
  if (e || !d) throw toApiError(e)
  root.value = d.root
  return d.entries.map((x) => ({
    key: x.path,
    label: x.name,
    isLeaf: !x.hasChildren,
  }))
}

onMounted(async () => {
  try {
    data.value = await list('')
    emit('loaded', root.value, data.value.length)
  } catch (e) {
    error.value = errorMessage(toApiError(e), t, te)
  } finally {
    loading.value = false
  }
})

async function onLoad(node: TreeOption) {
  try {
    node.children = await list(String(node.key))
  } catch {
    node.children = []
  }
}
</script>

<template>
  <div class="dir-tree" data-test="dir-tree">
    <div v-if="loading" class="state"><NSpin size="small" /></div>
    <div v-else-if="error" class="state error">{{ error }}</div>
    <slot v-else-if="data.length === 0" name="empty" :root="root" />
    <NTree
      v-else
      :data="data"
      checkable
      :cascade="false"
      check-strategy="all"
      block-line
      :checked-keys="props.modelValue"
      :on-load="onLoad"
      expand-on-click
      class="tree"
      @update:checked-keys="(keys: Array<string | number>) => emit('update:modelValue', keys.map(String))"
    >
      <template #empty><span /></template>
    </NTree>
  </div>
</template>

<style scoped>
.dir-tree {
  padding: 6px;
  background: var(--eb-surface);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-md);
}
.state {
  display: grid;
  place-items: center;
  min-height: 80px;
  color: var(--eb-muted);
  font-size: 13px;
}
.tree {
  max-height: 260px;
  overflow: auto;
}
.error {
  color: var(--eb-danger);
}
</style>
