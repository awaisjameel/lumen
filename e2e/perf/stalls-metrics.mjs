import { quantile } from './thumbs-metrics.mjs'

// Assign each gap to the window in which it ends, including gaps across
// the boundary. Dropping those would hide a stall just as input begins.
export function frameWindow(frames, start, duration) {
  const gaps = []
  const long = []
  for (let i = 1; i < frames.length; i++) {
    const end = frames[i]
    if (end < start || end >= start + duration) continue
    // Subtraction of fractional timestamps can put exactly 50 ms just over
    // the threshold. Keep microseconds before making the comparison.
    const ms = Math.round((end - frames[i - 1]) * 1000) / 1000
    gaps.push(ms)
    if (ms > 50) long.push({ end, ms })
  }
  const over = (limit) => long.filter(({ ms }) => ms > limit).length * 60_000 / duration
  return {
    count: gaps.length, p95: quantile(gaps, 0.95), p99: quantile(gaps, 0.99), max: quantile(gaps, 1),
    perMinute: [over(50), over(100), over(250)], long,
  }
}

// The event observer omits short inputs. Keep their place in the distribution
// without assigning a made-up duration to them.
export function keyTimings({ keys, paints }) {
  const byStart = new Map(paints)
  const times = keys.map((start) => byStart.get(start) ?? 0)
  const at = (p) => quantile(times, p) || '<16'
  return { reported: paints.length, count: keys.length, median: at(0.5), p95: at(0.95), max: at(1) }
}

// The DevTools process clock is in microseconds. Each reload has its own
// document clock and may even use a different renderer.
export function rendererSlices(trace, events, documentIndex) {
  const marks = trace.filter(([name]) => name === 'lumen-start').sort((a, b) => a[1] - b[1])
  const [, stamp, , pid, tid] = marks[documentIndex]
  return trace.flatMap(([name, time, duration, process, thread]) => {
    if (process !== pid || thread !== tid || !duration) return []
    const start = events.mark + (time - stamp) / 1000
    return [{ name, start, end: start + duration / 1000 }]
  })
}

export function gapContext({ ms, end }, events, slices) {
  const start = end - ms
  const totals = {}
  for (const slice of slices) {
    const overlap = Math.min(slice.end, end) - Math.max(slice.start, start)
    if (overlap > 0) totals[slice.name] = (totals[slice.name] ?? 0) + overlap
  }
  return {
    longTask: events.tasks.some(([at, duration]) => at < end && at + duration > start),
    resized: events.refresh.some((at) => at >= start && at < end),
    ...totals,
  }
}
