<!-- An icon from the @gitlab/svgs sprite; cls sets size and color, e.g. "s16 gl-fill-current". -->
<script setup lang="ts">
defineProps<{ name: string; cls?: string }>();
</script>

<template>
  <svg :class="['gl-icon', cls]" aria-hidden="true"><use :href="`/vendor/icons.svg#${name}`" /></svg>
</template>
