import { onUnmounted, ref, watch } from 'vue';

export const now = ref(Date.now());
let users = 0;
let timer: ReturnType<typeof setInterval> | undefined;

// One shared timer ticks `now` while at least one component says something is running.
export function useTicker(running: () => boolean) {
  let on = false;
  const set = (v: boolean) => {
    if (v === on) return;
    on = v;
    users += v ? 1 : -1;
    if (users === 1 && v) timer = setInterval(() => (now.value = Date.now()), 1000);
    if (users === 0) clearInterval(timer);
  };
  watch(running, set, { immediate: true });
  onUnmounted(() => set(false));
}
