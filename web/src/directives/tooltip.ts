import type { Directive } from 'vue';

// Replicates GitLab's GlTooltip: dark pill, arrow, appears above element.
export const tooltip: Directive<HTMLElement, string | undefined> = {
  mounted(el, { value }) {
    const text = value ?? el.getAttribute('title') ?? '';
    if (!text) return;
    // Remove native browser tooltip so ours takes over.
    el.removeAttribute('title');
    el.dataset.glTooltip = text;

    let tip: HTMLDivElement | null = null;

    el.addEventListener('mouseenter', () => {
      tip = document.createElement('div');
      tip.className = 'gl-tooltip';
      tip.textContent = el.dataset.glTooltip ?? '';
      document.body.appendChild(tip);

      const r = el.getBoundingClientRect();
      tip.style.left = `${r.left + r.width / 2 + window.scrollX}px`;
      tip.style.top = `${r.top + window.scrollY - 8}px`;
      // After paint, nudge up by own height.
      requestAnimationFrame(() => {
        if (tip) tip.style.top = `${r.top + window.scrollY - tip.offsetHeight - 8}px`;
      });
    });

    el.addEventListener('mouseleave', () => {
      tip?.remove();
      tip = null;
    });
  },

  updated(el, { value }) {
    if (value) el.dataset.glTooltip = value;
  },

  beforeUnmount(el) {
    document.querySelectorAll('.gl-tooltip').forEach(t => t.remove());
    delete el.dataset.glTooltip;
  },
};
