<!-- A repository name with its forge's logo, linked to the repository when its URL is known; local
pipelines and unknown forges get a generic icon. -->
<script setup lang="ts">
import { forgeMeta } from '../forges.ts';
import Icon from './Icon.vue';

defineProps<{ forge?: string; repo: string; url?: string }>();
</script>

<template>
  <component
    :is="url ? 'a' : 'span'"
    :href="url"
    :target="url ? '_blank' : undefined"
    :rel="url ? 'noopener noreferrer' : undefined"
    class="gl-inline-flex gl-max-w-full gl-items-center gl-gap-2 gl-align-bottom"
    :title="forge ? `${repo} on ${forgeMeta[forge]?.label ?? forge}` : repo"
  >
    <img v-if="forge && forgeMeta[forge]" :src="forgeMeta[forge].logo" width="16" height="16" :alt="forgeMeta[forge].label" class="gl-shrink-0" style="object-fit:contain;border-radius:2px" />
    <Icon v-else name="repository" cls="s16 gl-fill-icon-subtle gl-shrink-0" />
    <span class="gl-truncate">{{ repo }}</span>
  </component>
</template>
