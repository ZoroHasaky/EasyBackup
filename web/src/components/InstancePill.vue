<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useLiveStore } from '@/stores/live'
import { useSessionStore } from '@/stores/session'

// 实例胶囊：实时推送的连接状态圆点和实例名。断开重连期间圆点是黄色（docs/04 §2.2）。
const { t } = useI18n()
const session = useSessionStore()
const live = useLiveStore()
</script>

<template>
  <span class="instance-pill" :title="t(live.connected ? 'instance.connected' : 'instance.reconnecting')">
    <span class="eb-dot" :class="live.connected ? 'success' : 'warning'" />
    <span class="name" data-test="instance-name">{{ session.info?.name }}</span>
  </span>
</template>

<style scoped>
.instance-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 30px;
  padding: 0 10px;
  font-size: 12px;
  line-height: 16px;
  font-weight: 500;
  color: var(--eb-text);
  white-space: nowrap;
  background: var(--eb-field);
  border: 1px solid var(--eb-line);
  border-radius: var(--eb-r-pill);
}
.name {
  max-width: 12em;
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
