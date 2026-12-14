import { onUnmounted } from 'vue';

type Handler = (data: unknown) => void;
const handlers = new Map<string, Set<Handler>>();
let es: EventSource | null = null;
let refCount = 0;

const KINDS = ['pipeline', 'job', 'runner'] as const;

function connect() {
  if (es) return;
  es = new EventSource('/api/v1/events');
  for (const kind of KINDS) {
    es.addEventListener(kind, (e: MessageEvent) => {
      const data = JSON.parse(e.data);
      handlers.get(kind)?.forEach((h) => h(data));
    });
  }
  es.onerror = () => {
    es?.close();
    es = null;
    setTimeout(connect, 3000);
  };
}

function disconnect() {
  es?.close();
  es = null;
}

export function useEvents(kind: 'pipeline' | 'job' | 'runner', handler: Handler) {
  if (typeof EventSource === 'undefined') return; // SSE not available; callers keep polling
  refCount++;
  connect();
  if (!handlers.has(kind)) handlers.set(kind, new Set());
  handlers.get(kind)!.add(handler);
  onUnmounted(() => {
    handlers.get(kind)!.delete(handler);
    refCount--;
    if (refCount === 0) disconnect();
  });
}
