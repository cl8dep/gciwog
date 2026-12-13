import { createApp } from 'vue';
import App from './App.vue';
import { router } from './router.ts';
import { tooltip } from './directives/tooltip.ts';

createApp(App).use(router).directive('gl-tooltip', tooltip).mount('#app');
