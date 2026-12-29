// Local-only: fresh in-memory PGlite on a private Unix socket. Never loads app config.
// Default uses synthetic transport; --preflight does visibility GET only; --live needs a second opt-in.
import { spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdtemp, readdir, readFile, rm, realpath } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'


if (process.argv.length !== 3 || process.argv[2] !== '--live' || process.env.XIAOXIAO_LIVE_WORKER !== '1' || !process.env.XIAOXIAO_LIVE_JOURNAL) {
  console.error('Requires --live, XIAOXIAO_LIVE_WORKER=1 and a private journal directory.')
  process.exit(2)
}
const modality = process.env.XIAOXIAO_LIVE_MODALITY || 'video'
if (!['video', 'text', 'image'].includes(modality)) throw new Error('Invalid modality')
const testName = modality === 'video' ? '^TestXiaoxiaoLiveWorkerVideo$' : '^TestXiaoxiaoLiveWorkerModality$'
const spec = (path, fallback) => path ? pathToFileURL(path).href : fallback
const { PGlite } = await import(spec(process.env.PGLITE_MODULE, '@electric-sql/pglite'))
const { PGLiteSocketServer } = await import(spec(process.env.PGLITE_SOCKET_MODULE, '@electric-sql/pglite-socket'))
const db = new PGlite()
const socketDir = await realpath(await mkdtemp(join(tmpdir(), 'xiaoxiao-live-')))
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
  await db.exec(`CREATE TABLE public.xiaoxiao_live_marker(marker text NOT NULL);
    INSERT INTO public.xiaoxiao_live_marker VALUES ('${marker}');`)
  await server.start()

  const env = Object.fromEntries(Object.entries(process.env).filter(([name]) =>
    !name.startsWith('PG') && name !== 'DATABASE_URL' && name !== 'GOFLAGS' && name !== 'GODEBUG'))
  const child = spawn(process.env.GO_BINARY || 'go', ['test', './internal/generation', '-run', testName, '-count=1', '-timeout=8m', '-v'], {
    cwd: new URL('../', import.meta.url), stdio: 'inherit', env: { ...env,
      XIAOXIAO_LIVE_SOCKET: socketDir, XIAOXIAO_LIVE_NONCE: marker },
  })
  const code = await new Promise((resolve, reject) => { child.once('error', reject); child.once('close', resolve) })
  process.exitCode = code ?? 1
} finally {
  try { await server.stop(); await db.close() } finally {
    if (socketDir.split('/').at(-1).startsWith('xiaoxiao-live-')) await rm(socketDir, {recursive:true})
  }
}
