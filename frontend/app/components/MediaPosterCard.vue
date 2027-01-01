<script setup lang="ts">
import {
  Film,
  Tv,
  Music,
  BookOpen,
  CheckSquare,
  Square,
  ShieldCheck,
  ShieldCheckIcon,
  LockIcon,
  ClockIcon,
  CheckIcon,
  ZapIcon,
  LoaderCircleIcon,
  LayersIcon,
  HourglassIcon,
} from 'lucide-vue-next';

const { gridItem } = useMotionPresets();

const props = defineProps<{
  title: string;
  posterUrl?: string;
  year?: number;
  /** Name of the item's app, to tell items with the same title apart */
  appName?: string;
  mediaType: string;
  score?: number;
  sizeBytes?: number;
  isProtected?: boolean;
  isFlagged?: boolean;
  selectable?: boolean;
  selected?: boolean;
  seasonCount?: number;
  queueStatus?: 'pending' | 'approved' | 'user_initiated' | 'deleting' | 'saved';
  /** Collection name if the item belongs to a collection (e.g., "Sonic the Hedgehog Collection") */
  collectionName?: string;
  /** Sunset countdown — when set, an amber "Leaving in X days" banner is shown */
  sunsetDaysRemaining?: number;
  /** Poster overlay display style: "countdown" (default) or "simple" ("Leaving soon") */
  overlayStyle?: string;
  /** Animation stagger delay in ms (e.g., index * 30). Defaults to 0. */
  animationDelay?: number;
}>();

const yearAndApp = computed(() => [props.year, props.appName].filter(Boolean).join(' · '));

const motionProps = computed(() => gridItem(props.animationDelay ?? 0));

defineEmits<{
  click: [];
  select: [];
}>();

const imageError = ref(false);
const imageLoaded = ref(false);

/** Reset image state when posterUrl changes */
watch(
  () => props.posterUrl,
  () => {
    imageError.value = false;
    imageLoaded.value = false;
  },
);

/** Per-media-type object-fit class */
const objectFitClass = computed(() => {
  switch (props.mediaType) {
    case 'artist':
      return 'object-contain';
    default:
      return 'object-cover';
  }
});

/** Media type icon component */
const mediaTypeIcon = computed(() => {
  switch (props.mediaType) {
    case 'movie':
      return Film;
    case 'show':
    case 'season':
      return Tv;
    case 'artist':
      return Music;
    case 'book':
      return BookOpen;
    default:
      return Film;
  }
});

/** Media-type accent color for fallback gradient */
const accentClass = computed(() => {
  switch (props.mediaType) {
    case 'movie':
      return 'from-blue-900/40 to-blue-950/80';
    case 'show':
    case 'season':
      return 'from-purple-900/40 to-purple-950/80';
    case 'artist':
      return 'from-emerald-900/40 to-emerald-950/80';
    case 'book':
      return 'from-amber-900/40 to-amber-950/80';
    default:
      return 'from-slate-900/40 to-slate-950/80';
  }
});

/** Media-type pill color class (static per-type for at-a-glance differentiation) */
const mediaTypePillClass = computed(() => {
  switch (props.mediaType) {
    case 'movie':
      return 'bg-blue-600 text-white';
    case 'show':
    case 'season':
      return 'bg-purple-600 text-white';
    case 'artist':
      return 'bg-emerald-600 text-white';
    case 'book':
      return 'bg-amber-600 text-white';
    default:
      return 'bg-slate-600 text-white';
  }
});

/** Score color badge class */
const scoreBadgeClass = computed(() => {
  if (props.score == null) return 'bg-muted text-muted-foreground';
  if (props.score >= 0.7) return 'bg-red-500/90 text-white';
  if (props.score >= 0.4) return 'bg-amber-500/90 text-white';
  return 'bg-emerald-500/90 text-white';
});

const showImage = computed(() => props.posterUrl && !imageError.value);
const showFallback = computed(() => !props.posterUrl || imageError.value || !imageLoaded.value);

/** Human-readable label for queue status banner */
const queueStatusLabel = computed(() => {
  switch (props.queueStatus) {
    case 'pending':
      return 'Pending';
    case 'approved':
      return 'Approved';
    case 'user_initiated':
      return 'Delete';
    case 'deleting':
      return 'Deleting…';
    case 'saved':
      return t('sunset.savedByPopularDemand');
    default:
      return '';
  }
});

const { t } = useI18n();

/** Human-readable sunset countdown for the poster banner */
const sunsetLabel = computed(() => {
  if (props.sunsetDaysRemaining == null) return '';
  if (props.overlayStyle === 'simple') return t('sunset.leavingSoon');
  if (props.sunsetDaysRemaining <= 0) return t('sunset.lastDay');
  if (props.sunsetDaysRemaining === 1) return t('sunset.leavingTomorrow');
  return t('sunset.leavingInDays', { days: props.sunsetDaysRemaining });
});
</script>

<template>
  <div
    v-motion
    v-bind="motionProps"
    class="group relative aspect-[2/3] overflow-hidden rounded-lg border transition-all hover:ring-2 hover:ring-primary/50"
    :class="{
      'ring-2 ring-emerald-500/50': isProtected,
      'opacity-40': isFlagged && !isProtected,
      'ring-2 ring-primary bg-primary/5': selected,
      'cursor-not-allowed': selectable && isProtected,
      'cursor-pointer': !(selectable && isProtected),
    }"
    @click="$emit('click')"
  >
    <!-- Poster image (absolute positioned — no layout shift) -->
    <img
      v-if="showImage"
      :src="posterUrl"
      :alt="title"
      loading="lazy"
      decoding="async"
      :class="[objectFitClass, { 'opacity-100': imageLoaded, 'opacity-0': !imageLoaded }]"
      class="absolute inset-0 h-full w-full transition-[opacity,transform] duration-300 group-hover:scale-105"
      @error="imageError = true"
      @load="imageLoaded = true"
    />

    <!-- Fallback / loading shimmer (also absolute — same space) -->
    <div
      v-if="showFallback"
      class="absolute inset-0 flex flex-col items-center justify-center bg-gradient-to-b p-3"
      :class="[accentClass, { 'animate-pulse': !!posterUrl && !imageError && !imageLoaded }]"
    >
      <!-- Album art letterbox background for artist type -->
      <div v-if="mediaType === 'artist'" class="absolute inset-0 bg-muted/30" />
      <component :is="mediaTypeIcon" class="relative z-10 w-10 h-10 text-white/60 mb-2" />
      <span class="relative z-10 text-xs text-white/70 text-center line-clamp-2 font-medium">
        {{ title }}
      </span>
      <span v-if="yearAndApp" class="relative z-10 text-[10px] text-white/50 mt-0.5">
        {{ yearAndApp }}
      </span>
    </div>

    <!-- Bottom gradient overlay for text readability (over real posters) -->
    <div
      v-if="showImage && imageLoaded"
      class="absolute inset-x-0 bottom-0 h-2/5 bg-gradient-to-t from-black/90 via-black/40 to-transparent"
    />

    <!-- Title + Year (bottom — frosted glass strip) -->
    <div
      v-if="showImage && imageLoaded"
      class="absolute inset-x-0 bottom-0 p-2 backdrop-blur-md bg-black/30"
    >
      <p class="poster-title text-xs font-medium text-white line-clamp-2 leading-tight">
        {{ title }}
      </p>
      <p v-if="yearAndApp" class="poster-title text-[10px] text-white/90 mt-0.5">
        {{ yearAndApp }}
      </p>
    </div>

    <!-- Score badge or Protected shield (top-right) -->
    <div
      v-if="isProtected"
      class="absolute top-1.5 right-1.5 rounded-full bg-emerald-500/90 px-1.5 py-0.5 shadow-md"
    >
      <ShieldCheck class="w-3 h-3 text-white" />
    </div>
    <div
      v-else-if="score != null"
      class="absolute top-1.5 right-1.5 rounded-full px-1.5 py-0.5 text-[10px] font-bold tabular-nums shadow-md"
      :class="scoreBadgeClass"
    >
      {{ score.toFixed(2) }}
    </div>

    <!-- Top-left: Lock icon (non-interactive) when selectable + protected — distinct from the
         top-right shield, which conveys "this item is protected"; this conveys "selection is
         locked off" so the two indicators don't read as duplicates. -->
    <div
      v-if="selectable && isProtected"
      class="absolute top-1.5 left-1.5 z-20 rounded bg-black/40 backdrop-blur-sm p-0.5 cursor-not-allowed"
      :title="$t('library.protectedTooltip')"
    >
      <LockIcon class="w-4 h-4 text-white/80" />
    </div>
    <!-- Top-left: Selection checkbox (when selectable) or Media type chip -->
    <button
      v-else-if="selectable"
      class="absolute top-1.5 left-1.5 z-20 rounded bg-black/40 backdrop-blur-sm p-0.5 transition-colors hover:bg-black/60"
      :class="{ 'bg-primary/80 hover:bg-primary/90': selected }"
      @click.stop="$emit('select')"
    >
      <component :is="selected ? CheckSquare : Square" class="w-4 h-4 text-white" />
    </button>
    <div
      v-else
      class="poster-pill absolute top-1.5 left-1.5 rounded-full px-2 py-0.5 text-[10px] font-semibold capitalize shadow-md ring-1 ring-primary/30 flex items-center gap-1"
      :class="mediaTypePillClass"
    >
      <component :is="mediaTypeIcon" class="w-2.5 h-2.5" />
      {{ mediaType }}
    </div>

    <!-- Bottom-right: Seasons badge -->
    <div
      v-if="seasonCount && seasonCount > 0"
      class="absolute bottom-1.5 right-1.5 rounded-full bg-black/50 backdrop-blur-sm px-1.5 py-0.5 text-[10px] font-medium text-white/80"
    >
      {{ seasonCount }} {{ seasonCount === 1 ? 'season' : 'seasons' }}
    </div>

    <!-- Bottom-left: Collection badge -->
    <div
      v-if="collectionName"
      class="absolute bottom-1.5 left-1.5 rounded-full bg-indigo-500/70 backdrop-blur-sm px-1.5 py-0.5 text-[10px] font-medium text-white flex items-center gap-0.5 max-w-[60%]"
      :title="collectionName"
    >
      <LayersIcon class="w-2.5 h-2.5 shrink-0" />
      <span class="truncate">{{ collectionName }}</span>
    </div>

    <!-- Queue status banner (above title gradient) -->
    <div
      v-if="queueStatus"
      class="absolute inset-x-0 bottom-10 z-10 flex items-center justify-center gap-1 py-1 text-xs font-semibold backdrop-blur-sm"
      :class="{
        'bg-amber-500/70 text-white uppercase tracking-wider': queueStatus === 'pending',
        'bg-emerald-500/70 text-white uppercase tracking-wider': queueStatus === 'approved',
        'bg-red-500/70 text-white uppercase tracking-wider': queueStatus === 'user_initiated',
        'bg-red-500/70 text-white uppercase tracking-wider animate-pulse':
          queueStatus === 'deleting',
        'bg-emerald-500/70 text-white': queueStatus === 'saved',
      }"
    >
      <ClockIcon v-if="queueStatus === 'pending'" class="w-3 h-3" />
      <CheckIcon v-else-if="queueStatus === 'approved'" class="w-3 h-3" />
      <ZapIcon v-else-if="queueStatus === 'user_initiated'" class="w-3 h-3" />
      <LoaderCircleIcon v-else-if="queueStatus === 'deleting'" class="w-3 h-3 animate-spin" />
      <ShieldCheckIcon v-else-if="queueStatus === 'saved'" class="w-3 h-3" />
      <span>{{ queueStatusLabel }}</span>
    </div>

    <!-- Sunset countdown banner (above title gradient) -->
    <div
      v-if="sunsetDaysRemaining != null && !queueStatus"
      class="absolute inset-x-0 bottom-10 z-10 flex items-center justify-center gap-1 py-1 text-xs font-semibold uppercase tracking-wider backdrop-blur-sm bg-orange-500/70 text-white"
    >
      <HourglassIcon class="w-3 h-3" />
      <span>{{ sunsetLabel }}</span>
    </div>
  </div>
</template>

<style scoped>
/* Text-shadow for title/year readability against any poster background */
.poster-title {
  text-shadow:
    0 1px 3px rgba(0, 0, 0, 0.8),
    0 0 8px rgba(0, 0, 0, 0.5);
}

/* Pill entrance stagger — lands slightly after card scale-in */
.poster-pill {
  animation: pill-land 0.25s ease-out both;
  animation-delay: 0.15s;
}

@keyframes pill-land {
  from {
    opacity: 0;
    transform: scale(0.8);
  }
  to {
    opacity: 1;
    transform: scale(1);
  }
}
</style>
