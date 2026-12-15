<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'

// 点按钮弹出的小面板。面板一直在页面里（v-show），检查脚本和测试不用先打开也能找到里面的控件。
// 点面板外面或按 Esc 关闭。
const props = withDefaults(defineProps<{ show: boolean; align?: 'left' | 'right' }>(), { align: 'left' })
const emit = defineEmits<{ 'update:show': [boolean] }>()

const root = ref<HTMLElement>()
function onPointer(e: PointerEvent) {
  if (props.show && root.value && !root.value.contains(e.target as Node)) emit('update:show', false)
}
function onKey(e: KeyboardEvent) {
  if (props.show && e.key === 'Escape') emit('update:show', false)
}
onMounted(() => {
  document.addEventListener('pointerdown', onPointer)
  document.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onPointer)
  document.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div ref="root" class="pop-panel">
    <slot name="trigger" />
    <div v-show="show" class="panel" :class="align" role="dialog">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.pop-panel {
  position: relative;
  display: inline-flex;
}
.panel {
  position: absolute;
  top: calc(100% + 8px);
  z-index: 20;
  padding: var(--eb-s3);
  background: var(--eb-surface);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-lg);
  box-shadow: var(--eb-shadow-float);
}
.panel.left {
  left: 0;
}
.panel.right {
  right: 0;
}
</style>
