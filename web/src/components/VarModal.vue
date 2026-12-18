<script setup lang="ts">
import { ref, watch } from 'vue';
import { post, put } from '../api.ts';
import Alert from './Alert.vue';

type DrawerMode = 'var' | 'secret';

export interface VarModalState {
  mode: DrawerMode;
  id?: number;
  key: string;
  value: string;
  env: string;
}

const props = defineProps<{
  modelValue: VarModalState | null;
  scopeParams: string;
}>();

const emit = defineEmits<{
  'update:modelValue': [v: VarModalState | null];
  'saved': [];
}>();

const form = ref<VarModalState | null>(null);
const saving = ref(false);
const saveError = ref('');

watch(() => props.modelValue, v => {
  form.value = v ? { ...v } : null;
  saveError.value = '';
});

function close() {
  emit('update:modelValue', null);
}

async function save() {
  if (!form.value) return;
  saving.value = true;
  saveError.value = '';
  const d = form.value;
  try {
    if (d.mode === 'var') {
      if (d.id) await put(`/vars/${d.id}`, d); else await post(`/vars?${props.scopeParams}`, d);
    } else {
      if (d.id) await put(`/secrets/${d.id}`, d); else await post(`/secrets?${props.scopeParams}`, d);
    }
    close();
    emit('saved');
  } catch (e: any) {
    saveError.value = e.message ?? 'Save failed';
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <Teleport to="body">
    <div v-if="form" class="modal" role="dialog" style="display:block;background:rgba(0,0,0,.5)" @click.self="close">
      <div class="modal-dialog modal-lg" role="document">
        <div class="modal-content">
          <div class="modal-header">
            <h4 class="modal-title">{{ form.id ? 'Edit' : 'Add' }} variable<span v-if="form.env" class="gl-text-subtle" style="font-weight:normal"> in {{ form.env }}</span></h4>
            <button type="button" class="close" aria-label="Close" @click="close">
              <span aria-hidden="true">&times;</span>
            </button>
          </div>
          <form @submit.prevent="save">
            <div class="modal-body" style="display:flex;flex-direction:column;gap:1.25rem">
              <div class="form-group gl-form-group gl-m-0">
                <label class="d-block col-form-label gl-pt-0">Type</label>
                <div class="gl-flex gl-gap-4">
                  <div class="gl-form-radio custom-control custom-radio">
                    <input id="vm-type-var" v-model="form.mode" type="radio" value="var" class="custom-control-input" :disabled="!!form.id" />
                    <label class="custom-control-label" for="vm-type-var">Variable</label>
                  </div>
                  <div class="gl-form-radio custom-control custom-radio">
                    <input id="vm-type-secret" v-model="form.mode" type="radio" value="secret" class="custom-control-input" :disabled="!!form.id" />
                    <label class="custom-control-label" for="vm-type-secret">Secret</label>
                  </div>
                </div>
              </div>
              <div class="form-group gl-form-group gl-m-0">
                <label class="d-block col-form-label gl-pt-0" for="vm-key">Key</label>
                <input id="vm-key" v-model="form.key" type="text" class="gl-form-input form-control gl-font-monospace" placeholder="MY_VARIABLE" required autofocus :readonly="!!form.id" />
              </div>
              <div class="form-group gl-form-group gl-m-0">
                <label class="d-block col-form-label gl-pt-0" for="vm-value">
                  Value<span v-if="form.mode === 'secret' && form.id" class="gl-text-subtle" style="font-weight:normal"> - leave blank to keep current</span>
                </label>
                <textarea v-if="form.mode === 'var'" id="vm-value" v-model="form.value" class="gl-form-input form-control gl-font-monospace" rows="4" placeholder="value" style="resize:vertical" />
                <input v-else id="vm-value" v-model="form.value" type="password" class="gl-form-input form-control" placeholder="secret value" autocomplete="new-password" :required="!form.id" />
                <small v-if="form.mode === 'secret'" class="form-text gl-text-subtle">Encrypted at rest using AES-256-GCM. The value is never returned by the API.</small>
              </div>
              <Alert v-if="saveError" variant="danger" title="Could not save">{{ saveError }}</Alert>
            </div>
            <div class="modal-footer">
              <button type="button" class="btn gl-button btn-default btn-md" @click="close"><span class="gl-button-text">Cancel</span></button>
              <button type="submit" class="btn gl-button btn-confirm btn-md" :disabled="saving">
                <span class="gl-button-text">{{ saving ? 'Saving…' : (form.id ? 'Save changes' : 'Add variable') }}</span>
              </button>
            </div>
          </form>
        </div>
      </div>
    </div>
  </Teleport>
</template>
