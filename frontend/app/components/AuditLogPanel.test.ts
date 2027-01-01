import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { computed, onMounted, ref, watch } from 'vue';
import type { AuditLogEntry, IntegrationConfig } from '~/types/api';
import AuditLogPanel from './AuditLogPanel.vue';

let logs: AuditLogEntry[] = [];

vi.stubGlobal('ref', ref);
vi.stubGlobal('computed', computed);
vi.stubGlobal('watch', watch);
vi.stubGlobal('onMounted', onMounted);
vi.stubGlobal('useApi', () => ({
  GET: async () => ({ data: logs, total: logs.length, limit: 100, offset: 0 }),
}));
vi.stubGlobal('usePullToRefresh', () => ({
  isRefreshing: ref(false),
  pullProgress: ref(0),
  pullDistance: ref(0),
}));

// Nothing has a size in the test DOM, so the real one would render no rows.
vi.mock('@tanstack/vue-virtual', async () => {
  const vue = await import('vue');
  return {
    useVirtualizer: (options: { value: { count: number } }) =>
      vue.computed(() => ({
        getVirtualItems: () =>
          Array.from({ length: options.value.count }, (_, index) => ({
            index,
            start: index,
            end: index + 1,
            size: 1,
          })),
        getTotalSize: () => options.value.count,
        scrollToIndex: () => {},
      })),
  };
});

let nextId = 1;

/** An entry of an app's item. Older entries have neither an app nor an ID. */
function entry(
  mediaType: string,
  mediaName: string,
  integrationId?: number,
  externalId?: string,
  action = 'deleted',
): AuditLogEntry {
  return {
    id: nextId++,
    mediaType,
    mediaName,
    integrationId,
    externalId,
    action,
    sizeBytes: 0,
    score: 0,
    createdAt: '2027-01-01T00:00:00Z',
  } as AuditLogEntry;
}

function season(number: number, integrationId?: number, externalId?: string, action?: string) {
  return entry('season', `Firefly - Season ${number}`, integrationId, externalId, action);
}

const slot = { template: '<div><slot /></div>' };
const stubs = {
  UiCard: slot,
  UiBadge: true,
  UiTable: { template: '<table><slot /></table>' },
  UiTableHeader: { template: '<thead><slot /></thead>' },
  UiTableBody: { template: '<tbody><slot /></tbody>' },
  UiTableRow: { template: '<tr class="row"><slot /></tr>' },
  UiTableHead: { template: '<th><slot /></th>' },
  UiTableCell: { template: '<td><slot /></td>' },
  UiButton: { template: '<button><slot /></button>' },
  UiInput: true,
  DateDisplay: true,
  ScoreBreakdown: true,
  ScoreDetailModal: true,
  SkeletonTable: true,
  PullToRefreshIndicator: true,
};

async function mountPanel() {
  const panel = mount(AuditLogPanel, {
    props: {
      showHeader: false,
      integrations: [
        { id: 1, name: 'Sonarr' },
        { id: 2, name: 'Sonarr 4K' },
      ] as IntegrationConfig[],
    },
    global: { directives: { motion: {} }, stubs, mocks: { $t: (key: string) => key } },
  });
  await flushPromises();
  // The elements in a cell have no spaces between them.
  const rows = () =>
    panel.findAll('tbody tr.row').map((row) =>
      row
        .findAll('td')[1]!
        .html()
        .replace(/<[^>]*>|\s+/g, ' ')
        .replace(/ +/g, ' ')
        .trim(),
    );
  return {
    rows,
    /** Expands the nth group, and returns the names of all rows. */
    async expand(n: number) {
      await panel.findAll('button[aria-expanded]')[n]!.trigger('click');
      return rows();
    },
  };
}

describe('AuditLogPanel', () => {
  beforeEach(() => {
    logs = [];
  });

  it('keeps shows with the same title apart, and names their apps', async () => {
    logs = [
      season(1, 1, '12-s1'),
      season(1, 2, '12-s1'),
      season(2, 1, '12-s2'),
      season(1, 1, '13-s1'),
    ];
    const { rows, expand } = await mountPanel();

    expect(rows()).toEqual([
      'Firefly Sonarr (2 seasons)',
      'Firefly Sonarr 4K (1 season)',
      'Firefly Sonarr (1 season)',
    ]);
    expect(await expand(1)).toEqual([
      'Firefly Sonarr (2 seasons)',
      'Firefly Sonarr 4K (1 season)',
      'Season 1',
      'Firefly Sonarr (1 season)',
    ]);
  });

  it('counts a season once, and names no app if the title is unique', async () => {
    logs = [season(1, 1, '12-s1'), season(1, 1, '12-s1', 'pending_delete')];
    const { rows } = await mountPanel();

    expect(rows()).toEqual(['Firefly (1 season)']);
  });

  it('puts seasons under the entry of their own show', async () => {
    logs = [
      entry('show', 'Firefly', 1, '12'),
      entry('show', 'Firefly', 2, '12'),
      season(1, 1, '12-s1'),
    ];
    const { rows } = await mountPanel();

    expect(rows()).toEqual(['Firefly Sonarr (1 season)', 'Firefly Sonarr 4K']);
  });

  it('groups older entries without an ID by title', async () => {
    logs = [season(3, 1, '12-s3'), season(1), season(2)];
    const { rows } = await mountPanel();

    expect(rows()).toEqual(['Firefly Sonarr (1 season)', 'Firefly (2 seasons)']);
  });

  it('groups entries of removed apps by title', async () => {
    // They only have the ID that the show had in the app.
    logs = [season(1, undefined, '12-s1'), season(2, undefined, '40-s2')];
    const { rows } = await mountPanel();

    expect(rows()).toEqual(['Firefly (2 seasons)']);
  });
});
