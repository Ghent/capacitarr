<template>
  <div>
    <!-- Pull-to-refresh indicator -->
    <PullToRefreshIndicator
      :pull-distance="pullDistance"
      :pull-progress="pullProgress"
      :is-refreshing="isRefreshing"
    />

    <!-- Header (only shown in standalone mode, not when embedded in Library) -->
    <div
      v-if="showHeader"
      data-slot="page-header"
      class="mb-6 flex flex-col md:flex-row md:items-center justify-between gap-4"
    >
      <div>
        <h1 class="text-3xl font-bold tracking-tight">
          {{ $t('audit.title') }}
        </h1>
        <p class="text-muted-foreground mt-1.5">
          {{ $t('audit.subtitle') }}
        </p>
      </div>
      <UiButton variant="outline" @click="fetchLogs">
        <LoaderCircleIcon v-if="pending" class="w-4 h-4 animate-spin" />
        <RefreshCwIcon v-else class="w-4 h-4" />
        {{ $t('common.refresh') }}
      </UiButton>
    </div>

    <UiCard
      v-motion
      :initial="{ opacity: 0, y: 8 }"
      :enter="{ opacity: 1, y: 0, transition: { type: 'spring', stiffness: 260, damping: 24 } }"
      class="overflow-hidden"
    >
      <!-- Search & Action Filters -->
      <div class="px-5 pt-5 pb-3 space-y-3 border-b border-border">
        <div class="flex flex-col sm:flex-row gap-3">
          <div class="relative flex-1">
            <SearchIcon
              class="absolute left-2.5 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground pointer-events-none"
            />
            <UiInput
              :model-value="auditSearch"
              aria-label="Search audit logs by media name"
              :placeholder="$t('audit.searchPlaceholder')"
              class="pl-8"
              @update:model-value="onSearchInput"
            />
          </div>
          <div class="flex items-center gap-1.5 flex-wrap">
            <UiButton
              v-for="action in auditActionTypes"
              :key="action.value"
              :variant="auditActionFilter === action.value ? 'default' : 'outline'"
              size="sm"
              class="rounded-full h-7 px-3 text-xs"
              @click="toggleActionFilter(action.value)"
            >
              {{ action.label }}
            </UiButton>
          </div>

          <!-- Refresh button (embedded mode) -->
          <UiButton v-if="!showHeader" variant="outline" size="sm" @click="fetchLogs">
            <LoaderCircleIcon v-if="pending" class="w-4 h-4 animate-spin" />
            <RefreshCwIcon v-else class="w-4 h-4" />
            {{ $t('common.refresh') }}
          </UiButton>
        </div>
      </div>

      <div v-if="pending && logs.length === 0" class="p-4">
        <SkeletonTable :rows="8" :column-widths="['28%', '10%', '10%', '15%', '22%', '8%']" />
      </div>

      <div
        v-else-if="!pending && logs.length === 0"
        class="flex flex-col items-center justify-center py-20 text-muted-foreground"
      >
        <ClockIcon class="w-10 h-10 mb-3" />
        <span class="text-sm font-medium">{{ $t('audit.noHistory') }}</span>
      </div>

      <div
        v-else
        ref="auditScrollRef"
        class="overflow-x-auto max-h-[600px] overflow-y-auto relative"
      >
        <UiTable>
          <UiTableHeader class="sticky top-0 z-10 bg-background">
            <UiTableRow>
              <UiTableHead
                class="cursor-pointer select-none group"
                @click="toggleAuditSort('created_at')"
              >
                <span class="inline-flex items-center gap-1">
                  {{ $t('audit.timestamp') }}
                  <ArrowUpIcon
                    v-if="auditSortBy === 'created_at' && auditSortDir === 'asc'"
                    class="w-3 h-3"
                  />
                  <ArrowDownIcon
                    v-else-if="auditSortBy === 'created_at' && auditSortDir === 'desc'"
                    class="w-3 h-3"
                  />
                  <ArrowUpDownIcon
                    v-else
                    class="w-3 h-3 opacity-0 group-hover:opacity-50 transition-opacity"
                  />
                </span>
              </UiTableHead>
              <UiTableHead
                class="cursor-pointer select-none group"
                @click="toggleAuditSort('media_name')"
              >
                <span class="inline-flex items-center gap-1">
                  {{ $t('audit.mediaTitle') }}
                  <ArrowUpIcon
                    v-if="auditSortBy === 'media_name' && auditSortDir === 'asc'"
                    class="w-3 h-3"
                  />
                  <ArrowDownIcon
                    v-else-if="auditSortBy === 'media_name' && auditSortDir === 'desc'"
                    class="w-3 h-3"
                  />
                  <ArrowUpDownIcon
                    v-else
                    class="w-3 h-3 opacity-0 group-hover:opacity-50 transition-opacity"
                  />
                </span>
              </UiTableHead>
              <UiTableHead>{{ $t('audit.type') }}</UiTableHead>
              <UiTableHead
                class="cursor-pointer select-none group"
                @click="toggleAuditSort('action')"
              >
                <span class="inline-flex items-center gap-1">
                  {{ $t('audit.result') }}
                  <ArrowUpIcon
                    v-if="auditSortBy === 'action' && auditSortDir === 'asc'"
                    class="w-3 h-3"
                  />
                  <ArrowDownIcon
                    v-else-if="auditSortBy === 'action' && auditSortDir === 'desc'"
                    class="w-3 h-3"
                  />
                  <ArrowUpDownIcon
                    v-else
                    class="w-3 h-3 opacity-0 group-hover:opacity-50 transition-opacity"
                  />
                </span>
              </UiTableHead>
              <UiTableHead>{{ $t('audit.score') }}</UiTableHead>
              <UiTableHead
                class="text-right cursor-pointer select-none group"
                @click="toggleAuditSort('size_bytes')"
              >
                <span class="inline-flex items-center gap-1 justify-end">
                  {{ $t('audit.space') }}
                  <ArrowUpIcon
                    v-if="auditSortBy === 'size_bytes' && auditSortDir === 'asc'"
                    class="w-3 h-3"
                  />
                  <ArrowDownIcon
                    v-else-if="auditSortBy === 'size_bytes' && auditSortDir === 'desc'"
                    class="w-3 h-3"
                  />
                  <ArrowUpDownIcon
                    v-else
                    class="w-3 h-3 opacity-0 group-hover:opacity-50 transition-opacity"
                  />
                </span>
              </UiTableHead>
            </UiTableRow>
          </UiTableHeader>
          <UiTableBody>
            <!-- Top spacer for virtual scroll -->
            <tr
              :style="{
                height: `${virtualRows[0]?.start ?? 0}px`,
              }"
            />
            <template v-for="vRow in virtualRows" :key="vRow.index">
              <!-- Group header row -->
              <UiTableRow
                v-if="vRow.entry.type === 'group'"
                class="cursor-pointer"
                @click="
                  selectItem(vRow.entry.group.entry);
                  vRow.entry.group.seasons.length > 0 && toggleGroup(vRow.entry.group.key);
                "
              >
                <UiTableCell class="text-xs text-muted-foreground whitespace-nowrap">
                  <DateDisplay :date="vRow.entry.group.entry.createdAt" :always-exact="true" />
                </UiTableCell>
                <UiTableCell class="font-medium whitespace-nowrap">
                  <div class="flex items-center gap-2">
                    <span class="truncate">{{ vRow.entry.group.entry.mediaName }}</span>
                    <span
                      v-if="appName(vRow.entry.group)"
                      class="text-xs text-muted-foreground font-normal"
                      >{{ appName(vRow.entry.group) }}</span
                    >
                    <UiBadge
                      v-if="vRow.entry.group.entry.collectionGroup"
                      variant="outline"
                      class="text-[10px] border-indigo-500/50 bg-indigo-500/10 text-indigo-600 dark:text-indigo-400 shrink-0"
                      :title="vRow.entry.group.entry.collectionGroup"
                    >
                      <LayersIcon class="w-3 h-3" />
                    </UiBadge>
                    <UiButton
                      v-if="vRow.entry.group.seasons.length > 0"
                      variant="ghost"
                      :aria-label="
                        expandedGroups.has(vRow.entry.group.key)
                          ? 'Collapse seasons'
                          : 'Expand seasons'
                      "
                      :aria-expanded="expandedGroups.has(vRow.entry.group.key)"
                      class="h-auto p-0 text-muted-foreground hover:text-foreground transition-colors shrink-0 inline-flex items-center gap-0.5"
                      @click.stop="toggleGroup(vRow.entry.group.key)"
                    >
                      <ChevronRightIcon
                        class="w-3.5 h-3.5 transition-transform duration-200"
                        :class="{ 'rotate-90': expandedGroups.has(vRow.entry.group.key) }"
                      />
                      <span class="text-xs text-muted-foreground font-normal whitespace-nowrap"
                        >({{ vRow.entry.group.seasonCount }} season{{
                          vRow.entry.group.seasonCount !== 1 ? 's' : ''
                        }})</span
                      >
                    </UiButton>
                  </div>
                </UiTableCell>
                <UiTableCell>
                  <UiBadge variant="secondary" class="capitalize">
                    {{ vRow.entry.group.entry.mediaType }}
                  </UiBadge>
                </UiTableCell>
                <UiTableCell>
                  <UiBadge :variant="actionBadgeVariant(vRow.entry.group.entry.action)">
                    {{ actionLabel(vRow.entry.group.entry.action) }}
                  </UiBadge>
                </UiTableCell>
                <UiTableCell>
                  <ScoreBreakdown
                    :score="vRow.entry.group.entry.score"
                    :score-details="vRow.entry.group.entry.scoreDetails || ''"
                  />
                </UiTableCell>
                <UiTableCell class="text-right font-mono text-xs tabular-nums">
                  {{ (vRow.entry.group.entry.sizeBytes / 1024 / 1024 / 1024).toFixed(2) }} GB
                </UiTableCell>
              </UiTableRow>
              <!-- Expanded season row -->
              <UiTableRow
                v-else
                class="bg-muted/30 cursor-pointer"
                @click.stop="selectItem(vRow.entry.season)"
              >
                <UiTableCell class="text-xs text-muted-foreground whitespace-nowrap pl-8">
                  <DateDisplay :date="vRow.entry.season.createdAt" :always-exact="true" />
                </UiTableCell>
                <UiTableCell class="text-muted-foreground whitespace-nowrap pl-8">
                  <span class="inline-flex items-center gap-1.5">
                    <span class="w-3 h-px bg-border inline-block" />
                    {{ extractSeasonLabel(vRow.entry.season.mediaName) }}
                  </span>
                </UiTableCell>
                <UiTableCell>
                  <UiBadge variant="secondary" class="capitalize">
                    {{ vRow.entry.season.mediaType }}
                  </UiBadge>
                </UiTableCell>
                <UiTableCell>
                  <UiBadge :variant="actionBadgeVariant(vRow.entry.season.action)">
                    {{ actionLabel(vRow.entry.season.action) }}
                  </UiBadge>
                </UiTableCell>
                <UiTableCell>
                  <ScoreBreakdown
                    :score="vRow.entry.season.score"
                    :score-details="vRow.entry.season.scoreDetails || ''"
                    size="sm"
                  />
                </UiTableCell>
                <UiTableCell
                  class="text-right font-mono text-xs tabular-nums text-muted-foreground"
                >
                  {{ (vRow.entry.season.sizeBytes / 1024 / 1024 / 1024).toFixed(2) }} GB
                </UiTableCell>
              </UiTableRow>
            </template>
            <!-- Bottom spacer for virtual scroll -->
            <tr
              :style="{
                height: `${auditVirtualizer.getTotalSize() - (virtualRows.at(-1)?.end ?? 0)}px`,
              }"
            />
          </UiTableBody>
        </UiTable>
        <!-- Load more from server indicator -->
        <div
          v-if="logs.length < total && !loadingMore"
          class="flex items-center justify-center py-3 text-xs text-muted-foreground gap-2"
        >
          <LoaderCircleIcon class="w-3.5 h-3.5 animate-spin" />
          {{ $t('audit.loadingMore') }}
        </div>
      </div>

      <div
        v-if="logs.length > 0"
        class="flex items-center justify-between px-5 py-3 border-t border-border"
      >
        <span class="text-xs text-muted-foreground">{{
          $t('audit.groups', {
            count: groupedLogs.length,
            entries: logs.length,
            total,
          })
        }}</span>
      </div>
    </UiCard>

    <ScoreDetailModal
      v-if="selectedItem"
      :visible="!!selectedItem"
      :media-name="selectedItem.mediaName"
      :media-type="selectedItem.mediaType"
      :score="selectedItem._score ?? 0"
      :score-details="selectedItem.scoreDetails || ''"
      :size-bytes="selectedItem.sizeBytes"
      :action="actionLabel(selectedItem.action)"
      :created-at="selectedItem.createdAt"
      :collection-group="selectedItem.collectionGroup"
      @close="selectedItem = null"
    />
  </div>
</template>

<script setup lang="ts">
import { useInfiniteScroll } from '@vueuse/core';
import { useVirtualizer } from '@tanstack/vue-virtual';
import {
  RefreshCwIcon,
  LoaderCircleIcon,
  ClockIcon,
  ChevronRightIcon,
  SearchIcon,
  ArrowUpIcon,
  ArrowDownIcon,
  ArrowUpDownIcon,
  LayersIcon,
} from 'lucide-vue-next';
import type { AuditLogEntry, IntegrationConfig } from '~/types/api';
import type { SelectedDetailItem } from '~/types/api-extra';
import { showKeyOf } from '~/utils/showKey';

const props = withDefaults(
  defineProps<{
    /** Show the standalone header with title and subtitle */
    showHeader?: boolean;
    /** All apps, also disabled ones, because entries can be about them */
    integrations: IntegrationConfig[];
  }>(),
  { showHeader: true },
);

const api = useApi();

// Pull-to-refresh for touch devices
const { isRefreshing, pullProgress, pullDistance } = usePullToRefresh(async () => {
  await resetAndFetch();
});

const logs = ref<AuditLogEntry[]>([]);
const total = ref(0);
const pending = ref(false);
const loadingMore = ref(false);
const batchSize = 100;
const selectedItem = ref<SelectedDetailItem | null>(null);

// Audit filters
const auditSearch = ref('');
const auditActionFilter = ref<'deleted' | 'dry_delete' | 'cancelled' | 'failed' | null>(null);
// Action values must match the backend db.Action* constants exactly
// (deleted, dry_delete, cancelled, failed, pending_delete) — sent as ?action= query param.
const auditActionTypes = [
  { value: 'deleted', label: 'Deleted' },
  { value: 'dry_delete', label: 'Dry-Delete' },
  { value: 'failed', label: 'Failed' },
] as const;
let searchDebounceTimer: ReturnType<typeof setTimeout> | null = null;

// Audit sorting (server-side)
type AuditSortColumn = 'created_at' | 'media_name' | 'size_bytes' | 'action';
const auditSortBy = ref<AuditSortColumn>('created_at');
const auditSortDir = ref<'asc' | 'desc'>('desc');

function toggleAuditSort(column: AuditSortColumn) {
  if (auditSortBy.value === column) {
    auditSortDir.value = auditSortDir.value === 'asc' ? 'desc' : 'asc';
  } else {
    auditSortBy.value = column;
    auditSortDir.value = column === 'created_at' || column === 'size_bytes' ? 'desc' : 'asc';
  }
  resetAndFetch();
}

function selectItem(entry: AuditLogEntry) {
  const score = entry.score ?? 0;
  selectedItem.value = {
    mediaName: entry.mediaName,
    mediaType: entry.mediaType,
    _score: score,
    scoreDetails: entry.scoreDetails || '',
    sizeBytes: entry.sizeBytes,
    action: entry.action,
    createdAt: entry.createdAt,
    collectionGroup: entry.collectionGroup,
  };
}

// ─── Data Fetching (Infinite Scroll) ──────────────────────────────────────────
async function fetchLogs(append = false) {
  if (append) {
    loadingMore.value = true;
  } else {
    pending.value = true;
  }
  try {
    const data = await api.GET('/audit-log', {
      query: {
        limit: batchSize,
        offset: append ? logs.value.length : 0,
        search: auditSearch.value.trim() || undefined,
        action: auditActionFilter.value || undefined,
        sort_by: auditSortBy.value,
        sort_dir: auditSortDir.value,
      },
    });
    if (data?.data) {
      if (append) {
        logs.value = [...logs.value, ...data.data];
      } else {
        logs.value = data.data;
      }
      total.value = data.total;
    }
  } catch (err) {
    console.warn('[Audit] fetchLogs failed:', err);
  } finally {
    pending.value = false;
    loadingMore.value = false;
  }
}

async function resetAndFetch() {
  logs.value = [];
  await fetchLogs(false);
}

function onSearchInput(value: string | number) {
  auditSearch.value = String(value);
  if (searchDebounceTimer) clearTimeout(searchDebounceTimer);
  searchDebounceTimer = setTimeout(() => {
    resetAndFetch();
  }, 400);
}

function toggleActionFilter(action: 'deleted' | 'dry_delete' | 'cancelled' | 'failed') {
  auditActionFilter.value = auditActionFilter.value === action ? null : action;
  resetAndFetch();
}

onMounted(() => fetchLogs(false));

// ─── Show/Season Grouping ─────────────────────────────────────────────────────
interface AuditGroupItem {
  key: string;
  entry: AuditLogEntry;
  seasons: AuditLogEntry[];
  /** A season has several entries: one for each thing that happened to it */
  seasonCount: number;
  /** Only for shows. See showKeyOfEntry */
  showKey?: string;
}

/**
 * Identifies the show of an entry. An entry from before v4.2.2 or of a removed app
 * has no app or ID, so it only has the title.
 */
function showKeyOfEntry({ integrationId, externalId }: AuditLogEntry, title: string): string {
  return integrationId && externalId ? showKeyOf({ integrationId, externalId }) : `title:${title}`;
}

const groupedLogs = computed<AuditGroupItem[]>(() => {
  const groups: AuditGroupItem[] = [];
  const showMap = new Map<string, number>();

  for (const log of logs.value) {
    // Try to group season entries under their parent show
    if (log.mediaType === 'season' && log.mediaName.includes(' - Season ')) {
      const showName = log.mediaName.split(' - Season ')[0] ?? log.mediaName;
      const showKey = showKeyOfEntry(log, showName);
      const groupIdx = showMap.get(showKey);
      const existingGroup = groupIdx !== undefined ? groups[groupIdx] : undefined;
      if (existingGroup) {
        const label = extractSeasonLabel(log.mediaName);
        if (!existingGroup.seasons.some((s) => extractSeasonLabel(s.mediaName) === label)) {
          existingGroup.seasonCount++;
        }
        existingGroup.seasons.push(log);
        continue;
      }
      // Orphan season — create a virtual show group for it
      showMap.set(showKey, groups.length);
      groups.push({
        key: `show-${showKey}`,
        entry: { ...log, mediaName: showName, mediaType: 'show' },
        seasons: [log],
        seasonCount: 1,
        showKey,
      });
      continue;
    }

    const key = `${log.id}-${log.mediaName}`;
    const showKey = log.mediaType === 'show' ? showKeyOfEntry(log, log.mediaName) : undefined;
    if (showKey) {
      showMap.set(showKey, groups.length);
    }
    groups.push({ key, entry: log, seasons: [], seasonCount: 0, showKey });
  }

  return groups;
});

/** Titles that several shows have */
const sharedTitles = computed(() => {
  const owners = new Map<string, string>();
  const shared = new Set<string>();
  for (const { entry, showKey } of groupedLogs.value) {
    if (!showKey) continue;
    if ((owners.get(entry.mediaName) ?? showKey) !== showKey) shared.add(entry.mediaName);
    owners.set(entry.mediaName, showKey);
  }
  return shared;
});

/** The name of a show's app, if another show has the same title */
function appName({ entry, showKey }: AuditGroupItem): string | undefined {
  if (!showKey || !sharedTitles.value.has(entry.mediaName)) return undefined;
  return props.integrations.find((i) => i.id === entry.integrationId)?.name;
}

// ─── Virtual Scrolling ──────────────────────────────────────────────────────
// Flatten groups + expanded seasons into virtual rows for efficient rendering.
const auditScrollRef = ref<HTMLElement | null>(null);

/** Row types for the flattened virtual list */
type FlatRow = { type: 'group'; group: AuditGroupItem } | { type: 'season'; season: AuditLogEntry };

/** Flatten groups + expanded seasons into a single row list for the virtualizer */
const flatRows = computed<FlatRow[]>(() => {
  const rows: FlatRow[] = [];
  for (const group of groupedLogs.value) {
    rows.push({ type: 'group', group });
    if (expandedGroups.value.has(group.key)) {
      for (const season of group.seasons) {
        rows.push({ type: 'season', season });
      }
    }
  }
  return rows;
});

const auditVirtualizer = useVirtualizer(
  computed(() => ({
    count: flatRows.value.length,
    getScrollElement: () => auditScrollRef.value,
    estimateSize: () => 44,
    overscan: 15,
  })),
);

const virtualRows = computed(() =>
  auditVirtualizer.value.getVirtualItems().map((vRow) => ({
    ...vRow,
    entry: flatRows.value[vRow.index]!,
  })),
);

// Reset virtualizer scroll position when sort/search/filters change
watch([auditSearch, auditActionFilter, auditSortBy, auditSortDir], () => {
  auditVirtualizer.value.scrollToIndex(0);
});

// Infinite loading: fetch more from server when nearing the end of available data
useInfiniteScroll(
  auditScrollRef,
  async () => {
    if (logs.value.length < total.value && !loadingMore.value) {
      await fetchLogs(true);
    }
  },
  {
    distance: 200,
    canLoadMore: () => logs.value.length < total.value,
  },
);

// ─── Expand/Collapse state ────────────────────────────────────────────────────
const expandedGroups = ref(new Set<string>());

function toggleGroup(key: string) {
  const next = new Set(expandedGroups.value);
  if (next.has(key)) {
    next.delete(key);
  } else {
    next.add(key);
  }
  expandedGroups.value = next;
}

function extractSeasonLabel(mediaName: string): string {
  const parts = mediaName.split(' - Season ');
  return parts.length > 1 ? `Season ${parts[parts.length - 1]}` : mediaName;
}

// ─── Action badge variant mapping (uses raw backend db.Action* values) ────────
function actionBadgeVariant(action: string): 'destructive' | 'outline' | 'secondary' | 'default' {
  if (action === 'deleted') return 'destructive';
  if (action === 'dry_delete') return 'outline';
  if (action === 'pending_delete') return 'secondary';
  return 'default';
}

/** Human-readable label for raw backend action values */
function actionLabel(action: string): string {
  switch (action) {
    case 'deleted':
      return 'Deleted';
    case 'dry_delete':
      return 'Dry-Delete';
    case 'cancelled':
      return 'Cancelled';
    case 'pending_delete':
      return 'Sent for deletion';
    case 'failed':
      return 'Failed';
    default:
      return action;
  }
}
</script>
