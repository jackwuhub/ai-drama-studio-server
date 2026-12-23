// Disposable in-memory database; deliberately ignores DATABASE_URL.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, readdir, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

const moduleSpec = (path, fallback) => path ? pathToFileURL(path).href : fallback
const { PGlite } = await import(moduleSpec(process.env.PGLITE_MODULE, '@electric-sql/pglite'))
const { PGLiteSocketServer } = await import(moduleSpec(process.env.PGLITE_SOCKET_MODULE, '@electric-sql/pglite-socket'))
const db = new PGlite()
const migrations = new URL('../migrations/', import.meta.url)
const files = (await readdir(migrations)).filter(name => /^\d+_.+\.sql$/.test(name)).sort()
const socketDir = await mkdtemp(join(tmpdir(), 'catalog-sync-'))
const server = new PGLiteSocketServer({ db, path: join(socketDir, '.s.PGSQL.5432'), maxConnections: 1 })

try {
  for (const file of files) {
    const version = Number(file.split('_')[0])
    if (version > 104) break
    const sql = await readFile(new URL(file, migrations), 'utf8')
    await db.exec(`BEGIN;\n${sql}\nINSERT INTO schema_migrations(version,name,checksum)
      VALUES (${version},'fixture-${version}',repeat('0',64)) ON CONFLICT(version) DO NOTHING;\nCOMMIT;`)
  }
  await db.exec(`INSERT INTO operators(id,account,account_normalized,password_hash)
    VALUES ('95000000-0000-4000-8000-000000000001','operatorfixture','operatorfixture','test');
    CREATE TABLE catalog_sync_test_marker(id integer);
    INSERT INTO catalog_sync_test_marker VALUES (1);`)
  await server.start()
  const child = spawn(process.env.GO_BINARY || 'go', ['test', './internal/models', '-run', '^TestCatalog(Sync|Price)NoticesPG$', '-count=1', '-v'], {
    cwd: new URL('../', import.meta.url), stdio: 'inherit', env: { ...process.env, CATALOG_SYNC_TEST_SOCKET_DIR: socketDir },
  })
  const code = await new Promise((resolve, reject) => { child.once('error', reject); child.once('close', resolve) })
  assert.equal(code, 0)
} finally {
  try {
    await server.stop()
    await db.close()
  } finally {
    // Only remove the dedicated directory freshly created by mkdtemp above.
    await rm(socketDir, { recursive: true })
  }
}
