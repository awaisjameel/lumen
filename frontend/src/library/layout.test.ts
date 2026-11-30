import { expect, it } from 'vitest'
import { buildLayout, prefetchDays, rowOfItem } from './layout'

it('stops the prefetch span at an oversized day until its rows reach the viewport', () => {
  const newest = '2026-11-30'
  const importDay = '2026-11-29'
  const oldest = '2026-11-28'
  const layout = buildLayout(
    [
      { day: newest, count: 72 },
      { day: importDay, count: 10000 },
      { day: oldest, count: 20 },
    ],
    600,
    120,
  )
  const last = rowOfItem(layout, newest, 71)
  expect(prefetchDays(layout, 0, last, 0, layout.rows.length - 1)).toEqual([newest])
  const firstImportRow = rowOfItem(layout, importDay, 0)
  expect(prefetchDays(layout, last, firstImportRow, 0, firstImportRow + 10)).toEqual([newest, importDay])
})

it('budgets whole off-screen days on each side of the viewport', () => {
  const layout = buildLayout(
    [
      { day: '2026-11-30', count: 600 },
      { day: '2026-11-29', count: 600 },
      { day: '2026-11-28', count: 40 },
      { day: '2026-11-27', count: 780 },
      { day: '2026-11-26', count: 420 },
    ],
    600,
    120,
  )
  const first = rowOfItem(layout, '2026-11-28', 0)
  expect(prefetchDays(layout, first, first + 3, 0, layout.rows.length - 1)).toEqual([
    '2026-11-28',
    '2026-11-29',
    '2026-11-27',
  ])
})
