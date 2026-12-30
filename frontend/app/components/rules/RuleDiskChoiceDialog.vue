<template>
  <UiDialog
    :open="!!group"
    @update:open="
      (val: boolean) => {
        if (!val) $emit('close');
      }
    "
  >
    <UiDialogContent class="max-w-lg">
      <UiDialogHeader>
        <UiDialogTitle>{{
          $t('rules.chooseDisksTitle', { path: group?.mountPath })
        }}</UiDialogTitle>
        <UiDialogDescription>{{ $t('rules.chooseDisksDesc') }}</UiDialogDescription>
      </UiDialogHeader>

      <FetchErrorBanner v-if="loadError" @retry="loadUsers" />
      <div v-else-if="loading" class="flex justify-center py-6">
        <LoaderCircleIcon class="w-5 h-5 animate-spin text-muted-foreground" />
      </div>
      <div v-else class="space-y-3">
        <div
          v-for="user in users"
          :key="user.integrationId"
          data-slot="disk-user"
          class="flex items-center justify-between gap-3"
        >
          <UiLabel :for="`disk-of-${user.integrationId}`" class="min-w-0">
            <span class="truncate">{{ user.name }}</span>
            <span class="text-xs font-normal text-muted-foreground">{{ user.type }}</span>
          </UiLabel>
          <UiSelect
            :model-value="chosen[user.integrationId] ?? ''"
            @update:model-value="(v) => (chosen[user.integrationId] = String(v))"
          >
            <UiSelectTrigger :id="`disk-of-${user.integrationId}`" class="w-40 shrink-0">
              <UiSelectValue :placeholder="$t('rules.chooseDisk')" />
            </UiSelectTrigger>
            <UiSelectContent>
              <UiSelectItem v-for="n in users.length" :key="n" :value="String(n)">
                {{ $t('rules.diskNumber', { number: n }) }}
              </UiSelectItem>
            </UiSelectContent>
          </UiSelect>
        </div>
        <p class="text-xs text-muted-foreground">{{ $t('rules.chooseDisksHint') }}</p>
        <p v-if="complete && changesDisks" class="text-sm font-medium">
          {{ $t('rules.chooseDisksConsequences') }}
        </p>
      </div>

      <UiDialogFooter>
        <UiButton variant="outline" :disabled="saving" @click="$emit('close')">
          {{ $t('common.cancel') }}
        </UiButton>
        <UiButton :disabled="!complete || saving" @click="save">
          <LoaderCircleIcon v-if="saving" class="w-3.5 h-3.5 mr-1.5 animate-spin" />
          {{ saving ? $t('common.saving') : $t('common.save') }}
        </UiButton>
      </UiDialogFooter>
    </UiDialogContent>
  </UiDialog>
</template>

<script setup lang="ts">
import { LoaderCircleIcon } from 'lucide-vue-next';
import { toast } from 'vue-sonner';
import type { DiskGroup, DiskUser } from '~/types/api';

const props = defineProps<{
  /** The disk whose mount path is being changed. Null closes the dialog. */
  group: DiskGroup | null;
}>();

const emit = defineEmits<{
  close: [];
  saved: [groups: DiskGroup[]];
}>();

const { t } = useI18n();
const api = useApi();

const users = ref<DiskUser[]>([]);
const chosen = reactive<Record<number, string>>({});
const loading = ref(false);
const loadError = ref(false);
const saving = ref(false);

const complete = computed(
  () => users.value.length > 0 && users.value.every((u) => chosen[u.integrationId]),
);

const changesDisks = computed(() =>
  users.value.some((u) => chosen[u.integrationId] !== String(u.diskNumber)),
);

async function loadUsers() {
  const group = props.group;
  if (!group) return;
  loading.value = true;
  loadError.value = false;
  try {
    const loaded = (await api.GET('/disk-groups/{id}/disks', { path: { id: group.id } })) ?? [];
    if (props.group?.id !== group.id) return;
    users.value = loaded;
    for (const u of loaded) {
      // While the disk is paused, an app has no choice filled in until the user made
      // one. Otherwise a quick click on Save would confirm that the apps share it.
      const known =
        u.diskNumber > 0 &&
        u.diskNumber <= loaded.length &&
        (u.confirmed || !group.awaitingDiskChoice);
      chosen[u.integrationId] = known ? String(u.diskNumber) : '';
    }
  } catch (err) {
    console.warn('[DiskChoice] load failed:', err);
    loadError.value = true;
  } finally {
    loading.value = false;
  }
}

watch(
  () => props.group?.id,
  () => {
    users.value = [];
    loadUsers();
  },
  { immediate: true },
);

async function save() {
  if (!props.group || !complete.value) return;
  saving.value = true;
  try {
    const groups = await api.PUT('/disk-groups/{id}/disks', {
      path: { id: props.group.id },
      body: users.value.map((u) => ({
        integrationId: u.integrationId,
        diskNumber: Number(chosen[u.integrationId]),
      })),
    });
    toast.success(t('rules.disksSaved'));
    emit('saved', groups ?? []);
  } catch (err) {
    console.warn('[DiskChoice] save failed:', err);
    toast.error(t('rules.disksSaveFailed'));
  } finally {
    saving.value = false;
  }
}
</script>
