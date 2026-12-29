<script setup lang="ts">
import ConfirmButton from './ConfirmButton.vue'
import {computed} from 'vue'
import {useRoute} from 'vue-router'
import {RefreshCw} from '@lucide/vue'
import {libraries,scan,scanning,shelfScanning} from './library'
import {user} from './session'
const route=useRoute()
const current=computed(()=>libraries.value.find(l=>l.id===route.params.library))
const label=computed(()=>route.params.library ? '扫描当前书库' : '扫描全部书库')
const busy=computed(()=>scanning.value || shelfScanning.value)
</script>
<template>
  <template v-if="user?.admin">
    <button v-if="route.params.library" :title="label" :aria-label="label" :disabled="busy || !current" @click="scan(false,current?.id)">
      <RefreshCw :size="17" :class="{spinning:busy}" aria-hidden="true"/>
    </button>
    <ConfirmButton v-else :title="label" confirm="确认扫描" :disabled="busy" @confirm="scan()">
      <RefreshCw :size="17" :class="{spinning:busy}" aria-hidden="true"/>
    </ConfirmButton>
  </template>
</template>
<style scoped>
button:not(.armed) {width:40px;height:40px;padding:0}
.spinning {animation:spin 1.2s linear infinite}
@keyframes spin {to {transform:rotate(360deg)}}
</style>
