<!-- A repository name with its forge's logo; local pipelines and unknown forges get a generic icon. -->
<script setup lang="ts">
import { forgeMeta } from '../forges.ts';
import Icon from './Icon.vue';

defineProps<{ forge?: string; repo: string }>();
</script>

<template>
  <span class="gl-inline-flex gl-max-w-full gl-items-center gl-gap-2 gl-align-bottom" :title="forge ? `${repo} on ${forgeMeta[forge]?.label ?? forge}` : repo">
    <img v-if="forge && forgeMeta[forge]" :src="forgeMeta[forge].logo" width="16" height="16" :alt="forgeMeta[forge].label" class="gl-shrink-0" style="object-fit:contain;border-radius:2px" />
    <Icon v-else name="repository" cls="s16 gl-fill-icon-subtle gl-shrink-0" />
    <span class="gl-truncate">{{ repo }}</span>
  </span>
</template>
