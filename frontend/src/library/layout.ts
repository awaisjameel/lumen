// Pure layout maths for the virtualized grid. The whole library's layout is
// built from per-day counts alone, so the scroll height is right before a
// single item is loaded, and scrolling to 2014 is instant.

import { THUMB_LARGE, THUMB_SMALL, ThumbFit } from '../bridge'
import type { DayBucket, GridItem, ThumbSize } from '../bridge'

const HEADER_H = 48
export const GAP = 4
export const PREFETCH_ITEMS_PER_SIDE = 1024

/** A day's header, or a row of cells: items [start, start+n) of that day. */
export type Row =
  { kind: 'header'; day: string; count: number } | { kind: 'cells'; day: string; start: number; n: number }

export interface Layout {
  rows: Row[]
  cols: number
  cell: number // square cell size in px
  caption: number // height under each cell for its caption, px
  offsets: number[] // top of each row
  total: number
  headers: boolean // whether each day starts with a header row
  rowOfDay: Map<string, number> // day -> its first row (the header, if any)
  countOfDay: Map<string, number>
}

export function rowHeight(row: Row, layout: Pick<Layout, 'cell' | 'caption'>): number {
  return row.kind === 'header' ? HEADER_H : layout.cell + layout.caption + GAP
}

export interface LayoutOptions {
  /** Whether each group starts with a header row (search results have none). */
  headers?: boolean
  /** Room under every cell for a caption, px, so rows keep one height. */
  caption?: number
}

/**
 * Lay out groups in square cells that fill the width exactly. Timeline groups
 * are days, each under a header; search results are one group without one.
 */
export function buildLayout(
  buckets: DayBucket[],
  width: number,
  target: number,
  { headers = true, caption = 0 }: LayoutOptions = {},
): Layout {
  const cols = Math.max(1, Math.floor((width + GAP) / (target + GAP)))
  const cell = Math.max(40, Math.floor((width - GAP * (cols - 1)) / cols))
  const sized = { cell, caption }
  const rows: Row[] = []
  const offsets: number[] = []
  const rowOfDay = new Map<string, number>()
  const countOfDay = new Map<string, number>()
  let y = 0
  const push = (r: Row) => {
    rows.push(r)
    offsets.push(y)
    y += rowHeight(r, sized)
  }
  for (const b of buckets) {
    rowOfDay.set(b.day, rows.length)
    countOfDay.set(b.day, b.count)
    if (headers) push({ kind: 'header', day: b.day, count: b.count })
    for (let start = 0; start < b.count; start += cols) {
      push({ kind: 'cells', day: b.day, start, n: Math.min(cols, b.count - start) })
    }
  }
  return { rows, cols, cell, caption, offsets, total: y, headers, rowOfDay, countOfDay }
}

/** How far a small thumbnail may be enlarged to fill its cell before it looks soft enough to need the large one. */
const MAX_ENLARGEMENT = 2.5

/**
 * Which thumbnail a cell shows. The small one serves ordinary photos at
 * ordinary sizes, so scrolling stays cheap. A long screenshot or a panorama
 * keeps only a few pixels of its short edge there, and the largest tiles
 * spread any photo thin, so those take the large one.
 */
export function tileThumb(item: Pick<GridItem, 'w' | 'h'>, cell: number, pixelRatio: number, fit: ThumbFit): ThumbSize {
  const long = Math.max(item.w, item.h)
  const short = Math.min(item.w, item.h)
  if (short <= 0 || long <= THUMB_SMALL) return THUMB_SMALL // unknown, or no larger than the small one
  const fills = fit === ThumbFit.ThumbContain ? THUMB_SMALL : (THUMB_SMALL * short) / long
  return cell * pixelRatio > fills * MAX_ENLARGEMENT ? THUMB_LARGE : THUMB_SMALL
}

/** Limit speculative reads by the number of items a whole day would send. */
export function prefetchDays(layout: Layout, first: number, last: number, from: number, to: number): string[] {
  const wanted = new Set<string>()
  for (let i = first; i <= last; i++) {
    const row = layout.rows[i]
    if (row) wanted.add(row.day)
  }
  function extend(start: number, stop: number, step: -1 | 1) {
    let remaining = PREFETCH_ITEMS_PER_SIDE
    for (let i = start; step < 0 ? i >= stop : i <= stop; i += step) {
      const day = layout.rows[i]?.day
      if (day === undefined || wanted.has(day)) continue
      const count = layout.countOfDay.get(day) ?? 0
      // Days reads one contiguous span. Stop here so it cannot fetch the
      // skipped day between two requested ones.
      if (count > remaining) break
      wanted.add(day)
      remaining -= count
    }
  }
  extend(first - 1, Math.max(0, from), -1)
  extend(last + 1, Math.min(layout.rows.length - 1, to), 1)
  return [...wanted]
}

/** Index of the row containing y (binary search over offsets). */
export function rowAt(layout: Layout, y: number): number {
  const o = layout.offsets
  let lo = 0
  let hi = o.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if ((o[mid] ?? Infinity) <= y) lo = mid
    else hi = mid - 1
  }
  return lo
}

/** Row index for item i of a day. */
export function rowOfItem(layout: Layout, day: string, i: number): number {
  const first = layout.rowOfDay.get(day)
  if (first === undefined || i < 0) return -1
  return first + (layout.headers ? 1 : 0) + Math.floor(i / layout.cols)
}

export interface Pos {
  day: string
  i: number
}

/** Keyboard movement: left/right walk the timeline, up/down keep the column. */
export function move(layout: Layout, from: Pos, dir: 'left' | 'right' | 'up' | 'down'): Pos | null {
  const r = rowOfItem(layout, from.day, from.i)
  if (r < 0) return null
  const row = layout.rows[r]
  if (row?.kind !== 'cells') return null
  const col = from.i - row.start

  if (dir === 'left' || dir === 'right') {
    const step = dir === 'right' ? 1 : -1
    const i = from.i + step
    const count = layout.countOfDay.get(from.day) ?? 0
    if (i >= 0 && i < count) return { day: from.day, i }
    // Cross into the neighbouring day.
    for (let k = r + step; k >= 0 && k < layout.rows.length; k += step) {
      const nr = layout.rows[k]
      if (nr?.kind === 'cells') return { day: nr.day, i: step > 0 ? nr.start : nr.start + nr.n - 1 }
    }
    return null
  }

  const step = dir === 'down' ? 1 : -1
  for (let k = r + step; k >= 0 && k < layout.rows.length; k += step) {
    const nr = layout.rows[k]
    if (nr?.kind === 'cells') return { day: nr.day, i: nr.start + Math.min(col, nr.n - 1) }
  }
  return null
}
