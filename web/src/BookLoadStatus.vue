<script setup lang="ts">
defineProps<{error: string}>()
defineEmits<{retry: []}>()
</script>

<template>
  <p v-if="error" class="wrap" role="alert">
    {{error}}
    <button @click="$emit('retry')">重试</button>
    <RouterLink to="/library">返回书架</RouterLink>
  </p>
  <div v-else class="loading-bar" role="status" aria-label="正在加载卷册"></div>
</template>

<style scoped>
.loading-bar {
  position: fixed;
  top: var(--header-h);
  left: 0;
  right: 0;
  height: 2px;
  z-index: 40;
  background: linear-gradient(90deg, transparent, var(--accent), transparent);
  background-size: 40% 100%;
  animation: loadingSlide 0.9s ease-in-out infinite;
  pointer-events: none;
}
@keyframes loadingSlide {
  0% { background-position: -40% 0; }
  100% { background-position: 140% 0; }
}
</style>
