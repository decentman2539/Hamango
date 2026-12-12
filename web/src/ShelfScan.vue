<script setup lang="ts">
import {computed} from 'vue'
import {useRoute} from 'vue-router'
import {RefreshCw} from '@lucide/vue'
import {libraries,scan,scanning} from './library'
import {user} from './session'
const route=useRoute()
const current=computed(()=>libraries.value.find(l=>String(l.id)===route.params.library))
const label=computed(()=>route.params.library ? '扫描当前书库' : '扫描全部书库')
</script>
<template>
  <button v-if="user?.admin" :title="label" :aria-label="label" :disabled="scanning || (!!route.params.library && !current)"
    @click="scan(false,current?.id)"><RefreshCw :size="17" :class="{spinning:scanning}" aria-hidden="true"/></button>
</template>
<style scoped>
button {width:40px;height:40px;padding:0}
.spinning {animation:spin 1.2s linear infinite}
@keyframes spin {to {transform:rotate(360deg)}}
</style>
