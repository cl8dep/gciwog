<script setup lang="ts">
defineProps<{ title: string }>();
</script>

<template>
  <section class="gl-flex gl-flex-col gl-items-center gl-py-8 gl-text-center">
    <h2 class="gl-heading-2">{{ title }}</h2>
    <p v-if="$slots.default" class="gl-text-subtle"><slot /></p>
  </section>
</template>
