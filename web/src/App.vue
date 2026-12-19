<!-- The layout mirrors GitLab's own pages (super sidebar, breadcrumbs, panels) so its stylesheets apply as is. -->
<script setup lang="ts">
import { computed, reactive, ref, watch, watchEffect } from 'vue';
import { useRoute } from 'vue-router';
import { get, session, type User } from './api.ts';
import Avatar from './components/Avatar.vue';
import ConfirmModal from './components/ConfirmModal.vue';
import Icon from './components/Icon.vue';
import { leafCrumb } from './crumb.ts';

const route = useRoute();

const sections = { pipelines: ['Pipelines', '/'], jobs: ['Jobs', '/jobs'], runners: ['Runners', '/admin/runners'], deliveries: ['Deliveries', '/admin/deliveries'], 'server-logs': ['Server Logs', '/admin/server-logs'], forges: ['Forges', '/admin/forges'], orgs: ['Organizations', '/admin/orgs'], repos: ['Repositories', '/admin/repos'] } as const;
type Nav = keyof typeof sections;

const crumbs = computed(() => {
  const nav = route.meta.nav as Nav | undefined;
  if (!nav) return [];
  const [text, href] = sections[nav];
  const out: { text: string; href: string }[] = [{ text, href }];
  if (route.params.id) out.push({ text: `#${route.params.id}`, href: route.path });
  if (route.query.job && leafCrumb.value) out.push({ text: leafCrumb.value, href: route.fullPath });
  if (route.meta.crumb) out.push({ text: route.meta.crumb as string, href: route.path });
  return out;
});

watchEffect(() => {
  const nav = route.meta.nav as Nav | undefined;
  // "Pipeline #3" on a page of one, "Pipelines" on the list.
  const title = (route.meta.title as string) ?? (nav && crumbs.value.map((c, i) => (i === 0 && crumbs.value.length > 1 ? c.text.replace(/s$/, '') : c.text)).join(' '));
  document.title = title ? `${title} · gciwog` : 'gciwog';
});

watch(
  () => route.meta.bare,
  async (bare) => {
    if (!bare && !session.value) session.value = await get<User>('/user');
  },
  { immediate: true },
);

// Sidebar sections fold like GitLab's and remember it across visits.
const folded = reactive<Record<string, boolean>>({
  build: localStorage.getItem('nav-build') === 'closed',
  admin: localStorage.getItem('nav-admin') === 'closed',
});
function toggle(section: string) {
  folded[section] = !folded[section];
  localStorage.setItem(`nav-${section}`, folded[section] ? 'closed' : 'open');
}

// Below GitLab's xl breakpoint the sidebar is off-canvas and opens over the page, closing on navigation.
const xl = window.matchMedia('(min-width: 1200px)');
const wide = ref(xl.matches);
xl.addEventListener('change', (e) => (wide.value = e.matches));
const sidebarOpen = ref(false);
watch(() => route.fullPath, () => (sidebarOpen.value = false));
</script>

<template>
  <RouterView v-if="route.meta.bare" />
  <template v-else>
    <header class="super-topbar gl-grid gl-grid-cols-[1fr_1fr] gl-items-center gl-gap-x-5 sm:gl-grid-cols-[1fr_auto_1fr]">
      <div class="gl-flex gl-items-center gl-gap-3">
        <button
          v-if="!wide"
          type="button"
          class="btn gl-button btn-default-tertiary btn-md btn-icon"
          :aria-label="sidebarOpen ? 'Close sidebar' : 'Open sidebar'"
          :aria-expanded="sidebarOpen"
          aria-controls="super-sidebar"
          @click="sidebarOpen = !sidebarOpen"
        >
          <Icon name="sidebar" cls="s16 gl-fill-current gl-button-icon" />
        </button>
        <RouterLink class="brand-logo gl-inline-flex gl-items-center gl-gap-3 gl-rounded-base gl-p-2 gl-font-bold gl-text-default !gl-no-underline" to="/">
          <img class="product-logo" src="/logo.svg" alt="" width="24" height="24" /><span>gciwog</span>
        </RouterLink>
      </div>
      <div v-if="session?.read_only" class="gl-col-start-3 gl-flex gl-items-center gl-justify-end">
        <span class="gl-badge badge badge-pill badge-neutral" title="Anyone can see pipelines and jobs here, and nobody can change anything"><span class="gl-badge-content">Read-only</span></span>
      </div>
      <div v-else-if="session && !session.local" class="gl-col-start-3 gl-flex gl-items-center gl-justify-end gl-gap-3">
        <span class="gl-inline-flex gl-items-center gl-gap-2" :title="session.login"><Avatar :author="{ name: session.name }" :size="24" /><span class="gl-text-sm">{{ session.name }}</span></span>
        <form method="post" action="/auth/logout"><button type="submit" class="btn gl-button btn-default btn-sm"><span class="gl-button-text">Sign out</span></button></form>
      </div>
    </header>
    <div :class="['layout-page page-with-super-sidebar', { 'page-with-super-sidebar-collapsed': !wide && !sidebarOpen }]">
      <div class="super-sidebar-overlay" @click="sidebarOpen = false"></div>
      <div class="super-sidebar-wrapper">
        <nav id="super-sidebar" class="super-sidebar" aria-label="Primary navigation">
          <div class="contextual-nav gl-flex gl-grow gl-flex-col gl-overflow-hidden gl-pt-2">
            <div class="super-sidebar-context-header gl-m-0 gl-flex gl-items-center gl-gap-2 gl-px-5 gl-pb-3 gl-pt-2 gl-font-bold gl-leading-reset gl-mt-1"><span class="gl-min-w-0 gl-grow">CI/CD</span></div>
            <div class="gl-relative gl-px-3 gl-py-2">
              <template v-for="group in session?.admin ? ['build', 'admin'] : ['build']" :key="group">
                <button
                  type="button"
                  :class="['gl-nav-item gl-nav-item-indicator-left gl-nav-item-has-start-slot gl-nav-item-has-end-slot gl-relative gl-mb-1 gl-w-full', { 'gl-mt-3': group !== 'build' }]"
                  :aria-controls="`nav-${group}`"
                  :aria-expanded="!folded[group]"
                  @click="toggle(group)"
                >
                  <span class="gl-nav-item-slot"><Icon :name="group === 'build' ? 'rocket' : 'admin'" cls="s16 gl-fill-current" /></span>
                  <span class="gl-nav-item-label"><span class="gl-truncate-end menu-section-button-label">{{ group === 'build' ? 'Build' : 'Admin' }}</span></span>
                  <span class="gl-nav-item-slot"><Icon :name="folded[group] ? 'chevron-right' : 'chevron-down'" cls="s16 gl-fill-current" /></span>
                </button>
                <ul v-show="!folded[group]" :id="`nav-${group}`" class="gl-m-0 gl-list-none gl-p-0">
                  <li
                    v-for="nav in group === 'build' ? (['pipelines', 'jobs'] as const) : (['runners', 'deliveries', 'server-logs', 'forges', 'orgs', 'repos'] as const)"
                    :key="nav"
                    class="gl-relative"
                  >
                    <RouterLink
                      :class="['gl-nav-item gl-nav-item-indicator-left gl-nav-item-has-start-slot super-sidebar-nav-item gl-mb-1 gl-px-2', { selected: route.meta.nav === nav }]"
                      :to="sections[nav][1]"
                      :aria-current="route.meta.nav === nav ? 'page' : undefined"
                    >
                      <!-- Like GitLab, items of a section have no icon: an empty slot lines their text up under the section's. -->
                      <span class="gl-nav-item-slot"><span class="gl-relative gl-flex gl-h-6 gl-w-6"></span></span>
                      <span class="gl-nav-item-label"><span class="gl-inline-block gl-grow gl-py-2 gl-leading-16 gl-break-anywhere nav-item-link-label">{{ sections[nav][0] }}</span></span>
                    </RouterLink>
                  </li>
                </ul>
              </template>
            </div>
          </div>
          <div class="gl-flex gl-flex-col gl-gap-1 gl-sticky gl-bottom-0 gl-bg-strong gl-mx-5 gl-border-t gl-border-t-default gl-py-4 gl-text-sm gl-text-subtle">
            <span class="gl-font-bold gl-text-default">About</span>
            <span>gciwog by Arael Espinosa</span>
            <a href="mailto:contact@araelespinosa.dev">contact@araelespinosa.dev</a>
            <a href="https://github.com/cl8dep/gciwog" target="_blank" rel="noopener">Source on GitHub</a>
            <a href="https://github.com/cl8dep/gciwog/wiki" target="_blank" rel="noopener">Documentation</a>
            <span v-if="session?.version">
              Version
              <a v-if="/^v\d/.test(session.version)" :href="`https://github.com/cl8dep/gciwog/releases/tag/${session.version}`" target="_blank" rel="noopener">{{ session.version }}</a>
              <template v-else>{{ session.version }}</template>
            </span>
          </div>
        </nav>
      </div>
      <div class="panels-container gl-flex gl-gap-3">
        <div class="content-panels gl-flex-1 gl-w-full gl-flex gl-gap-0 gl-relative gl-@container/content-panels">
          <div class="paneled-view static-panel content-wrapper">
            <div class="panel-header gl-@container/panel">
              <div class="panel-header-inner">
                <nav class="gl-breadcrumbs" aria-label="Breadcrumb">
                  <ol class="gl-breadcrumb-list breadcrumb">
                    <li v-for="c in crumbs" :key="c.href + c.text" class="gl-breadcrumb-item gl-breadcrumb-item-sm">
                      <RouterLink :to="c.href"><span class="gl-align-middle">{{ c.text }}</span></RouterLink>
                    </li>
                  </ol>
                </nav>
              </div>
            </div>
            <div class="panel-content">
              <div class="panel-content-inner">
                <div class="container-fluid">
                  <main class="content gl-@container/panel" id="content-body">
                    <RouterView :key="route.path" />
                  </main>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </template>
  <ConfirmModal />
</template>
