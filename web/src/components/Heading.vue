<script setup lang="ts">
defineProps<{ title: string }>();
</script>

<template>
  <header class="gl-mb-5 gl-mt-2 gl-flex gl-flex-wrap gl-items-center gl-justify-between gl-gap-y-3">
    <div class="gl-flex gl-w-full gl-flex-wrap gl-items-start gl-justify-between gl-gap-x-5 gl-gap-y-3 @md/panel:gl-flex-nowrap">
      <h1 class="gl-heading-1 !gl-m-0">{{ title }}</h1>
      <div v-if="$slots.actions" class="page-heading-actions gl-flex gl-shrink-0 gl-flex-wrap gl-items-center gl-gap-3 gl-w-auto"><slot name="actions" /></div>
    </div>
    <div v-if="$slots.default" class="gl-w-full gl-text-subtle"><slot /></div>
  </header>
</template>
