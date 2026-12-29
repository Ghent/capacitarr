import { describe, it, expect, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import type { EvaluatedItem } from '~/types/api';
import RulePreviewTable from './RulePreviewTable.vue';

vi.stubGlobal('ref', ref);
vi.stubGlobal('computed', computed);
vi.stubGlobal('watch', watch);
vi.stubGlobal('nextTick', nextTick);
vi.stubGlobal('onMounted', onMounted);
vi.stubGlobal('useDisplayPrefs', () => ({ viewMode: ref('grid') }));

const serenity = {
  item: { title: 'Serenity', type: 'movie', sizeBytes: 1, integrationId: 1, externalId: '42' },
  score: 0.5,
  factors: [],
  isProtected: false,
} as unknown as EvaluatedItem;

const EMPTY = 'rules.noItemsToEvaluate';
const TRUNCATED = 'library.truncatedTitle';

function mountTable(props: {
  preview?: EvaluatedItem[];
  truncated?: boolean;
  loadError?: boolean;
}) {
  return mount(RulePreviewTable, {
    props: {
      preview: [],
      loading: false,
      fetchedAt: '',
      diskContext: null,
      truncated: false,
      totalItems: 2500,
      loadError: false,
      ...props,
    },
    global: {
      directives: { motion: {} },
      mocks: {
        $t: (key: string, args?: Record<string, unknown>) =>
          args ? `${key} ${JSON.stringify(args)}` : key,
      },
      stubs: {
        FetchErrorBanner: {
          name: 'FetchErrorBanner',
          emits: ['retry'],
          template: '<button class="retry" @click="$emit(\'retry\')" />',
        },
      },
    },
  });
}

describe('RulePreviewTable fetch states', () => {
  it('shows the empty state only when the fetch succeeded', () => {
    const wrapper = mountTable({});
    expect(wrapper.text()).toContain(EMPTY);
    expect(wrapper.find('.retry').exists()).toBe(false);
  });

  it('shows an error with retry instead of the empty state when the fetch failed', async () => {
    const wrapper = mountTable({ loadError: true });
    expect(wrapper.text()).not.toContain(EMPTY);
    await wrapper.find('.retry').trigger('click');
    expect(wrapper.emitted('refresh')).toHaveLength(1);
  });

  it('says how much of the library a capped preview shows', async () => {
    // The page mounts the table empty and fills it when the fetch returns.
    const wrapper = mountTable({});
    await wrapper.setProps({ preview: [serenity], truncated: true });
    expect(wrapper.text()).toContain(TRUNCATED);
    expect(wrapper.text()).toContain('{"shown":1,"total":2500}');
  });

  it('shows no truncated alert for a full preview', async () => {
    const wrapper = mountTable({});
    await wrapper.setProps({ preview: [serenity] });
    expect(wrapper.text()).toContain('1 items');
    expect(wrapper.text()).not.toContain(TRUNCATED);
  });
});
