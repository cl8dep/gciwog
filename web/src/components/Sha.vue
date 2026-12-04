<!-- A short commit SHA, linked to the forge when the pipeline has the URL. -->
<script setup lang="ts">
import { short } from '../format.ts';

defineProps<{ sha: string; url?: string; cls?: string }>();
</script>

<template>
  <a v-if="url" :href="url" :class="['gl-link', cls]">{{ short(sha) }}</a>
  <span v-else :class="cls">{{ short(sha) }}</span>
</template>
