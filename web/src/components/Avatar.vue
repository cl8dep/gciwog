<!-- GitLab's GlAvatar: the picture when there is one, else an identicon with the name's first letter. -->
<script setup lang="ts">
import { ref, watch } from 'vue';
import type { Author } from '../api.ts';

const props = defineProps<{ author: Author; size: number }>();
const broken = ref(false);
watch(() => props.author.avatar, () => (broken.value = false));
</script>

<template>
  <img
    v-if="author.avatar && !broken"
    :src="author.avatar"
    :alt="author.name"
    :title="author.name"
    :width="size"
    :height="size"
    loading="lazy"
    :class="['gl-avatar gl-avatar-circle', `gl-avatar-s${size}`]"
    @error="broken = true"
  />
  <span
    v-else
    :class="['gl-avatar gl-avatar-identicon gl-avatar-circle avatar-letter', `gl-avatar-s${size}`, `gl-avatar-identicon-bg${(author.name.length % 7) + 1}`]"
    :title="author.name"
    role="img"
    :aria-label="author.name"
    >{{ author.name.trim().charAt(0).toUpperCase() || '?' }}</span
  >
</template>

<style scoped>
/* GitLab's identicon font fills the circle edge to edge; leave room around the letter. */
.avatar-letter {
  font-size: calc(var(--avatar-size, 1em) * 0.45);
  font-weight: 600;
}
.gl-avatar-s16.avatar-letter { --avatar-size: 16px; }
.gl-avatar-s24.avatar-letter { --avatar-size: 24px; }
.gl-avatar-s32.avatar-letter { --avatar-size: 32px; }
</style>
