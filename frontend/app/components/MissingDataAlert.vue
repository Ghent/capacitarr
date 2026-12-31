<template>
  <UiAlert v-if="missing.length > 0" variant="destructive" data-slot="missing-data">
    <UnplugIcon class="w-4 h-4" />
    <UiAlertTitle>{{ title }}</UiAlertTitle>
    <UiAlertDescription class="space-y-2">
      <p>{{ $t('missingData.desc', { data }) }}</p>
      <p v-if="dryRun">{{ $t('missingData.dryRun') }}</p>
    </UiAlertDescription>
  </UiAlert>
</template>

<script setup lang="ts">
import { UnplugIcon } from 'lucide-vue-next';
import type { MissingData } from '~/types/api';

const props = defineProps<{
  title: string;
  /** Shows nothing if this is empty. */
  missing: MissingData[];
  dryRun: boolean;
}>();

const { t } = useI18n();

const data = computed(() =>
  props.missing
    .map((m) => t('missingData.source', { kind: t(`missingData.${m.kind}`), app: m.name }))
    .join(', '),
);
</script>
