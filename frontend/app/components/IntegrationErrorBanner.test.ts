import { describe, expect, it, vi } from 'vitest';
import { RouterLinkStub, mount } from '@vue/test-utils';
import { computed, ref } from 'vue';
import type { IntegrationConfig } from '~/types/api';
import IntegrationErrorBanner from './IntegrationErrorBanner.vue';

vi.stubGlobal('computed', computed);
vi.stubGlobal('ref', ref);

const slot = { template: '<div><slot /></div>' };

function links(...errors: string[]) {
  const integrations = errors.map(
    (lastError, i) => ({ id: i + 1, name: `App ${i + 1}`, lastError }) as IntegrationConfig,
  );
  const wrapper = mount(IntegrationErrorBanner, {
    props: { integrations },
    global: {
      mocks: { $t: (key: string) => key },
      directives: { motion: {} },
      stubs: {
        UiCard: slot,
        UiCardContent: slot,
        UiBadge: slot,
        UiButton: slot,
        NuxtLink: RouterLinkStub,
      },
    },
  });
  return wrapper.findAllComponents(RouterLinkStub).map((link) => link.props('to'));
}

describe('IntegrationErrorBanner', () => {
  it('links each failing integration to its own card in the settings', () => {
    expect(links('unauthorized', '', 'timeout')).toEqual([
      { path: '/settings', query: { tab: 'integrations', integration: 1 } },
      { path: '/settings', query: { tab: 'integrations', integration: 3 } },
    ]);
  });

  it('shows nothing without errors', () => {
    expect(links('', '')).toEqual([]);
  });
});
