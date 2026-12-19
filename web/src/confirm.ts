// confirmAction asks in a modal, like GitLab's confirmAction (confirm_via_gl_modal), instead of window.confirm.
import { shallowRef } from 'vue';
import { clip } from './format.ts';

export interface ConfirmOptions {
  title: string;
  body: string;
  warning?: string;
  primaryText: string;
  variant?: 'danger' | 'confirm';
}

export const pending = shallowRef<(ConfirmOptions & { resolve: (ok: boolean) => void }) | null>(null);

export function confirmAction(o: ConfirmOptions): Promise<boolean> {
  pending.value?.resolve(false);
  return new Promise((resolve) => (pending.value = { ...o, resolve }));
}

// A manual job with a manual_confirmation message asks first; a scheduled job or one without a message never does.
export function confirmPlay(j: { name: string; status: string; manual_confirmation?: string }): Promise<boolean> {
  if (j.status !== 'manual' || !j.manual_confirmation) return Promise.resolve(true);
  return confirmAction({ title: `Run ${j.name}?`, body: clip(j.manual_confirmation), primaryText: 'Run job', variant: 'confirm' });
}
