<template>
  <UiAlert v-if="bins.length > 0" variant="destructive" data-slot="recycle-bin">
    <Trash2Icon class="w-4 h-4" />
    <UiAlertTitle>{{ title }}</UiAlertTitle>
    <UiAlertDescription class="space-y-2">
      <p v-if="on">{{ $t('recycleBin.on', { apps: on }) }}</p>
      <p v-if="unknown">{{ $t('recycleBin.unknown', { apps: unknown }) }}</p>
      <slot />
    </UiAlertDescription>
  </UiAlert>
</template>

<script setup lang="ts">
import { Trash2Icon } from 'lucide-vue-next';
import type { RecycleBin } from '~/types/api';

const props = defineProps<{
  title: string;
  /** Shows nothing if this is empty. */
  bins: RecycleBin[];
}>();

function names(unknown: boolean): string {
  return props.bins
    .filter((b) => b.unknown === unknown)
    .map((b) => b.name)
    .join(', ');
}

const on = computed(() => names(false));
const unknown = computed(() => names(true));
</script>
