<script setup lang="ts">
defineProps<{account:{id:number; avatar?:string}}>()
</script>

<template>
  <span class="avatar" aria-hidden="true">
    <img v-if="account.avatar" :src="'data:image/jpeg;base64,'+account.avatar" alt="">
    <span v-else class="hamster" :style="{filter:'hue-rotate('+Math.round(account.id * 137.508 % 360)+'deg)'}"/>
  </span>
</template>

<style scoped>
.avatar {display:inline-grid; place-items:center; flex:none; width:34px; height:34px; border-radius:50%;
  overflow:hidden}
.hamster {width:100%; height:100%; background:#fff1d6 url('/logo.svg') center 45% / 95% no-repeat}
img {width:100%; height:100%; object-fit:cover}
</style>
