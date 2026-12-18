import { createRouter, createWebHistory } from 'vue-router';

// meta.nav selects the sidebar item and the first breadcrumb. meta.bare pages have no layout.
export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: () => import('./pages/Pipelines.vue'), meta: { nav: 'pipelines' } },
    { path: '/pipelines/new', component: () => import('./pages/NewPipeline.vue'), meta: { nav: 'pipelines', crumb: 'Run pipeline' } },
    { path: '/pipelines/:id(\\d+)', component: () => import('./pages/Pipeline.vue'), meta: { nav: 'pipelines' } },
    { path: '/jobs', component: () => import('./pages/Jobs.vue'), meta: { nav: 'jobs' } },
    { path: '/jobs/:id(\\d+)', component: () => import('./pages/Job.vue'), meta: { nav: 'jobs' } },
    { path: '/admin/runners', component: () => import('./pages/Runners.vue'), meta: { nav: 'runners' } },
    { path: '/admin/runners/new', component: () => import('./pages/NewRunner.vue'), meta: { nav: 'runners', crumb: 'New' } },
    { path: '/admin/deliveries', component: () => import('./pages/Deliveries.vue'), meta: { nav: 'deliveries' } },
    { path: '/admin/server-logs', component: () => import('./pages/ServerLogs.vue'), meta: { nav: 'server-logs' } },
    { path: '/admin/forges', component: () => import('./pages/Forges.vue'), meta: { nav: 'forges' } },
    { path: '/admin/forges/:forge/settings', component: () => import('./pages/ScopeSettings.vue'), meta: { nav: 'forges', crumb: 'Settings' } },
    { path: '/admin/forges/:forge/orgs/:org/settings', component: () => import('./pages/ScopeSettings.vue'), meta: { nav: 'orgs', crumb: 'Settings' } },
    { path: '/admin/orgs', component: () => import('./pages/Organizations.vue'), meta: { nav: 'orgs' } },
    { path: '/admin/repos', component: () => import('./pages/Repos.vue'), meta: { nav: 'repos' } },
    { path: '/admin/repos/detail', component: () => import('./pages/RepoDetail.vue'), meta: { nav: 'repos' } },
    { path: '/login', component: () => import('./pages/Login.vue'), meta: { bare: true, title: 'Sign in' } },
    { path: '/:rest(.*)*', component: () => import('./pages/NotFound.vue'), meta: { title: 'Not found' } },
  ],
});
