import { describe, expect, it } from 'vitest';
import type { EvaluatedItem } from '~/types/api';
import { groupEvaluatedItems } from './groupPreview';

function item(type: string, integrationId: number, externalId: string, title: string) {
  return { item: { type, integrationId, externalId, title }, score: 0.5 } as EvaluatedItem;
}

function groups(...items: EvaluatedItem[]) {
  const result = groupEvaluatedItems(items);
  expect(new Set(result.map((g) => g.key)).size).toBe(result.length);
  return result.map((g) => [g.entry.item.title, g.seasons.map((s) => s.item.externalId)]);
}

describe('groupEvaluatedItems', () => {
  it('groups seasons by show, not by its title', () => {
    expect(
      groups(
        item('season', 1, '12-s2', 'Firefly - Season 2'),
        item('season', 1, '12-s1', 'Firefly - Season 1'),
        item('season', 1, '13-s1', 'Firefly - Season 1'), // Another show
        item('season', 2, '12-s1', 'Firefly - Season 1'), // Another Sonarr
      ),
    ).toEqual([
      ['Firefly', ['12-s1', '12-s2']],
      ['Firefly', ['13-s1']],
      ['Firefly', ['12-s1']],
    ]);
  });

  it('puts seasons under the entry of their show', () => {
    expect(
      groups(
        item('show', 1, '12', 'Firefly'),
        item('show', 1, '13', 'Firefly'),
        item('season', 1, '13-s1', 'Firefly - Season 1'),
        item('season', 1, '12-s1', 'Firefly - Season 1'),
      ),
    ).toEqual([
      ['Firefly', ['12-s1']],
      ['Firefly', ['13-s1']],
    ]);
  });

  it('keeps movies with the same title apart', () => {
    expect(
      groups(item('movie', 1, '1', 'Serenity'), item('movie', 2, '1', 'Serenity')),
    ).toHaveLength(2);
  });
});
