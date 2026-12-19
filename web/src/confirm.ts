// confirmAction asks in a modal, like GitLab's confirmAction (confirm_via_gl_modal), instead of window.confirm.
import { shallowRef } from 'vue';

export interface ConfirmOptions {
  title: string;
  body: string;
  warning?: string;
  primaryText: string;
}

export const pending = shallowRef<(ConfirmOptions & { resolve: (ok: boolean) => void }) | null>(null);

export function confirmAction(o: ConfirmOptions): Promise<boolean> {
  pending.value?.resolve(false);
  return new Promise((resolve) => (pending.value = { ...o, resolve }));
}
