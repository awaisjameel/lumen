import { quantile } from './thumbs-metrics.mjs'

// Assign each gap to the window in which it ends, including gaps across
// the boundary. Dropping those would hide a stall just as input begins.
export function frameWindow(frames, start, duration) {
  const gaps = []
  const long = []
  for (let i = 1; i < frames.length; i++) {
    const end = frames[i]
    if (end < start || end >= start + duration) continue
    const ms = end - frames[i - 1]
    gaps.push(ms)
    if (ms > 50) long.push({ end, ms })
  }
  const over = (limit) => long.filter(({ ms }) => ms > limit).length * 60_000 / duration
  return {
    count: gaps.length, p95: quantile(gaps, 0.95), p99: quantile(gaps, 0.99), max: quantile(gaps, 1),
    perMinute: [over(50), over(100), over(250)], long,
  }
}
