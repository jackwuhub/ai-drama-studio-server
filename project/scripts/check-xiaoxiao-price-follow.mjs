// Disposable PostgreSQL wire test via PGlite. The harness reads neither
// DATABASE_URL nor production configuration.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, readdir, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

const moduleSpec = (path, fallback) => path ? pathToFileURL(path).href : fallback
const { PGlite } = await import(moduleSpec(process.env.PGLITE_MODULE, '@electric-sql/pglite'))
const socket = await import(moduleSpec(process.env.PGLITE_SOCKET_MODULE, '@electric-sql/pglite-socket'))
const PGliteSocketServer = socket.PGLiteSocketServer ?? socket.PGliteSocketServer
const db = new PGlite()
const migrations = new URL('../migrations/', import.meta.url)
const files = (await readdir(migrations)).filter(name => /^\d+_.+\.sql$/.test(name)).sort()
const socketDir = await mkdtemp(join(tmpdir(), 'model-current-'))
const server = new PGliteSocketServer({ db, path: join(socketDir, '.s.PGSQL.5432'), maxConnections: 1 })

try {
  for (const file of files) {
    const version = Number(file.split('_')[0])
    const sql = await readFile(new URL(file, migrations), 'utf8')
    await db.exec(`BEGIN;\n${sql}\nINSERT INTO schema_migrations(version,name,checksum)
      VALUES (${version},'fixture-${version}',repeat('0',64)) ON CONFLICT(version) DO NOTHING;\nCOMMIT;`)
  }
  await db.exec(`CREATE TABLE model_current_test_marker(id integer); INSERT INTO model_current_test_marker VALUES (1);`)
  await server.start()
  const child = spawn(process.env.GO_BINARY || 'go', ['test', './internal/models', '-run', '^TestXiaoxiaoPriceFollowPG$', '-count=1', '-v'], {
    cwd: new URL('../', import.meta.url), stdio: 'inherit', env: { ...process.env, MODEL_CURRENT_TEST_SOCKET_DIR: socketDir },
  })
  const code = await new Promise((resolve, reject) => { child.once('error', reject); child.once('close', resolve) })
  assert.equal(code, 0)
} finally {
  try {
    await server.stop()
    await db.close()
  } finally {
    // socketDir is the fresh private directory allocated above.
    await rm(socketDir, { recursive: true })
  }
}
