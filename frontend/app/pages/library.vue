<template>
  <div>
    <!-- Integration error banner -->
    <IntegrationErrorBanner :integrations="integrations" />

    <!-- Tabs -->
    <UiTabs v-model="activeTab" class="w-full">
      <UiTabsList class="mb-6">
        <UiTabsTrigger value="browse">
          <LibraryIcon class="w-4 h-4 mr-1.5" />
          {{ $t('library.tabBrowse') }}
        </UiTabsTrigger>
        <UiTabsTrigger value="history">
          <ClockIcon class="w-4 h-4 mr-1.5" />
          {{ $t('library.tabHistory') }}
        </UiTabsTrigger>
      </UiTabsList>

      <!-- Tab 1: Browse -->
      <UiTabsContent value="browse">
        <!-- Smart Filter Presets -->
        <div class="flex flex-wrap items-center gap-2 mb-4">
          <span class="text-xs text-muted-foreground font-medium mr-1">{{
            $t('library.quickFilters')
          }}</span>
          <UiTooltipProvider v-for="preset in filterPresets" :key="preset.key">
            <UiTooltip>
              <UiTooltipTrigger as-child>
                <UiButton
                  :variant="activeFilter === preset.key ? 'default' : 'outline'"
                  size="sm"
                  class="rounded-full h-7 px-3 text-xs gap-1.5"
                  @click="toggleFilter(preset.key)"
                >
                  <component :is="preset.icon" class="w-3.5 h-3.5" />
                  {{ preset.label }}
                  <UiBadge
                    v-if="filterCounts[preset.key] != null"
                    variant="secondary"
                    class="ml-1 text-[10px] px-1.5 py-0 tabular-nums"
                  >
                    {{ filterCounts[preset.key] }}
                  </UiBadge>
                </UiButton>
              </UiTooltipTrigger>
              <UiTooltipContent side="bottom" class="max-w-xs text-xs">
                {{ preset.tooltip }}
              </UiTooltipContent>
            </UiTooltip>
          </UiTooltipProvider>

          <!-- Active filter indicator -->
          <div
            v-if="activeFilter || activeQuality || activeRuleId"
            class="flex items-center gap-1 text-xs text-muted-foreground ml-2"
          >
            <span>{{ $t('library.filterActive', { name: activeFilterLabel }) }}</span>
            <UiButton variant="ghost" size="icon" class="h-5 w-5" @click="clearFilter">
              <XIcon class="w-3 h-3" />
            </UiButton>
          </div>
        </div>

        <FetchErrorBanner v-if="loadError" @retry="refresh(true)" />

        <UiAlert v-if="truncated && !loadError" class="mb-4">
          <AlertTriangleIcon class="w-4 h-4" />
          <UiAlertTitle>{{ $t('library.truncatedTitle') }}</UiAlertTitle>
          <UiAlertDescription>
            {{ $t('library.truncatedDesc', { shown: items.length, total: totalItems }) }}
          </UiAlertDescription>
        </UiAlert>

        <!-- Stale data indicator -->
        <div
          v-if="stale"
          data-slot="stale-indicator"
          class="bg-muted text-muted-foreground mb-4 flex items-center gap-2 rounded-md px-4 py-2 text-sm"
        >
          <svg
            class="size-4 animate-spin"
            xmlns="http://www.w3.org/2000/svg"
            fill="none"
            viewBox="0 0 24 24"
          >
            <circle
              class="opacity-25"
              cx="12"
              cy="12"
              r="10"
              stroke="currentColor"
              stroke-width="4"
            />
            <path
              class="opacity-75"
              fill="currentColor"
              d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
            />
          </svg>
          {{ $t('preview.stale') }}
        </div>

        <!-- Library Table -->
        <LibraryTable
          ref="libraryTableRef"
          :items="filteredItems"
          :integrations="enabledIntegrations"
          :loading="loading"
          :recycle-bins="recycleBins"
          @refresh="refresh(true)"
          @delete="handleDelete"
        />
      </UiTabsContent>

      <!-- Tab 2: History (merged Audit Log) -->
      <UiTabsContent value="history">
        <AuditLogPanel :show-header="false" :integrations="integrations" />
      </UiTabsContent>
    </UiTabs>
  </div>
</template>

<script setup lang="ts">
import {
  LibraryIcon,
  ClockIcon,
  SkullIcon,
  TimerIcon,
  StarIcon,
  ShieldIcon,
  XIcon,
  AlertTriangleIcon,
} from 'lucide-vue-next';
import type {
  IntegrationConfig,
  EvaluatedItem,
  RecycleBin,
  DeadContentReport,
  StaleContentReport,
} from '~/types/api';
import { toast } from 'vue-sonner';
import {
  MODE_DRY_RUN,
  EVENT_ANALYTICS_UPDATED,
  EVENT_DISK_GROUP_RESUMED,
  EVENT_RECYCLE_BIN_ON,
} from '~/constants';
import { allRecycleBins } from '~/utils/recycleBin';

const api = useApi();
const { t } = useI18n();
const { items, loading, stale, truncated, totalItems, loadError, refresh } = usePreview();
const route = useRoute();
const router = useRouter();

// ---------------------------------------------------------------------------
// Tabs — sync with query param
// ---------------------------------------------------------------------------
const VALID_TABS = ['browse', 'history'] as const;
type LibraryTab = (typeof VALID_TABS)[number];

const queryTab = route.query.tab as string | undefined;
const activeTab = ref<LibraryTab>(
  VALID_TABS.includes(queryTab as LibraryTab) ? (queryTab as LibraryTab) : 'browse',
);

watch(activeTab, (tab) => {
  router.replace({ query: { ...route.query, tab } });
});

// ---------------------------------------------------------------------------
// Smart Filter Presets
// ---------------------------------------------------------------------------
const deadContentMinDays = ref(90);
const staleContentDays = ref(180);

const filterPresets = computed(() => [
  {
    key: 'dead',
    label: t('library.filterDead'),
    icon: SkullIcon,
    tooltip: t('library.filterDeadTooltip', { days: deadContentMinDays.value }),
  },
  {
    key: 'stale',
    label: t('library.filterStale'),
    icon: TimerIcon,
    tooltip: t('library.filterStaleTooltip', { days: staleContentDays.value }),
  },
  {
    key: 'requested',
    label: t('library.filterRequested'),
    icon: StarIcon,
    tooltip: t('library.filterRequestedTooltip'),
  },
  {
    key: 'protected',
    label: t('library.filterProtected'),
    icon: ShieldIcon,
    tooltip: t('library.filterProtectedTooltip'),
  },
]);

const activeFilter = ref<string | null>((route.query.filter as string) || null);
const activeQuality = ref<string | null>((route.query.quality as string) || null);
const activeRuleId = ref<number | null>(route.query.ruleId ? Number(route.query.ruleId) : null);

const activeFilterLabel = computed(() => {
  if (activeQuality.value) return `Quality: ${activeQuality.value}`;
  if (activeRuleId.value) return `Rule #${activeRuleId.value}`;
  const preset = filterPresets.value.find((p) => p.key === activeFilter.value);
  return preset?.label ?? '';
});

function toggleFilter(key: string) {
  if (activeFilter.value === key) {
    clearFilter();
  } else {
    activeFilter.value = key;
    activeQuality.value = null;
    activeRuleId.value = null;
    router.replace({ query: { ...route.query, filter: key, tab: 'browse' } });
  }
}

function clearFilter() {
  activeFilter.value = null;
  activeQuality.value = null;
  activeRuleId.value = null;
  const query = { ...route.query };
  delete query.filter;
  delete query.quality;
  delete query.ruleId;
  router.replace({ query });
}

// Re-read filter from URL on route changes (e.g. Insights → Library links)
watch(
  () => route.query,
  (q) => {
    activeFilter.value = (q.filter as string) || null;
    activeQuality.value = (q.quality as string) || null;
    activeRuleId.value = q.ruleId ? Number(q.ruleId) : null;
  },
);

// ---------------------------------------------------------------------------
// Backend analytics data for smart filter matching
// ---------------------------------------------------------------------------
const deadTitles = ref<Set<string>>(new Set());
const staleTitles = ref<Set<string>>(new Set());

async function fetchFilterData() {
  try {
    const [deadResp, staleResp]: [DeadContentReport, StaleContentReport] = await Promise.all([
      api.GET('/analytics/dead-content'),
      api.GET('/analytics/stale-content'),
    ]);
    deadTitles.value = new Set((deadResp?.items ?? []).map((i) => i.title));
    staleTitles.value = new Set((staleResp?.items ?? []).map((i) => i.title));
  } catch {
    // Silent — filters will just show all items
  }
}

// Badge counts for each filter
const filterCounts = computed<Record<string, number | null>>(() => {
  const all = items.value;
  return {
    dead:
      deadTitles.value.size > 0
        ? all.filter((e) => deadTitles.value.has(e.item.title)).length
        : null,
    stale:
      staleTitles.value.size > 0
        ? all.filter((e) => staleTitles.value.has(e.item.title)).length
        : null,
    requested: all.filter((e) => e.item.isRequested).length || null,
    protected: all.filter((e) => e.isProtected).length || null,
  };
});

// ---------------------------------------------------------------------------
// Client-side filtering of preview items
// ---------------------------------------------------------------------------
const filteredItems = computed<EvaluatedItem[]>(() => {
  let result = items.value;

  // Smart filter presets
  if (activeFilter.value === 'dead') {
    result = result.filter((e) => deadTitles.value.has(e.item.title));
  } else if (activeFilter.value === 'stale') {
    result = result.filter((e) => staleTitles.value.has(e.item.title));
  } else if (activeFilter.value === 'requested') {
    result = result.filter((e) => e.item.isRequested);
  } else if (activeFilter.value === 'protected') {
    result = result.filter((e) => e.isProtected);
  }

  // Quality filter (from Insights → Library links)
  if (activeQuality.value) {
    const q = activeQuality.value.toLowerCase();
    result = result.filter((e) => e.item.qualityProfile?.toLowerCase() === q);
  }

  // Rule filter (from Rules → Library links)
  if (activeRuleId.value) {
    const ruleId = activeRuleId.value;
    result = result.filter((e) => e.factors?.some((f) => f.ruleId === ruleId));
  }

  return result;
});

// ---------------------------------------------------------------------------
// Integrations
// ---------------------------------------------------------------------------
const integrations = ref<IntegrationConfig[]>([]);

const enabledIntegrations = computed(() => integrations.value.filter((i) => i.enabled));

async function fetchIntegrations() {
  try {
    integrations.value = (await api.GET('/integrations')) ?? [];
  } catch (err) {
    console.warn('[Library] fetchIntegrations failed:', err);
  }
}

const recycleBins = ref<RecycleBin[]>([]);

async function fetchRecycleBins() {
  try {
    recycleBins.value = allRecycleBins((await api.GET('/disk-groups')) ?? []);
  } catch (err) {
    console.warn('[Library] fetchRecycleBins failed:', err);
  }
}

// ---------------------------------------------------------------------------
// Delete
// ---------------------------------------------------------------------------
const libraryTableRef = ref<InstanceType<
  typeof import('~/components/LibraryTable.vue').default
> | null>(null);

async function handleDelete(selectedItems: EvaluatedItem[]) {
  try {
    const body = selectedItems.map((e) => ({
      mediaName: e.item.title,
      mediaType: e.item.type,
      integrationId: e.item.integrationId,
      externalId: e.item.externalId,
      sizeBytes: e.item.sizeBytes,
      scoreDetails: JSON.stringify(e.factors),
      posterUrl: e.item.posterUrl ?? '',
      score: e.score,
    }));

    const result = await api.POST('/delete', { body });

    const failed = result.failed ?? 0;
    if (failed > 0) {
      toast.error(t('library.deleteFailed', { failed, total: result.total }));
    }
    if ((result.queueFullSkipped ?? 0) > 0) {
      toast.warning(
        t('library.deleteQueueFull', {
          queued: result.queued,
          skipped: result.queueFullSkipped,
        }),
      );
    } else if (failed === 0 || (result.queued ?? 0) > 0) {
      const mode = result.mode ?? '';
      const toastMessages: Record<string, string> = {
        auto: t('library.deleteSuccessAuto', { count: result.queued }),
        approval: t('library.deleteSuccessApproval', { count: result.queued }),
        [MODE_DRY_RUN]: t('library.deleteSuccessDryRun', { count: result.queued }),
      };
      toast.success(toastMessages[mode] || t('library.deleteSuccess', { count: result.queued }));
    }
    libraryTableRef.value?.onDeleteComplete();

    // Refresh to reflect changes
    await refresh(true);
  } catch (err: unknown) {
    const message = err instanceof Error ? err.message : String(err);
    toast.error(`${t('library.deleteError')}: ${message}`);
    libraryTableRef.value?.onDeleteComplete();
  }
}

// ---------------------------------------------------------------------------
// Preferences — fetch threshold values for filter tooltips
// ---------------------------------------------------------------------------
async function fetchPreferences() {
  try {
    const prefs = await api.GET('/preferences');
    if (prefs?.deadContentMinDays !== undefined) {
      deadContentMinDays.value = prefs.deadContentMinDays;
    }
    if (prefs?.staleContentDays !== undefined) {
      staleContentDays.value = prefs.staleContentDays;
    }
  } catch {
    // Silent — defaults (90/180) are acceptable fallbacks
  }
}

// ---------------------------------------------------------------------------
// SSE subscriptions — refresh analytics when backend pushes updated data
// ---------------------------------------------------------------------------
const { on: sseOn } = useEventStream();
sseOn(EVENT_ANALYTICS_UPDATED, () => fetchFilterData(), { onUnmounted });
sseOn(EVENT_RECYCLE_BIN_ON, () => fetchRecycleBins(), { onUnmounted });
sseOn(EVENT_DISK_GROUP_RESUMED, () => fetchRecycleBins(), { onUnmounted });

// ---------------------------------------------------------------------------
// Init
// ---------------------------------------------------------------------------
onMounted(async () => {
  await Promise.all([
    fetchIntegrations(),
    fetchRecycleBins(),
    refresh(),
    fetchFilterData(),
    fetchPreferences(),
  ]);
});
</script>
