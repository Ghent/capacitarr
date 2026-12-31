<template>
  <div>
    <!-- Header -->
    <div
      data-slot="page-header"
      class="mb-6 flex flex-col md:flex-row md:items-center justify-between gap-4"
    >
      <div>
        <h1 class="text-3xl font-bold tracking-tight">
          {{ $t('settings.title') }}
        </h1>
        <p class="text-muted-foreground mt-1.5">
          {{ $t('settings.subtitle') }}
        </p>
      </div>
    </div>

    <!-- Tabs -->
    <UiTabs v-model="activeTab" class="w-full">
      <!-- Too wide for a phone, so the row scrolls instead of the page. -->
      <div ref="tabRow" class="mb-6 overflow-x-auto">
        <UiTabsList>
          <UiTabsTrigger value="general">
            {{ $t('settings.general') }}
          </UiTabsTrigger>
          <UiTabsTrigger value="integrations">
            {{ $t('settings.integrations') }}
          </UiTabsTrigger>
          <UiTabsTrigger value="notifications">
            {{ $t('settings.notifications') }}
          </UiTabsTrigger>
          <UiTabsTrigger value="backup">
            {{ $t('settings.backupRestore') }}
          </UiTabsTrigger>
          <UiTabsTrigger value="security">
            {{ $t('settings.security') }}
          </UiTabsTrigger>
          <UiTabsTrigger value="diagnostics">
            {{ $t('settings.diagnostics') }}
          </UiTabsTrigger>
          <UiTabsTrigger
            value="advanced"
            class="border-destructive/40 bg-destructive/5 text-destructive hover:bg-destructive/10 data-[state=active]:bg-destructive data-[state=active]:text-white data-[state=active]:border-destructive"
          >
            {{ $t('settings.advanced') }}
          </UiTabsTrigger>
        </UiTabsList>
      </div>

      <UiTabsContent value="general" class="space-y-6">
        <SettingsGeneral />
      </UiTabsContent>

      <UiTabsContent value="integrations">
        <SettingsIntegrations />
      </UiTabsContent>

      <UiTabsContent value="notifications">
        <SettingsNotifications />
      </UiTabsContent>

      <UiTabsContent value="backup" class="space-y-6">
        <SettingsBackupRestore />
      </UiTabsContent>

      <UiTabsContent value="security" class="space-y-6">
        <SettingsSecurity />
      </UiTabsContent>

      <UiTabsContent value="diagnostics" class="space-y-6">
        <SettingsDiagnostics />
      </UiTabsContent>

      <UiTabsContent value="advanced" class="space-y-6">
        <SettingsAdvanced />
      </UiTabsContent>
    </UiTabs>
  </div>
</template>

<script setup lang="ts">
import SettingsGeneral from '~/components/settings/SettingsGeneral.vue';
import SettingsIntegrations from '~/components/settings/SettingsIntegrations.vue';
import SettingsNotifications from '~/components/settings/SettingsNotifications.vue';
import SettingsBackupRestore from '~/components/settings/SettingsBackupRestore.vue';
import SettingsSecurity from '~/components/settings/SettingsSecurity.vue';
import SettingsDiagnostics from '~/components/settings/SettingsDiagnostics.vue';
import SettingsAdvanced from '~/components/settings/SettingsAdvanced.vue';

// A link to one integration scrolls to its card, so the page must not jump to the top.
definePageMeta({ scrollToTop: (to) => !to.query.integration });

const VALID_TABS = [
  'general',
  'integrations',
  'notifications',
  'backup',
  'security',
  'diagnostics',
  'advanced',
] as const;
type SettingsTab = (typeof VALID_TABS)[number];

const route = useRoute();
const router = useRouter();

// Read the initial tab from the URL query param, validated against known values.
// Falls back to 'general' for missing or invalid values.
const queryTab = route.query.tab as string | undefined;
const activeTab = ref<SettingsTab>(
  VALID_TABS.includes(queryTab as SettingsTab) ? (queryTab as SettingsTab) : 'general',
);

// Sync tab changes back to the URL so reloads and deep-links work.
watch(activeTab, (tab) => {
  router.replace({ query: { ...route.query, tab } });
});

// Keep the selected tab visible if the row scrolls.
const tabRow = useTemplateRef<HTMLElement>('tabRow');
function showActiveTab() {
  tabRow.value
    ?.querySelector('[role="tab"][data-state="active"]')
    ?.scrollIntoView({ block: 'nearest', inline: 'center' });
}
onMounted(showActiveTab);
watch(activeTab, showActiveTab, { flush: 'post' });
</script>
