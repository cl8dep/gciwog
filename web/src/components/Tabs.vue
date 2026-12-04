<!-- Tabs that set a query parameter. The active tab shows count, when given. -->
<script setup lang="ts">
import { useRoute } from 'vue-router';

const props = defineProps<{ param: string; tabs: [string, string][]; count?: number }>();
const route = useRoute();
const current = () => (route.query[props.param] as string) || props.tabs[0][0];
</script>

<template>
  <div class="tabs gl-tabs">
    <div class="gl-tabs-wrapper">
      <ul class="nav gl-tabs-nav" role="tablist">
        <li v-for="[value, text] in tabs" :key="value" class="nav-item" role="presentation">
          <RouterLink
            :to="{ query: value === tabs[0][0] ? {} : { [param]: value } }"
            :class="['nav-link gl-tab-nav-item', { 'active gl-tab-nav-item-active': current() === value }]"
            role="tab"
          >
            <span class="gl-mr-2">{{ text }}</span>
            <span v-if="current() === value && count !== undefined" class="gl-badge badge badge-pill badge-neutral gl-tab-counter-badge"><span class="gl-badge-content">{{ count }}</span></span>
          </RouterLink>
        </li>
      </ul>
    </div>
    <slot />
  </div>
</template>
