import { onUnmounted, ref } from 'vue';
import { HttpError } from './api.ts';

const POLL_MS = 2000;

// usePoll runs load now and again every 2s while what it shows is active. load fetches, then
// returns a function that applies the result and tells whether to keep polling; a newer run
// discards an older one's result.
export function usePoll(load: () => Promise<() => boolean>) {
  const error = ref<HttpError | null>(null);
  const loaded = ref(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  let seq = 0;
  let alive = true;

  async function run() {
    clearTimeout(timer);
    const mine = ++seq;
    let again: boolean;
    try {
      const apply = await load();
      if (mine !== seq) return;
      again = apply();
      error.value = null;
      loaded.value = true;
    } catch (e) {
      if (mine !== seq) return;
      if (!(e instanceof HttpError)) {
        again = true; // a network hiccup: try again on the next tick
      } else {
        error.value = e;
        again = false;
      }
    }
    if (again && alive) timer = setTimeout(run, POLL_MS);
  }

  onUnmounted(() => {
    alive = false;
    clearTimeout(timer);
  });
  return { run, error, loaded };
}
