import { beforeEach, describe, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue';
import type { EvaluatedItem, IntegrationConfig } from '~/types/api';
import LibraryTable from './LibraryTable.vue';

const viewMode = ref('list');

vi.stubGlobal('ref', ref);
vi.stubGlobal('computed', computed);
vi.stubGlobal('watch', watch);
vi.stubGlobal('onMounted', onMounted);
vi.stubGlobal('onUnmounted', onUnmounted);
vi.stubGlobal('useI18n', () => ({ t: (key: string) => key }));
vi.stubGlobal('useDisplayPrefs', () => ({ viewMode }));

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

function item(type: string, id: string, title: string, overrides = {}): EvaluatedItem {
  return {
    item: { type, externalId: id, title, integrationId: 1, sizeBytes: 1, ...overrides },
    score: 0.5,
    factors: [],
    isProtected: false,
  } as unknown as EvaluatedItem;
}

function season(showId: number, number: number, year: number, integrationId = 1): EvaluatedItem {
  return item('season', `${showId}-s${number}`, `Firefly - Season ${number}`, {
    showTitle: 'Firefly',
    year,
    integrationId,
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
      'UiBadge',
      'UiSelect',
      'UiSelectTrigger',
      'UiSelectContent',
      'UiSelectItem',
      'UiDialogContent',
      'UiDialogHeader',
      'UiDialogTitle',
      'UiDialogDescription',
      'UiDialogFooter',
    ].map((name) => [name, slot]),
  ),
  UiTable: { template: '<table><slot /></table>' },
  UiTableHeader: { template: '<thead><slot /></thead>' },
  UiTableBody: { template: '<tbody><slot /></tbody>' },
  UiTableRow: { template: '<tr class="row"><slot /></tr>' },
  UiTableHead: { template: '<th><slot /></th>' },
  UiTableCell: { template: '<td><slot /></td>' },
  UiButton: { template: '<button><slot /></button>' },
  UiDialog: { props: ['open'], template: '<div v-if="open" class="dialog"><slot /></div>' },
  UiInput: true,
  UiSelectValue: true,
  UiSeparator: true,
  ViewModeToggle: true,
  RecycleBinAlert: true,
  ScoreDetailModal: true,
  Teleport: true,
  MediaPosterCard: {
    props: ['title', 'year', 'appName', 'seasonCount', 'selected'],
    template:
      '<i class="poster">{{ title }} {{ year }} {{ appName }} {{ seasonCount }} {{ selected }}</i>',
  },
};

function mountTable(items: EvaluatedItem[]) {
  const table = mount(LibraryTable, {
    props: {
      items,
      integrations: [
        { id: 1, name: 'Sonarr', type: 'sonarr' },
        { id: 2, name: 'Sonarr 4K', type: 'sonarr' },
        { id: 3, name: 'Radarr', type: 'radarr' },
      ] as IntegrationConfig[],
      loading: false,
      recycleBins: [],
    },
    global: { directives: { motion: {} }, stubs },
  });
  const click = (text: string) =>
    table
      .findAll('button')
      .filter((b) => b.text() === text)
      .at(-1)!
      .trigger('click');
  return {
    table,
    click,
    headers: () => table.findAll('tr[class*="bg-muted/50"]'),
    rows: () => table.findAll('tbody tr.row').map((r) => r.text()),
    posters: () => table.findAll('.poster'),
    /** Opens the confirmation, and returns what it lists and what is then deleted. */
    async deleteSelection() {
      await click('library.delete');
      const listed = table.findAll('.dialog .truncate').map((e) => e.text().replace(/\s+/g, ' '));
      await click('library.delete');
      const deleted = table.emitted('delete')![0]![0] as EvaluatedItem[];
      return {
        listed,
        deleted: deleted.map((e) => `${e.item.integrationId}:${e.item.externalId}`),
      };
    },
  };
}

/** Three shows named "Firefly". Two are in the same app. */
const fireflies = [
  season(12, 1, 2002),
  season(12, 2, 2002),
  season(13, 1, 2024),
  season(12, 1, 2002, 2),
];

describe('LibraryTable with shows that have the same title', () => {
  beforeEach(() => {
    viewMode.value = 'list';
  });

  it('lists each show by itself', async () => {
    const { click, headers } = mountTable(fireflies);
    await click('show');
    expect(headers().map((h) => h.text().replace(/\s+/g, ' '))).toEqual([
      expect.stringMatching(/^Firefly ?2002 · Sonarr ?2 seasons/),
      expect.stringMatching(/^Firefly ?2024 · Sonarr ?1 season/),
      expect.stringMatching(/^Firefly ?2002 · Sonarr 4K ?1 season/),
    ]);
  });

  it('keeps the seasons of a show together when they are sorted', async () => {
    const { table, click, headers } = mountTable([
      { ...season(12, 1, 2002), score: 0.1 },
      { ...season(13, 1, 2024), score: 0.2 },
      { ...season(12, 2, 2002), score: 0.3 },
    ]);
    await click('show');
    await table
      .findAll('th')
      .find((h) => h.text() === 'library.sortScore')!
      .trigger('click');
    expect(headers()).toHaveLength(2);
  });

  it('deletes only the show that is selected', async () => {
    const { click, headers, deleteSelection } = mountTable(fireflies);
    await click('show');
    await click('library.select');
    await headers()[1]!.find('td.cursor-pointer').trigger('click');
    expect(await deleteSelection()).toEqual({
      listed: ['Firefly - Season 1 2024 · Sonarr'],
      deleted: ['1:13-s1'],
    });
  });

  it('deletes only the show that is selected in the grid', async () => {
    viewMode.value = 'grid';
    const { click, posters, deleteSelection } = mountTable(fireflies);
    await click('show');
    await click('library.select');
    await posters()[0]!.trigger('click');
    expect(posters().map((p) => p.text())).toEqual([
      'Firefly 2002 Sonarr 2 true',
      'Firefly 2024 Sonarr 1 false',
      'Firefly 2002 Sonarr 4K 1 false',
    ]);
    expect(await deleteSelection()).toEqual({
      listed: ['Firefly - Season 1 2002 · Sonarr', 'Firefly - Season 2 2002 · Sonarr'],
      deleted: ['1:12-s1', '1:12-s2'],
    });
  });

  it('lists a whole show next to the seasons of another one', () => {
    const { rows } = mountTable([
      season(12, 1, 2002),
      item('show', '12', 'Firefly', { year: 2002 }), // Its seasons are listed instead
      item('show', '7', 'Firefly', { year: 2002, integrationId: 2 }),
    ]);
    expect(rows()).toHaveLength(2);
    expect(rows()[0]).toMatch(/^Firefly ?2002.*Sonarr 4K/);
  });
});

describe('LibraryTable titles', () => {
  const serenities = [
    item('movie', '1', 'Serenity', { year: 2005, integrationId: 3 }),
    item('movie', '2', 'Serenity', { year: 2019, integrationId: 3 }),
    item('movie', '3', 'Serenity Rising', { year: 2023, integrationId: 3 }),
  ];

  it('have the year only if they are not unique', async () => {
    viewMode.value = 'list';
    const { rows } = mountTable(serenities);
    expect(rows().map((r) => r.match(/^(Serenity(?: Rising)?) ?(\d+)?/)!.slice(1))).toEqual([
      ['Serenity', '2005'],
      ['Serenity', '2019'],
      ['Serenity Rising', undefined],
    ]);
  });

  it('are told apart in the confirmation', async () => {
    viewMode.value = 'list';
    const { click, deleteSelection } = mountTable(serenities);
    await click('library.select');
    await click('library.selectAll');
    await nextTick();
    expect((await deleteSelection()).listed).toEqual([
      'Serenity 2005 · Radarr',
      'Serenity 2019 · Radarr',
      'Serenity Rising',
    ]);
  });
});
