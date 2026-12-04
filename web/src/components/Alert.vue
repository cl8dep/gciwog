<script setup lang="ts">
import Icon from './Icon.vue';

const props = defineProps<{ variant: 'danger' | 'warning' | 'info' | 'success'; title?: string }>();
const icon = { danger: 'error', warning: 'warning', info: 'information-o', success: 'check-circle' }[props.variant];
</script>

<template>
  <div :class="['gl-alert gl-alert-not-dismissible gl-mb-5', `gl-alert-${variant}`]" role="alert">
    <Icon :name="icon" cls="s16 gl-fill-current gl-alert-icon" />
    <div class="gl-alert-content">
      <h2 v-if="title" class="gl-alert-title">{{ title }}</h2>
      <div class="gl-alert-body"><slot /></div>
    </div>
  </div>
</template>
