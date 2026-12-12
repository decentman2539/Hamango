<script setup lang="ts">
import {Check} from '@lucide/vue'
</script>
<template>
  <span class="read-badge" role="img" aria-label="已读" title="已读"><Check :size="15" :stroke-width="3"/></span>
</template>
<style scoped>
.read-badge{position:absolute;top:7px;right:7px;display:grid;place-items:center;width:23px;height:23px;background:var(--accent);color:#181510;border-radius:50%;box-shadow:0 1px 5px #0007}
</style>
