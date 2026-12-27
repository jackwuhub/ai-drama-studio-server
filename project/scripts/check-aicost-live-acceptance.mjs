// Local-only: fresh in-memory PGlite on a private Unix socket. Never loads app config.
// Default uses synthetic transport; --preflight does visibility GET only; --live needs a second opt-in.
import { spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdtemp, readdir, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

const arg = process.argv.slice(2)
const mode = arg.length === 0 ? 'offline' : arg.length === 1 && ({ '--preflight': 'preflight', '--live': 'live' })[arg[0]]
if (!mode || (mode === 'live' && process.env.AICOST_LIVE_ACCEPTANCE !== '1')) {
  console.error('Use no argument for offline, --preflight for GET-only, or --live with AICOST_LIVE_ACCEPTANCE=1.')
  process.exit(2)
}
const spec = (path, fallback) => path ? pathToFileURL(path).href : fallback
const { PGlite } = await import(spec(process.env.PGLITE_MODULE, '@electric-sql/pglite'))
const { PGLiteSocketServer } = await import(spec(process.env.PGLITE_SOCKET_MODULE, '@electric-sql/pglite-socket'))
const db = new PGlite()
const socketDir = await mkdtemp(join(tmpdir(), 'aicost-live-pglite-'))
const marker = randomBytes(32).toString('hex')
const server = new PGLiteSocketServer({ db, path: join(socketDir, '.s.PGSQL.5432'), maxConnections: 5 })
try {
  const migrations = new URL('../migrations/', import.meta.url)
  for (const file of (await readdir(migrations)).filter(name => /^\d+_.+\.sql$/.test(name)).sort()) {
    const version = Number(file.split('_')[0])
    const sql = await readFile(new URL(file, migrations), 'utf8')
    await db.exec(`BEGIN;\n${sql}\nINSERT INTO schema_migrations(version,name,checksum)
      VALUES (${version},'fixture-${version}',repeat('0',64)) ON CONFLICT(version) DO NOTHING;\nCOMMIT;`)
  }
  await db.exec(`CREATE TABLE public.aicost_live_test_marker(marker text NOT NULL);
    INSERT INTO public.aicost_live_test_marker VALUES ('${marker}');`)
  await server.start()
  const env = Object.fromEntries(Object.entries(process.env).filter(([name]) =>
    !name.startsWith('PG') && name !== 'DATABASE_URL' && name !== 'GOFLAGS' && name !== 'GODEBUG'))
  if (mode === 'offline') delete env.AICOST_API_KEY
  const child = spawn(process.env.GO_BINARY || 'go', ['test', './internal/generation', '-run', '^TestAICostAcceptance(Fixture|JournalClaim)$', '-count=1', '-timeout=15m', '-v'], {
    cwd: new URL('../', import.meta.url), stdio: 'inherit', env: { ...env,
      AICOST_TEST_MODE: mode, AICOST_TEST_SOCKET: socketDir, AICOST_TEST_DB_MARKER: marker },
  })
  const code = await new Promise((resolve, reject) => { child.once('error', reject); child.once('close', resolve) })
  process.exitCode = code ?? 1
} finally {
  try {
    await server.stop()
    await db.close()
  } finally {
    // Delete only the freshly created private socket directory, never the journal.
    if (socketDir === join(tmpdir(), socketDir.split('/').at(-1)) && socketDir.split('/').at(-1).startsWith('aicost-live-pglite-')) {
      await rm(socketDir, { recursive: true })
    }
  }
}
