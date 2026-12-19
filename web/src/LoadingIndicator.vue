<script setup lang="ts">
defineProps<{label:string; inline?:boolean; immediate?:boolean}>()
</script>

<template>
  <span role="status" :aria-label="label" class="loading-indicator" :class="{inline, immediate}">
    <span class="mascot" aria-hidden="true"></span>
  </span>
</template>

<style scoped>
.loading-indicator {
  display:grid;
  place-items:center;
  pointer-events:none;
  position:fixed;
  inset:var(--header-h) 0 0;
  z-index:5;
}
@media (min-width:900px) {
  .app-shell.has-user:not(.sidebar-collapsed,.reading) .loading-indicator:not(.inline) {left:var(--sidebar-width)}
}
.app-shell:is(.reading,:not(.has-user)) .loading-indicator {top:0}
.loading-indicator.inline {
  display:inline-grid;
  position:static;
  vertical-align:middle;
}
.mascot {
  display:block;
  position:relative;
  width:64px;
  aspect-ratio:1;
  border-radius:24%;
  box-shadow:var(--logo-shadow);
  background:url('/logo.png') center / contain no-repeat;
  animation:appear .12s .15s backwards;
}
.inline .mascot {width:1.5em}
.immediate .mascot {animation:none}
@keyframes appear {from {opacity:0}}
@media (prefers-reduced-motion:no-preference) {
  /* Pivot around the spine of the book in the logo. */
  .mascot::after {
    content:"";
    position:absolute;
    left:50%;
    top:56%;
    width:39%;
    height:40%;
    background:linear-gradient(90deg,#bec5d0,transparent 28%),
      linear-gradient(#fff 20%,#88909e 20% 25%,#fff 25% 43%,#88909e 43% 48%,#fff 48%);
    clip-path:polygon(0 14%,42% 1%,100% 0,92% 82%,45% 87%,0 100%);
    transform-origin:left center;
    animation:turn 1.25s ease-in-out infinite;
  }
}
@keyframes turn {
  0%,12% {transform:perspective(100px) rotateY(0);opacity:0}
  21%,63% {opacity:1}
  43% {transform:perspective(100px) translateY(-9%) rotateY(-88deg)}
  76%,100% {transform:perspective(100px) rotateY(-180deg);opacity:0}
}
@media (prefers-reduced-motion:reduce) {
  .mascot {animation-duration:0s}
}
</style>
