/**
 * Data of the dashboard charts. Shared, so that the dashboard and replay_gap can
 * refetch it. `useDashboardCharts` draws it.
 */
import type { DashboardHistory } from '~/types/api';

export const DATE_RANGE_VALUES = ['1h', '6h', '24h', '7d', '30d', '90d'] as const;
export type DateRangeValue = (typeof DATE_RANGE_VALUES)[number];

const DATE_RANGE_KEYS: Record<DateRangeValue, string> = {
  '1h': 'dashboard.lastHour',
  '6h': 'dashboard.last6h',
  '24h': 'dashboard.last24h',
  '7d': 'dashboard.last7d',
  '30d': 'dashboard.last30d',
  '90d': 'dashboard.last90d',
};

export function useEngineHistory() {
  const api = useApi();
  const { t } = useI18n();

  const dateRange = useState<DateRangeValue>('engineHistoryRange', () => '30d');
  const history = useState<DashboardHistory | null>('engineHistoryData', () => null);

  const dateRangeOptions = computed(() =>
    DATE_RANGE_VALUES.map((value) => ({
      value,
      label: t(DATE_RANGE_KEYS[value]),
    })),
  );
  const dateRangeLabel = computed(() => t(DATE_RANGE_KEYS[dateRange.value]));

  async function fetchHistory() {
    const range = dateRange.value;
    try {
      const data = await api.GET('/dashboard-history', { query: { range } });
      // A slow answer must not replace the range chosen since then.
      if (range === dateRange.value) history.value = data ?? null;
    } catch (err) {
      console.warn('[Dashboard] fetchHistory failed:', err);
    }
  }

  return { dateRange, dateRangeOptions, dateRangeLabel, history, fetchHistory };
}
