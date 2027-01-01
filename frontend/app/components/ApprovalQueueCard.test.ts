import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { computed, nextTick, onUnmounted, ref } from 'vue';
import type { ApprovalGroup } from '~/composables/useApprovalQueue';
import type { IntegrationConfig } from '~/types/api';
import ApprovalQueueCard from './ApprovalQueueCard.vue';

const pendingItems = ref<ApprovalGroup[]>([]);
const approveGroup = vi.fn();
const approveSeason = vi.fn();
const viewMode = ref('list');

vi.stubGlobal('ref', ref);
vi.stubGlobal('computed', computed);
vi.stubGlobal('onUnmounted', onUnmounted);
vi.stubGlobal('useI18n', () => ({ t: (key: string) => key }));
vi.stubGlobal('useMotionPresets', () => ({ listItem: () => ({}) }));
vi.stubGlobal('useDisplayPrefs', () => ({ viewMode }));
vi.stubGlobal('useApprovalQueue', () => ({
  pendingItems,
  loading: ref({}),
  loadError: ref(false),
  approveGroup,
  approveSeason,
}));

function entry(id: number, overrides: Partial<ApprovalGroup> = {}): ApprovalGroup {
  return {
    key: `item-${id}`,
    showTitle: 'Serenity',
    type: 'movie',
    totalSizeBytes: 1,
    score: 0.5,
    seasonCount: 0,
    seasons: [],
    state: 'pending',
    auditIds: [id],
    integrationIds: [1],
    scoreDetails: '',
    ...overrides,
  };
}

function firefly(...ids: number[]): ApprovalGroup {
  return entry(ids[0]!, {
    key: 'show-1-12',
    showTitle: 'Firefly',
    type: 'show',
    seasonCount: ids.length,
    seasons: ids.map((id, i) => ({
      title: `Firefly - Season ${i + 1}`,
      sizeBytes: 1,
      score: 0.5,
      auditId: id,
      scoreDetails: '',
      type: 'season',
    })),
    auditIds: ids,
  });
}

const slot = { template: '<div><slot /></div>' };
const stubs = {
  ...Object.fromEntries(
    [
      'UiCard',
      'UiCardHeader',
      'UiCardTitle',
      'UiCardDescription',
      'UiCardContent',
      'UiScrollArea',
      'UiBadge',
      'UiPopover',
      'UiPopoverTrigger',
      'UiPopoverContent',
    ].map((name) => [name, slot]),
  ),
  ViewModeToggle: true,
  RecycleBinAlert: true,
  ScoreDetailModal: true,
  UiButton: { template: '<button><slot /></button>' },
  UiCheckbox: { props: ['modelValue'], template: '<i class="checkbox" />' },
  MediaPosterCard: {
    props: ['year', 'appName'],
    template: '<i class="poster">{{ year }} {{ appName }}</i>',
  },
};

function mountCard() {
  return mount(ApprovalQueueCard, {
    props: {
      recycleBins: [],
      integrations: [
        { id: 1, name: 'Radarr' },
        { id: 2, name: 'Radarr 4K' },
      ] as IntegrationConfig[],
    },
    global: { directives: { motion: {} }, stubs },
  });
}

describe('ApprovalQueueCard', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    approveGroup.mockReset();
    approveSeason.mockReset();
    viewMode.value = 'list';
  });
  afterEach(() => vi.useRealTimers());

  it('names the app only if entries have the same title', () => {
    pendingItems.value = [
      entry(1, { year: 2005 }),
      entry(2, { year: 2005, integrationIds: [2] }),
      entry(3, { year: 2019 }),
      entry(4, { showTitle: 'Firefly' }),
    ];
    const rows = mountCard()
      .findAll('[data-testid=approval-entry]')
      .map((row) => row.text());
    expect(rows).toHaveLength(4);
    expect(rows[0]).toMatch(/2005 · .*· Radarr$/);
    expect(rows[1]).toMatch(/2005 · .*· Radarr 4K$/);
    expect(rows[2]).toMatch(/2019 · .*· Radarr$/);
    expect(rows[3]).not.toContain('Radarr');
  });

  it('shows the year and the app on the posters too', () => {
    viewMode.value = 'grid';
    pendingItems.value = [entry(1, { year: 2005 }), entry(2, { year: 2005, integrationIds: [2] })];
    const posters = mountCard().findAll('.poster');
    expect(posters.map((p) => p.text())).toEqual(['2005 Radarr', '2005 Radarr 4K']);
  });

  async function approveTicked(...ticks: number[]) {
    const card = mountCard();
    await card.find('[aria-expanded=false]').trigger('click');
    for (const i of ticks) await card.findAll('.checkbox')[i]!.trigger('click');
    const button = card.findAll('button').find((b) => b.text().startsWith('Approve '));
    expect(button!.text()).toContain(`Approve ${ticks.length} Selected`);
    await button!.trigger('click');
    vi.advanceTimersByTime(3000);
    await nextTick();
    await nextTick();
  }

  // The first checkbox is the one of the whole show.
  it('approves only the seasons that are ticked', async () => {
    pendingItems.value = [firefly(11, 12, 13)];
    await approveTicked(1, 3);
    expect(approveGroup).not.toHaveBeenCalled();
    expect(approveSeason.mock.calls).toEqual([[11], [13]]);
  });

  it('approves the show at once if every season is ticked', async () => {
    pendingItems.value = [firefly(11, 12)];
    await approveTicked(1, 2);
    expect(approveGroup.mock.calls).toEqual([[pendingItems.value[0]]]);
    expect(approveSeason).not.toHaveBeenCalled();
  });
});
