<script setup lang="ts">
import { computed } from 'vue';
import { useRoute } from 'vue-router';
import ForkPolicy from '../components/ForkPolicy.vue';
import ScopeVariables from '../components/ScopeVariables.vue';
import Tabs from '../components/Tabs.vue';
import { forgeMeta } from '../forges.ts';

const route = useRoute();
const forge = computed(() => String(route.params.forge ?? ''));
const org = computed(() => String(route.params.org ?? ''));
const forgeLabel = computed(() => forgeMeta[forge.value]?.label ?? forge.value);
const tab = computed(() => (route.query.tab as string) || 'variables');
</script>

<template>
  <div class="gl-mb-6">
    <div class="gl-flex gl-items-center gl-gap-2 gl-text-subtle gl-text-sm gl-mb-1">
      <RouterLink class="gl-link" to="/admin/forges">{{ forgeLabel }}</RouterLink>
      <template v-if="org">
        <span>/</span>
        <RouterLink class="gl-link" :to="`/admin/orgs?forge=${encodeURIComponent(forge)}`">{{ org }}</RouterLink>
      </template>
    </div>
    <h1 class="gl-heading-1 gl-m-0">{{ org || forgeLabel }}</h1>
    <p class="gl-text-subtle gl-mt-2 gl-mb-0">
      {{ org ? `Applies to every repository of ${org}, unless a repository sets its own.` : `Applies to every organization and repository on ${forgeLabel}, unless they set their own.` }}
    </p>
  </div>
  <Tabs param="tab" :tabs="[['variables', 'Variables'], ['settings', 'Settings']]">
    <div class="gl-mt-5">
      <ScopeVariables v-if="tab === 'variables'" :key="`${forge}/${org}`" />
      <ForkPolicy v-else :forge="forge" :org="org || undefined" />
    </div>
  </Tabs>
</template>
