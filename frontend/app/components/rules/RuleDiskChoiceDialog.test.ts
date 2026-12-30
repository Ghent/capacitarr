import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { computed, reactive, ref, watch } from 'vue';
import type { DiskGroup, DiskUser } from '~/types/api';
import RuleDiskChoiceDialog from './RuleDiskChoiceDialog.vue';

const api = { GET: vi.fn(), PUT: vi.fn() };
const { toast } = vi.hoisted(() => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock('vue-sonner', () => ({ toast }));
vi.stubGlobal('ref', ref);
vi.stubGlobal('reactive', reactive);
vi.stubGlobal('computed', computed);
vi.stubGlobal('watch', watch);
vi.stubGlobal('useApi', () => api);
vi.stubGlobal('useI18n', () => ({ t: (key: string) => key }));

const CONSEQUENCES = 'rules.chooseDisksConsequences';

function user(integrationId: number, fields: Partial<DiskUser> = {}): DiskUser {
  return {
    integrationId,
    name: `app-${integrationId}`,
    type: 'radarr',
    diskNumber: 1,
    confirmed: false,
    ...fields,
  };
}

const slot = { template: '<div><slot /></div>' };

async function open(users: DiskUser[], group: Partial<DiskGroup> = {}) {
  api.GET.mockResolvedValue(users);
  const wrapper = mount(RuleDiskChoiceDialog, {
    props: {
      group: { id: 7, mountPath: '/media', awaitingDiskChoice: false, ...group } as DiskGroup,
    },
    global: {
      mocks: { $t: (key: string) => key },
      stubs: {
        UiDialog: slot,
        UiDialogContent: slot,
        UiDialogHeader: slot,
        UiDialogTitle: slot,
        UiDialogDescription: slot,
        UiDialogFooter: slot,
        UiLabel: slot,
        UiSelectTrigger: true,
        UiSelectContent: true,
        FetchErrorBanner: { template: '<button class="retry" @click="$emit(\'retry\')" />' },
        UiSelect: {
          name: 'UiSelect',
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<div />',
        },
        UiButton: {
          props: ['disabled'],
          template: '<button :disabled="disabled"><slot /></button>',
        },
      },
    },
  });
  await flushPromises();
  const selects = () => wrapper.findAllComponents({ name: 'UiSelect' });
  return {
    wrapper,
    values: () => selects().map((s) => s.props('modelValue')),
    choose: (i: number, disk: string) => selects()[i]!.vm.$emit('update:modelValue', disk),
    save: () => wrapper.findAll('button').at(-1)!,
  };
}

describe('RuleDiskChoiceDialog', () => {
  beforeEach(() => vi.clearAllMocks());

  it('fills in nothing while the disk is paused, so Save cannot confirm by accident', async () => {
    const d = await open([user(1), user(2, { confirmed: true })], { awaitingDiskChoice: true });
    expect(d.values()).toEqual(['', '1']);
    expect(d.save().attributes('disabled')).toBeDefined();
    d.choose(0, '1');
    await flushPromises();
    expect(d.save().attributes('disabled')).toBeUndefined();
    expect(d.wrapper.text()).not.toContain(CONSEQUENCES);
  });

  it('saves a disk for every app and warns about the consequences', async () => {
    const groups = [{ id: 7 }, { id: 8 }];
    api.PUT.mockResolvedValue(groups);
    const d = await open([user(1), user(2)]);
    d.choose(1, '2');
    await flushPromises();
    expect(d.wrapper.text()).toContain(CONSEQUENCES);
    await d.save().trigger('click');
    await flushPromises();
    expect(api.PUT).toHaveBeenCalledWith('/disk-groups/{id}/disks', {
      path: { id: 7 },
      body: [
        { integrationId: 1, diskNumber: 1 },
        { integrationId: 2, diskNumber: 2 },
      ],
    });
    expect(d.wrapper.emitted('saved')).toEqual([[groups]]);
  });

  it('asks for a disk for a new app', async () => {
    const d = await open([user(1, { confirmed: true }), user(2, { diskNumber: 0 })]);
    expect(d.values()).toEqual(['1', '']);
  });

  it('stays open and reports a failed save', async () => {
    api.PUT.mockRejectedValue(new Error('offline'));
    const d = await open([user(1), user(2)]);
    await d.save().trigger('click');
    await flushPromises();
    expect(toast.error).toHaveBeenCalledWith('rules.disksSaveFailed');
    expect(d.wrapper.emitted('saved')).toBeUndefined();
  });

  it('offers a retry when the apps cannot be loaded', async () => {
    api.GET.mockRejectedValueOnce(new Error('offline'));
    const d = await open([user(1)]);
    // The first call failed, and the retry gets the apps.
    await d.wrapper.find('.retry').trigger('click');
    await flushPromises();
    expect(d.values()).toEqual(['1']);
  });
});
