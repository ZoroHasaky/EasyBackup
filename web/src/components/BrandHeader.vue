<script setup lang="ts">
import { LOGO_URL } from '@/utils/assets'

// 登录和初始化向导的表单顶部：桌面双栏模式下标志在左侧品牌板，这里只有标题；窄屏和手机上显示标志和标题。
defineProps<{ title: string; subtitle?: string }>()
</script>

<template>
  <header class="brand-header">
    <img :src="LOGO_URL" :alt="$t('app.name')" width="48" height="48" class="logo" />
    <h1>{{ title }}</h1>
    <div v-if="subtitle" class="sub" data-test="brand-subtitle">{{ subtitle }}</div>
  </header>
</template>

<style scoped>
.brand-header {
  margin-bottom: 24px;
}
.logo {
  display: none;
  margin-bottom: 16px;
  border-radius: 12px;
}
h1 {
  margin: 0;
  font-size: var(--eb-fs-title);
  line-height: var(--eb-lh-title);
  font-weight: 600;
  letter-spacing: -0.3px;
}
.sub {
  margin-top: 6px;
  font-size: 13px;
  line-height: 19px;
  color: var(--eb-muted);
}
@media (max-width: 859px) {
  .logo {
    display: block;
  }
}
</style>
