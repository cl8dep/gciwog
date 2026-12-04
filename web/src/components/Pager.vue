<!-- Previous and next pages, like GitLab's keyset pagination. The page is in the query. -->
<script setup lang="ts">
import { computed } from 'vue';
import { useRoute } from 'vue-router';
import Icon from './Icon.vue';

const props = defineProps<{ total: number; perPage: number }>();
const route = useRoute();
const page = computed(() => Number(route.query.page) || 1);
const pages = computed(() => Math.max(1, Math.ceil(props.total / props.perPage)));
const to = (p: number) => ({ query: { ...route.query, page: p > 1 ? p : undefined } });
</script>

<template>
  <nav v-if="pages > 1" class="gl-mt-5 gl-flex gl-items-center gl-justify-center gl-gap-3" aria-label="Pagination">
    <div class="gl-button-group btn-group">
      <RouterLink v-if="page > 1" :to="to(page - 1)" class="btn gl-button btn-default btn-md"><Icon name="chevron-left" cls="s16 gl-fill-current gl-button-icon" /><span class="gl-button-text">Previous</span></RouterLink>
      <button v-else type="button" disabled class="btn gl-button btn-default btn-md disabled"><Icon name="chevron-left" cls="s16 gl-fill-current gl-button-icon" /><span class="gl-button-text">Previous</span></button>
      <RouterLink v-if="page < pages" :to="to(page + 1)" class="btn gl-button btn-default btn-md"><span class="gl-button-text">Next</span><Icon name="chevron-right" cls="s16 gl-fill-current gl-button-icon" /></RouterLink>
      <button v-else type="button" disabled class="btn gl-button btn-default btn-md disabled"><span class="gl-button-text">Next</span><Icon name="chevron-right" cls="s16 gl-fill-current gl-button-icon" /></button>
    </div>
    <span class="gl-text-sm gl-text-subtle">Page {{ page }} of {{ pages }}</span>
  </nav>
</template>
