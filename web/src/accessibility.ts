// pa11y issue types in the order they are listed, and the GitLab badge variant of each.
export const a11yTypes = ['error', 'warning', 'notice'];

export function a11yBadge(type: string): string {
  return { error: 'badge-danger', warning: 'badge-warning', notice: 'badge-info' }[type] ?? 'badge-neutral';
}
