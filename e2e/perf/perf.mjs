// Measures one build on an indexed scratch library: cold start to a usable
// grid, idle memory, scroll frame times, first and warm search, the viewer,
// memory after use, and an album with and without its media filter. Run on
// mains power: a battery throttles everything.
//   node perf/perf.mjs [label] [exe] [dataDir]
// Without exe and dataDir it measures the build under test (bin/Lumen.exe or
// LUMEN_EXE) on a copy of the base library. LUMEN_E2E_PHOTOS=3000 makes that
// library the size the published figures were measured on.
import { mkdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { libraryCopy } from '../lib/fixtures.mjs'
import { EXE, WORK } from '../lib/suite.mjs'
import { stats } from './stats.mjs'
import { coldStart, idleMemory, session } from './workflows.mjs'

const [label = 'current', exeArg, dataArg] = process.argv.slice(2)
const build = {
  exe: exeArg ? resolve(exeArg) : EXE,
  dataDir: dataArg ? resolve(dataArg) : await libraryCopy(join(WORK, 'runs', 'perf', 'data')),
}

const out = { label, ...build }
try {
  // One unmeasured launch first: the first start of a new binary is scanned by Windows.
  await coldStart(build)
  const starts = []
  for (let i = 0; i < 5; i++) starts.push(await coldStart(build))
  out.coldStartMs = stats(starts)
  out.idleMemory = await idleMemory(build)
  await session(build, out)
} finally {
  // A failure still leaves what was measured before it.
  const dir = join(WORK, 'results', 'perf')
  mkdirSync(dir, { recursive: true })
  writeFileSync(join(dir, `${label}.json`), JSON.stringify(out, null, 2))
}
console.log(JSON.stringify(out, null, 2))
