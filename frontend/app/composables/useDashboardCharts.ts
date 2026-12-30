/** ECharts options of the dashboard charts: disk usage and engine run duration. */
import { format } from 'echarts/core';
import type { DiskGroup } from '~/types/api';
import { slowRunLimits, usageAxis, usageLine, type UsagePoint } from '~/utils/dashboardCharts';
import { hasSeveralDisks } from '~/utils/diskChoice';
import { formatBytes, formatDuration } from '~/utils/format';

/** The same in every theme, because it means "slow" and not a certain disk. */
const WARNING_COLOR = '#f59e0b';

/** Height of the usage chart with one disk, and of each disk's lane with several. */
const CHART_HEIGHT = 120;
const LANE_HEIGHT = 72;

/** With at most this many points, a line alone is hard to see. */
const FEW_POINTS = 3;

interface UsageSeries {
  id: number;
  name: string;
  color: string;
  line: UsagePoint[];
}

export function useDashboardCharts(diskGroups: Ref<DiskGroup[]>) {
  const { t } = useI18n();
  const { history } = useEngineHistory();
  const { isRunning } = useEngineControl();
  const { chart1Color, chart2Color, chart3Color, chart4Color } = useThemeColors();
  const { destructiveColor, successColor, glowLineStyle, gradientArea, tooltipConfig, colorAlpha } =
    useEChartsDefaults();
  const { isDark } = useAppColorMode();

  const usageSeries = computed<UsageSeries[]>(() => {
    const colors = [chart1Color.value, chart2Color.value, chart3Color.value, chart4Color.value];
    return diskGroups.value
      .map((group, i) => {
        const disk = history.value?.disks.find((d) => d.diskGroupId === group.id);
        const number = hasSeveralDisks(group, diskGroups.value)
          ? ` · ${t('rules.diskNumber', { number: group.diskNumber })}`
          : '';
        return {
          id: group.id,
          name: group.mountPath + number,
          color: colors[i] ?? '#a1a1aa', // More disks share a neutral color
          line: disk ? usageLine(disk, history.value?.cleanups ?? []) : [],
        };
      })
      .filter((s) => s.line.length > 0);
  });
  const hasCleanups = computed(() =>
    usageSeries.value.some((s) => s.line.some((p) => p.deleted > 0)),
  );

  function row(marker: string, label: string, value: string) {
    return `<div>${marker} ${format.encodeHTML(label)} <b>${format.encodeHTML(value)}</b></div>`;
  }

  function heading(time: number) {
    return `<div style="font-weight:600">${new Date(time).toLocaleString()}</div>`;
  }

  const laneHeight = computed(() => (usageSeries.value.length > 1 ? LANE_HEIGHT : CHART_HEIGHT));
  const usageHeight = computed(() => laneHeight.value * usageSeries.value.length);

  // Each disk has its own lane and scale. On a shared scale, a nearly full disk and a
  // nearly empty one would both look flat.
  const usageOption = computed(() => {
    const series = usageSeries.value;
    const times = series.flatMap((s) => s.line.map((p) => p.x));
    const timeAxis = {
      type: 'time',
      show: false,
      min: Math.min(...times),
      max: Math.max(...times),
    };
    return {
      animation: true,
      grid: series.map((_, i) => ({
        top: i * laneHeight.value + 8,
        height: laneHeight.value - 12,
        right: 8,
        left: 8,
      })),
      xAxis: series.map((_, i) => ({ ...timeAxis, gridIndex: i })),
      yAxis: series.map((s, i) => ({
        type: 'value',
        show: false,
        gridIndex: i,
        ...usageAxis(s.line.map((p) => p.pct)),
      })),
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'line', lineStyle: { color: colorAlpha(chart1Color.value, 0.4) } },
        ...tooltipConfig(),
        formatter: (params: Array<{ seriesIndex: number; dataIndex: number; marker: string }>) => {
          let html = '';
          for (const { seriesIndex, dataIndex, marker } of params) {
            const disk = series[seriesIndex];
            const point = disk?.line[dataIndex];
            if (!disk || !point) continue;
            html ||= heading(point.x);
            html += row(marker, disk.name, `${point.pct.toFixed(1)}%`);
            html += `<div style="opacity:0.7">${t('dashboard.usedOf', {
              used: formatBytes(point.usedBytes),
              total: formatBytes(point.totalBytes),
            })}</div>`;
            if (point.deleted > 0) {
              html += `<div>${t(
                'dashboard.cleanedUp',
                { count: point.deleted, size: formatBytes(point.freedBytes) },
                point.deleted,
              )}</div>`;
            }
          }
          return html;
        },
      },
      series: series.map((s, i) => {
        const few = s.line.length <= FEW_POINTS;
        const last = s.line[s.line.length - 1]!;
        return {
          id: s.id,
          name: s.name,
          type: 'line',
          xAxisIndex: i,
          yAxisIndex: i,
          smooth: 0.5,
          smoothMonotone: 'x',
          showAllSymbol: true,
          symbol: few ? 'circle' : 'none',
          symbolSize: 6,
          itemStyle: { color: s.color },
          lineStyle: glowLineStyle(s.color, 2.5),
          areaStyle: gradientArea(s.color),
          data: s.line.map((p) =>
            p.deleted > 0
              ? {
                  value: [p.x, p.pct],
                  symbol: 'circle',
                  symbolSize: 9,
                  itemStyle: {
                    color: s.color,
                    borderColor: isDark.value ? '#fafafa' : '#ffffff',
                    borderWidth: 2,
                    shadowBlur: 10,
                    shadowColor: s.color,
                  },
                }
              : [p.x, p.pct],
          ),
          markPoint: isRunning.value
            ? {
                symbol: 'circle',
                symbolSize: 8,
                data: [{ coord: [last.x, last.pct] }],
                itemStyle: { color: s.color, shadowBlur: 12, shadowColor: s.color },
                animation: true,
              }
            : undefined,
        };
      }),
    };
  });

  const usageLegend = computed(() =>
    usageSeries.value.map((s) => ({
      id: s.id,
      name: s.name,
      color: s.color,
      pct: `${s.line[s.line.length - 1]!.pct.toFixed(0)}%`,
    })),
  );

  const typicalDuration = computed(() => formatDuration(history.value?.runs.typicalMs ?? 0));
  const slowestDuration = computed(() => formatDuration(history.value?.runs.slowestMs ?? 0));
  const hasRuns = computed(() => (history.value?.runs.points.length ?? 0) > 0);

  const durationOption = computed(() => {
    const runs = history.value?.runs;
    const points = runs?.points ?? [];
    const limits = slowRunLimits(runs?.typicalMs ?? 0);
    return {
      animation: true,
      grid: { top: 6, right: 4, bottom: 4, left: 4 },
      xAxis: { type: 'time', show: false },
      // Without a minimum height, normal differences would look like spikes.
      yAxis: {
        type: 'value',
        show: false,
        min: 0,
        max: Math.max(limits.slow, runs?.slowestMs ?? 0),
      },
      tooltip: {
        trigger: 'axis',
        ...tooltipConfig(),
        formatter: (params: Array<{ value: [number, number]; marker: string }>) => {
          const [first] = params;
          if (!first) return '';
          const [time, ms] = first.value;
          let html = heading(time) + row(first.marker, '', formatDuration(ms));
          if (runs && ms >= limits.slow) {
            const times = (ms / Math.max(runs.typicalMs, 1)).toFixed(1);
            html += `<div style="opacity:0.7">${t('dashboard.timesTypical', { times })}</div>`;
          }
          return html;
        },
      },
      visualMap: {
        type: 'piecewise',
        show: false,
        dimension: 1,
        pieces: [
          { lt: limits.slow, color: successColor.value },
          { gte: limits.slow, lt: limits.verySlow, color: WARNING_COLOR },
          { gte: limits.verySlow, color: destructiveColor.value },
        ],
      },
      series: [
        {
          name: t('dashboard.runDuration'),
          type: 'line',
          smooth: 0.5,
          smoothMonotone: 'x',
          symbol: points.length <= FEW_POINTS ? 'circle' : 'none',
          lineStyle: { width: 2 },
          areaStyle: { opacity: 0.15 },
          data: points.map((p) => [new Date(p.timestamp).getTime(), p.durationMs]),
        },
      ],
    };
  });

  return {
    usageOption,
    usageHeight,
    usageLegend,
    hasCleanups,
    durationOption,
    hasRuns,
    typicalDuration,
    slowestDuration,
  };
}
