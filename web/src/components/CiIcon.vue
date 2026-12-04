<!-- GitLab's CiIcon: a status icon, linked when to is set, with the label as text or for screen readers. -->
<script setup lang="ts">
import { computed } from 'vue';
import { label } from '../format.ts';
import Icon from './Icon.vue';

const props = defineProps<{ status: string; to?: string; text?: boolean }>();

// Follows GitLab's ci_icon.vue: canceled and canceling are neutral too.
const variant = computed(
  () => ({ success: 'success', pending: 'warning', warning: 'warning', failed: 'danger', running: 'info' })[props.status] ?? 'neutral',
);
const icon = computed(() => `status_${props.status === 'canceling' ? 'canceled' : props.status}_borderless`);
</script>

<template>
  <component :is="to ? 'RouterLink' : 'span'" :to="to" :class="['ci-icon gl-inline-flex gl-items-center gl-text-sm', `ci-icon-variant-${variant}`]">
    <span class="ci-icon-gl-icon-wrapper"><Icon :name="icon" cls="s16 gl-fill-current" /></span>
    <span v-if="text" class="gl-ml-2 gl-mr-3 gl-self-center gl-whitespace-nowrap gl-leading-1">{{ label(status) }}</span>
    <span v-else class="gl-sr-only">Status: {{ label(status) }}</span>
  </component>
</template>
