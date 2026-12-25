import { describe, it, expect } from 'vitest';
import { buildHeatmapWeeks, formatDayLabel, intensityLevel } from './heatmap';
import type { HeatmapDay } from './api';

describe('intensityLevel', () => {
  it('is 0 for an empty day, whatever the max', () => {
    expect(intensityLevel(0, 0)).toBe(0);
    expect(intensityLevel(0, 40)).toBe(0);
  });

  it('puts the busiest day at the top of the five-step ramp', () => {
    expect(intensityLevel(10, 10)).toBe(4);
    expect(intensityLevel(1, 1)).toBe(1);
  });

  it('spreads the range between 1 and 4 without ever hitting 0', () => {
    const levels = [1, 3, 5, 6, 10].map((c) => intensityLevel(c, 10));
    expect(levels).toEqual([1, 1, 2, 2, 4]);
    for (const level of levels) {
      expect(level).toBeGreaterThanOrEqual(1);
      expect(level).toBeLessThanOrEqual(4);
    }
  });

  it('never returns more than 4 even if a count exceeds the reported max', () => {
    expect(intensityLevel(99, 3)).toBe(4);
  });
});

describe('formatDayLabel', () => {
  it('reads as a sentence, with the count first and the date spelled out', () => {
    expect(formatDayLabel('2026-08-16', 3)).toBe('3 activities on Sunday, 16 August 2026');
  });

  it('says "1 activity", not "1 activities"', () => {
    expect(formatDayLabel('2026-08-16', 1)).toBe('1 activity on Sunday, 16 August 2026');
  });

  it('names an empty day rather than leaving it unlabelled', () => {
    expect(formatDayLabel('2026-08-16', 0)).toBe('No activity on Sunday, 16 August 2026');
  });

  it('reads the date as a calendar date, not an instant — no local-timezone drift', () => {
    // `new Date('2026-01-01')` is UTC midnight, which is 31 December in every
    // western timezone. Getting this wrong shifts every label by a day for
    // half the world.
    expect(formatDayLabel('2026-01-01', 0)).toBe('No activity on Thursday, 1 January 2026');
    expect(formatDayLabel('2026-12-31', 2)).toBe('2 activities on Thursday, 31 December 2026');
  });
});

function daysFrom(start: string, count: number, counts: Record<string, number> = {}): HeatmapDay[] {
  const days: HeatmapDay[] = [];
  const base = Date.parse(`${start}T00:00:00Z`);
  for (let i = 0; i < count; i += 1) {
    const date = new Date(base + i * 86_400_000).toISOString().slice(0, 10);
    days.push({ date, count: counts[date] ?? 0 });
  }
  return days;
}

describe('buildHeatmapWeeks', () => {
  it('lays days into ISO weeks, padding the partial first and last columns', () => {
    // 2026-08-12 is a Wednesday; 2026-08-16 is a Sunday.
    const weeks = buildHeatmapWeeks(daysFrom('2026-08-12', 5), 0);

    expect(weeks).toHaveLength(1);
    expect(weeks[0]!.cells.map((c) => c?.date ?? null)).toEqual([
      null,
      null,
      '2026-08-12',
      '2026-08-13',
      '2026-08-14',
      '2026-08-15',
      '2026-08-16',
    ]);
  });

  it('always yields 7 rows per column so the grid stays rectangular', () => {
    const weeks = buildHeatmapWeeks(daysFrom('2026-06-03', 40), 0);
    for (const week of weeks) {
      expect(week.cells).toHaveLength(7);
    }
  });

  it('keeps every day the API sent, in order, exactly once', () => {
    const days = daysFrom('2026-06-03', 40);
    const flattened = buildHeatmapWeeks(days, 0)
      .flatMap((w) => w.cells)
      .filter((c) => c !== null)
      .map((c) => c!.date);
    expect(flattened).toEqual(days.map((d) => d.date));
  });

  it('carries the count, level and accessible label on each cell', () => {
    const days = daysFrom('2026-08-10', 7, { '2026-08-11': 4 });
    const cells = buildHeatmapWeeks(days, 4)[0]!.cells;

    expect(cells[1]).toMatchObject({ date: '2026-08-11', count: 4, level: 4 });
    expect(cells[1]!.label).toBe('4 activities on Tuesday, 11 August 2026');
    expect(cells[0]).toMatchObject({ date: '2026-08-10', count: 0, level: 0 });
  });

  it('labels a column with a month name only where the month turns over', () => {
    // Four full ISO weeks straddling the end of June 2026.
    const weeks = buildHeatmapWeeks(daysFrom('2026-06-15', 28), 0);
    expect(weeks.map((w) => w.monthLabel)).toEqual([null, null, 'Jul', null]);
  });

  it('returns nothing for an empty window rather than throwing', () => {
    expect(buildHeatmapWeeks([], 0)).toEqual([]);
  });
});
