<script setup lang="ts">
import { ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';

const route = useRoute();
const router = useRouter();
const next = (route.query.next as string) || '/';
const providers = ref<string[]>([]);

fetch('/api/v1/user').then((res) => {
  if (res.ok) router.replace(next.startsWith('/') && !next.startsWith('//') ? next : '/');
});
fetch('/auth/providers').then((res) => { if (res.ok) res.json().then((p) => (providers.value = p)); });

function label(p: string) {
  return p.charAt(0).toUpperCase() + p.slice(1);
}
</script>

<template>
  <div class="gl-bg-subtle">
    <main class="gl-flex gl-min-h-screen gl-flex-col gl-items-center gl-justify-center gl-p-5">
      <div class="gl-mb-6 gl-flex gl-items-center gl-gap-3 gl-text-size-h2 gl-font-bold"><img src="/logo.svg" alt="" width="24" height="24" /><span>gciwog</span></div>
      <div class="gl-card gl-w-full gl-max-w-31 gl-p-6">
        <h1 class="gl-heading-2 gl-mb-3 gl-text-center">Sign in</h1>
        <p class="gl-mb-5 gl-text-center gl-text-subtle">You see the pipelines of the repositories you can read.</p>
        <div class="gl-flex gl-flex-col gl-gap-3">
          <a v-for="p in providers" :key="p" :href="`/auth/start?provider=${p}&next=${encodeURIComponent(next)}`" class="btn gl-button btn-confirm btn-md gl-w-full"><span class="gl-button-text">Sign in with {{ label(p) }}</span></a>
        </div>
      </div>
    </main>
  </div>
</template>
