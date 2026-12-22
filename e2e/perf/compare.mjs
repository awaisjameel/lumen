// Compares two builds on the workflows perf.mjs measures, the builds taking
// turns and turning about who goes first, so machine noise falls on both
// alike: launches cold starts, idles memory samples at rest and sessions runs
// through the rest. Each build has its own indexed library (perf/index.mjs
// makes one). The report is written after every step, so a failure keeps the
// rounds before it.
//   node perf/compare.mjs <exeA> <dataA> <exeB> <dataB> [launches] [idles] [sessions]
import { mkdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { WORK } from '../lib/suite.mjs'
import { medians, turns } from './stats.mjs'
import { coldStart, idleMemory, session } from './workflows.mjs'

const [exeA, dataA, exeB, dataB, launches = '8', idles = '3', sessions = '3'] = process.argv.slice(2)
if (!dataB)
  throw new Error('usage: node perf/compare.mjs <exeA> <dataA> <exeB> <dataB> [launches] [idles] [sessions]')
const builds = {
  a: { exe: resolve(exeA), dataDir: resolve(dataA) },
  b: { exe: resolve(exeB), dataDir: resolve(dataB) },
}
const out = { builds, rounds: { a: [], b: [] } }
const dir = join(WORK, 'results', 'perf')
mkdirSync(dir, { recursive: true })

async function alternate(rounds, measure) {
  for (const turn of turns(Number(rounds))) {
    for (const name of turn) {
      out.rounds[name].push(await measure(builds[name]))
      out.medians = medians(out.rounds)
      writeFileSync(join(dir, 'compare.json'), JSON.stringify(out, null, 2))
    }
  }
}

// One unmeasured launch each first: the first start of a new binary is scanned by Windows.
for (const build of Object.values(builds)) await coldStart(build)
await alternate(launches, async (build) => ({ coldStartMs: await coldStart(build) }))
await alternate(idles, async (build) => ({ idleMemory: await idleMemory(build, 45_000) }))
await alternate(sessions, (build) => session(build))
console.log(JSON.stringify(out.medians, null, 2))
