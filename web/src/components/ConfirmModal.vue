<!-- GitLab's GlModal confirmation markup (modal-sm, danger primary), driven by confirmAction. -->
<script setup lang="ts">
import { nextTick, onUnmounted, ref, watch } from 'vue';
import { pending } from '../confirm.ts';
import Alert from './Alert.vue';
import Icon from './Icon.vue';

const cancelBtn = ref<HTMLButtonElement | null>(null);

function close(ok: boolean) {
  pending.value?.resolve(ok);
  pending.value = null;
}

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape' && pending.value) close(false);
}
document.addEventListener('keydown', onKey);
onUnmounted(() => document.removeEventListener('keydown', onKey));

// Focus Cancel, so Enter does not delete by accident.
watch(pending, async (p) => {
  if (p) {
    await nextTick();
    cancelBtn.value?.focus();
  }
});
</script>

<template>
  <Teleport to="body">
    <template v-if="pending">
      <div class="modal fade show gl-modal" style="display:block" role="dialog" aria-modal="true" aria-labelledby="confirm-modal-title" @click.self="close(false)">
        <div class="modal-dialog modal-sm">
          <div class="modal-content">
            <header class="modal-header">
              <h2 id="confirm-modal-title" class="modal-title">{{ pending.title }}</h2>
              <button type="button" class="btn btn-default btn-sm gl-button btn-default-tertiary btn-icon" aria-label="Close" @click="close(false)">
                <Icon name="close" cls="s16 gl-fill-current gl-button-icon" />
              </button>
            </header>
            <div class="modal-body">
              <p :class="pending.warning ? 'gl-mb-5' : 'gl-mb-0'" style="white-space:pre-line">{{ pending.body }}</p>
              <Alert v-if="pending.warning" variant="warning" class="!gl-mb-0">{{ pending.warning }}</Alert>
            </div>
            <footer class="modal-footer">
              <button ref="cancelBtn" type="button" class="btn gl-button btn-default btn-md" @click="close(false)"><span class="gl-button-text">Cancel</span></button>
              <button type="button" class="btn gl-button btn-md" :class="pending.variant === 'confirm' ? 'btn-confirm' : 'btn-danger'" @click="close(true)"><span class="gl-button-text">{{ pending.primaryText }}</span></button>
            </footer>
          </div>
        </div>
      </div>
      <div class="modal-backdrop fade show"></div>
    </template>
  </Teleport>
</template>
