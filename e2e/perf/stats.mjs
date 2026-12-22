// Summaries of repeated measurements. Kept free of Puppeteer imports so their
// tests run without the e2e dependencies installed.
import { quantile } from './thumbs-metrics.mjs'

/** The samples in the order taken, with their median, p95, p99 and maximum. */
export function stats(samples) {
  if (!samples.length) throw new Error('no samples to summarise')
  const at = (p) => +quantile(samples, p).toFixed(1)
  return { n: samples.length, median: at(0.5), p95: at(0.95), p99: at(0.99), max: at(1), each: samples }
}

/**
 * Every number two builds' rounds have in common, by its path, as each
 * build's median over the rounds: { 'viewer.openMs': { a, b } }. The samples
 * behind a summary are left out, since the rounds hold them.
 */
export function medians(rounds) {
  const values = new Map()
  const walk = (name, value, path) => {
    if (typeof value === 'number') {
      const row = values.get(path) ?? { a: [], b: [] }
      row[name].push(value)
      values.set(path, row)
    } else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value))
        if (key !== 'each' && key !== 'n') walk(name, child, path ? `${path}.${key}` : key)
    }
  }
  for (const name of ['a', 'b']) for (const round of rounds[name]) walk(name, round, '')
  return Object.fromEntries(
    [...values]
      .filter(([, { a, b }]) => a.length && b.length)
      .map(([path, { a, b }]) => [path, { a: stats(a).median, b: stats(b).median }]),
  )
}

/** Which build goes first in each round: a then b, b then a, and so on, so drift falls on both alike. */
export const turns = (rounds) => Array.from({ length: rounds }, (_, i) => (i % 2 ? ['b', 'a'] : ['a', 'b']))
