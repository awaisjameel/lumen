import { expect, it } from 'vitest'
import { THUMB_LARGE, THUMB_SMALL, ThumbFit } from '../bridge'
import { buildLayout, prefetchDays, rowOfItem, tileThumb } from './layout'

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

it.each([
  ['an ordinary photo', 6000, 4000, 190, 1, ThumbFit.ThumbCover, THUMB_SMALL],
  ['an ordinary photo on a dense display', 6000, 4000, 190, 2, ThumbFit.ThumbCover, THUMB_SMALL],
  ['a phone screenshot', 1080, 2340, 190, 1, ThumbFit.ThumbCover, THUMB_SMALL],
  ['a long screenshot', 1080, 9000, 190, 1, ThumbFit.ThumbCover, THUMB_LARGE],
  ['a panorama', 16000, 3000, 190, 1, ThumbFit.ThumbCover, THUMB_LARGE],
  ['a panorama shown whole', 16000, 3000, 190, 1, ThumbFit.ThumbContain, THUMB_SMALL],
  ['a photo in the largest tiles', 6000, 4000, 360, 1.5, ThumbFit.ThumbCover, THUMB_LARGE],
  ['a photo of unknown size', 0, 0, 360, 2, ThumbFit.ThumbCover, THUMB_SMALL],
  ['a photo smaller than its thumbnail', 200, 20, 360, 2, ThumbFit.ThumbCover, THUMB_SMALL],
])('gives %s the thumbnail that looks sharp in its cell', (_, w, h, cell, ratio, fit, size) => {
  expect(tileThumb({ w, h }, cell, ratio, fit)).toBe(size)
})
