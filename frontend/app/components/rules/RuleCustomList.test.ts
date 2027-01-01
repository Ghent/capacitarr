import { describe, expect, it, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { computed, ref, watch } from 'vue';
import type { CustomRule } from '~/types/api';
import en from '~/locales/en.json';
import RuleCustomList from './RuleCustomList.vue';

const messages: Record<string, string> = en;
const translate = (key: string, args: Record<string, unknown> = {}) =>
  (messages[key] ?? key).replace(/\{(\w+)\}/g, (_, name: string) => String(args[name] ?? ''));

vi.stubGlobal('ref', ref);
vi.stubGlobal('computed', computed);
vi.stubGlobal('watch', watch);
vi.stubGlobal('useI18n', () => ({ t: translate }));
vi.stubGlobal('useRouter', () => ({ push: vi.fn() }));
vi.stubGlobal('useApi', () => ({ GET: () => Promise.resolve({ affectedCount: 0 }) }));

const slot = { template: '<div><slot /></div>' };

function rule(id: number, field: string, effect: CustomRule['effect']): CustomRule {
  return {
    id,
    integrationId: 1,
    field,
    operator: '==',
    value: 'true',
    effect,
    enabled: true,
    sortOrder: id,
  };
}

/** Returns the warnings next to each rule, and the text of the whole list. */
function show(rules: CustomRule[]) {
  const wrapper = mount(RuleCustomList, {
    props: { rules, integrations: [] },
    global: {
      directives: { motion: {} },
      mocks: { $t: translate },
      stubs: {
        ...Object.fromEntries(
          [
            'UiCard',
            'UiCardHeader',
            'UiCardTitle',
            'UiCardDescription',
            'UiCardContent',
            'UiButton',
            'UiBadge',
            'UiSwitch',
            'UiCollapsible',
            'UiCollapsibleTrigger',
            'UiCollapsibleContent',
            'UiTooltip',
            'UiTooltipTrigger',
            'UiTooltipContent',
            'NuxtLink',
          ].map((name) => [name, slot]),
        ),
        UiTooltipProvider: { template: '<div class="warnings"><slot /></div>' },
        RuleBuilder: true,
      },
    },
  });
  return {
    text: wrapper.text(),
    warnings: wrapper
      .findAll('[draggable]')
      .map((row) => row.findAll('.warnings p').map((p) => p.text())),
  };
}

describe('RuleCustomList warnings', () => {
  it('marks a deprecated field and names its replacement', () => {
    const { text, warnings } = show([
      rule(1, 'haslabel', 'always_keep'),
      rule(2, 'label', 'always_keep'),
    ]);
    expect(warnings[0]).toHaveLength(1);
    expect(warnings[0]![0]).toContain('"Has Label" is deprecated');
    expect(warnings[0]![0]).toContain('Use "Media Server Label" instead');
    expect(warnings[1]).toEqual([]);
    expect(text).not.toContain('haslabel');
  });

  it('shows it together with conflicts', () => {
    const { warnings } = show([
      rule(1, 'haslabel', 'always_keep'),
      rule(2, 'haslabel', 'always_remove'),
    ]);
    for (const shown of warnings) {
      expect(shown).toHaveLength(2);
      expect(shown[0]).toContain('deprecated');
      expect(shown[1]).toContain('Conflicts with "Has Label is');
    }
  });
});
