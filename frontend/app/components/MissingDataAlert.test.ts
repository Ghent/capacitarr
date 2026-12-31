import { describe, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { computed } from 'vue';
import type { MissingData } from '~/types/api';
import en from '~/locales/en.json';
import MissingDataAlert from './MissingDataAlert.vue';

const messages: Record<string, string> = en;

/** Fails for a text that does not exist, such as one for a new kind of data. */
function translate(key: string, args: Record<string, string> = {}): string {
  const message = messages[key];
  if (!message) throw new Error(`no text for ${key}`);
  return message.replace(/\{(\w+)\}/g, (_, name: string) => args[name] ?? '');
}

vi.stubGlobal('computed', computed);
vi.stubGlobal('useI18n', () => ({ t: translate }));

const slot = { template: '<div><slot /></div>' };

function text(missing: MissingData[], dryRun = false) {
  return mount(MissingDataAlert, {
    props: { title: 'Title', missing, dryRun },
    global: {
      mocks: { $t: translate },
      stubs: { UiAlert: slot, UiAlertTitle: slot, UiAlertDescription: slot },
    },
  }).text();
}

describe('MissingDataAlert', () => {
  it('shows nothing if all data is there', () => {
    expect(text([])).toBe('');
  });

  it('names every kind of data and its app', () => {
    // The type makes sure that no kind is forgotten here.
    const names: Record<MissingData['kind'], string> = {
      watch_data: 'watch history',
      request_data: 'requests',
      watchlist_data: 'watchlist',
      collection_data: 'collections',
      label_data: 'labels',
      added_date_data: 'dates added',
      media: 'library',
    };
    const kinds = Object.keys(names) as MissingData['kind'][];
    const shown = text(kinds.map((kind, i) => ({ integrationId: i, name: `App ${i}`, kind })));
    kinds.forEach((kind, i) => expect(shown).toContain(`${names[kind]} from App ${i}`));
  });

  it('warns that dry runs may be wrong', () => {
    const missing: MissingData[] = [{ integrationId: 1, name: 'Seerr', kind: 'request_data' }];
    expect(text(missing, true)).toContain('dry runs may');
    expect(text(missing)).not.toContain('dry runs may');
  });
});
