<template>
  <UiCard
    v-motion
    :initial="{ opacity: 0, y: 12 }"
    :enter="{ opacity: 1, y: 0 }"
    class="overflow-hidden"
  >
    <UiCardHeader class="border-b border-border">
      <UiCardTitle class="text-base">{{ $t('settings.diagnostics') }}</UiCardTitle>
      <UiCardDescription>{{ $t('settings.diagnosticsDesc') }}</UiCardDescription>
    </UiCardHeader>
    <UiCardContent class="pt-5 space-y-4">
      <UiAlert>
        <UiAlertTitle>{{ $t('settings.diagnosticsReviewTitle') }}</UiAlertTitle>
        <UiAlertDescription>{{ $t('settings.diagnosticsReviewDesc') }}</UiAlertDescription>
      </UiAlert>

      <div class="flex flex-wrap gap-2">
        <UiButton :disabled="generating" @click="generate">
          {{
            generating ? $t('settings.diagnosticsGenerating') : $t('settings.diagnosticsGenerate')
          }}
        </UiButton>
        <UiButton v-if="report" variant="outline" :disabled="generating" @click="copy">
          {{ $t('common.copy') }}
        </UiButton>
      </div>

      <pre
        v-if="report"
        tabindex="0"
        role="region"
        :aria-label="$t('settings.diagnostics')"
        class="max-h-[32rem] overflow-auto rounded-lg border border-border bg-muted/50 p-4 text-xs select-text"
        >{{ report }}</pre>
    </UiCardContent>
  </UiCard>
</template>

<script setup lang="ts">
import { toast } from 'vue-sonner';
import { copyText } from '~/utils/clipboard';

const { t } = useI18n();
const api = useApi();

const report = ref('');
const generating = ref(false);

async function generate() {
  generating.value = true;
  try {
    report.value = (await api.GET('/diagnostics')).report;
  } catch {
    toast.error(t('settings.diagnosticsFailed'));
  } finally {
    generating.value = false;
  }
}

async function copy() {
  // The code block keeps GitHub from reading the report as Markdown.
  if (await copyText(`\`\`\`text\n${report.value}\`\`\`\n`)) {
    toast.success(t('settings.diagnosticsCopied'));
  } else {
    toast.error(t('settings.diagnosticsCopyFailed'));
  }
}
</script>
