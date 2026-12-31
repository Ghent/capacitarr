import { describe, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { computed } from 'vue';
import type { RecycleBin } from '~/types/api';
import RecycleBinAlert from './RecycleBinAlert.vue';

vi.stubGlobal('computed', computed);

const radarr: RecycleBin = { integrationId: 1, name: 'Radarr', unknown: false };
const sonarr: RecycleBin = { integrationId: 2, name: 'Sonarr', unknown: false };
const lidarr: RecycleBin = { integrationId: 3, name: 'Lidarr', unknown: true };

const slot = { template: '<div><slot /></div>' };

function text(bins: RecycleBin[]) {
  return mount(RecycleBinAlert, {
    props: { title: 'Title', bins },
    global: {
      mocks: { $t: (key: string, args: { apps: string }) => `[${key}: ${args.apps}]` },
      stubs: { UiAlert: slot, UiAlertTitle: slot, UiAlertDescription: slot },
    },
  }).text();
}

describe('RecycleBinAlert', () => {
  it('shows nothing without a recycle bin', () => {
    expect(text([])).toBe('');
  });

  it('separates apps with a bin from those that did not say', () => {
    const shown = text([radarr, lidarr, sonarr]);
    expect(shown).toContain('[recycleBin.on: Radarr, Sonarr]');
    expect(shown).toContain('[recycleBin.unknown: Lidarr]');
  });

  it('leaves out the part that does not apply', () => {
    expect(text([radarr])).not.toContain('recycleBin.unknown');
    expect(text([lidarr])).not.toContain('recycleBin.on');
  });
});
