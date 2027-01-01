import { describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { computed, onMounted, reactive, ref } from 'vue';
import type { RuleField, RuleValueResult } from '~/types/api';
import RuleBuilder from './RuleBuilder.vue';

const text = ['==', '!=', 'contains', '!contains'];
const offered: RuleField[] = [
  { field: 'title', label: 'Title', type: 'string', operators: text },
  { field: 'label', label: 'Media Server Label', type: 'string', operators: text },
];
// The backend adds the deprecated field only for a rule that uses it.
const deprecated: RuleField = {
  field: 'haslabel',
  label: 'Has Label (deprecated)',
  type: 'boolean',
  operators: ['=='],
};
const suggestions: RuleValueResult = {
  type: 'combobox',
  suggestions: [{ value: 'Keep', label: 'Keep' }],
};

const get = vi.fn((path: string) =>
  Promise.resolve(
    path === '/custom-rules/{id}/context' ? { fields: [...offered, deprecated] } : suggestions,
  ),
);

vi.stubGlobal('ref', ref);
vi.stubGlobal('reactive', reactive);
vi.stubGlobal('computed', computed);
vi.stubGlobal('onMounted', onMounted);
vi.stubGlobal('useApi', () => ({ GET: get }));

const slot = { template: '<div><slot /></div>' };
const input = (name: string) => ({
  name,
  props: ['modelValue'],
  emits: ['update:modelValue'],
  template: '<div><slot /></div>',
});

describe('RuleBuilder with a deprecated field', () => {
  it('opens the rule and can change its field', async () => {
    const wrapper = mount(RuleBuilder, {
      props: {
        integrations: [{ id: 1, type: 'sonarr', name: 'Sonarr', enabled: true }],
        initialRule: {
          id: 7,
          integrationId: 1,
          field: 'haslabel',
          operator: '==',
          value: 'true',
          effect: 'always_keep',
        },
      },
      global: {
        mocks: { $t: (key: string) => key },
        stubs: {
          UiLabel: slot,
          UiSelectTrigger: slot,
          UiSelectValue: slot,
          UiSelectContent: slot,
          UiSelectItem: slot,
          UiInput: input('UiInput'),
          UiSelect: input('UiSelect'),
          UiSwitch: input('UiSwitch'),
          CreatableCombobox: input('CreatableCombobox'),
          UiButton: { template: '<button><slot /></button>' },
        },
      },
    });
    await flushPromises();
    const select = (i: number) => wrapper.findAllComponents({ name: 'UiSelect' })[i]!;
    const [fieldSelect, operatorSelect] = [1, 2];

    expect(select(fieldSelect).props('modelValue')).toBe('haslabel');
    expect(select(fieldSelect).text()).toContain('Has Label (deprecated)');
    expect(select(operatorSelect).props('modelValue')).toBe('==');
    expect(select(operatorSelect).text()).toBe('is');
    expect(wrapper.getComponent({ name: 'UiSwitch' }).props('modelValue')).toBe(true);

    await select(fieldSelect).vm.$emit('update:modelValue', 'label');
    await flushPromises();
    expect(get).toHaveBeenLastCalledWith('/rule-values', {
      query: { integration_id: 1, action: 'label' },
    });
    await select(operatorSelect).vm.$emit('update:modelValue', '==');
    await wrapper.getComponent({ name: 'CreatableCombobox' }).vm.$emit('update:modelValue', 'Keep');
    await select(3).vm.$emit('update:modelValue', 'always_keep');
    await wrapper.findAll('button')[0]!.trigger('click');

    expect(wrapper.emitted('update')).toEqual([
      [
        7,
        { integrationId: 1, field: 'label', operator: '==', value: 'Keep', effect: 'always_keep' },
      ],
    ]);
  });
});
