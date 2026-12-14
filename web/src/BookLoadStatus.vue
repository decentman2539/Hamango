<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
defineProps<{error: string}>()
defineEmits<{retry: []}>()
</script>

<template>
  <p v-if="error" class="wrap" role="alert">
    {{error}}
    <button @click="$emit('retry')">重试</button>
    <RouterLink to="/library">返回书架</RouterLink>
  </p>
  <LoadingIndicator v-else label="正在加载卷册"/>
</template>
