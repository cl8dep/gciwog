<script lang="ts">
import { defineComponent, h, type VNode } from 'vue';
import { markdown, type Inline } from '../markdown.ts';

const el = (i: Inline): VNode | string => {
  switch (i.t) {
    case 'code': return h('code', i.v);
    case 'b': return h('strong', i.v);
    case 'i': return h('em', i.v);
    case 'a': return h('a', { href: i.href, target: '_blank', rel: 'noopener noreferrer' }, i.v);
    default: return i.v;
  }
};

export default defineComponent({
  props: { text: { type: String, required: true } },
  setup: (props) => () =>
    h('div', { style: 'overflow-wrap:anywhere;word-break:normal;white-space:pre-wrap' },
      markdown(props.text).map((b) => {
        if (b.t === 'pre') return h('pre', { class: 'gl-whitespace-pre-wrap' }, b.v);
        if (b.t === 'p') return h('p', { class: 'gl-mb-3' }, b.c.map(el));
        return h(b.t, { class: 'gl-mb-3', style: 'white-space:normal' }, b.items.map((c) => h('li', c.map(el))));
      })),
});
</script>
