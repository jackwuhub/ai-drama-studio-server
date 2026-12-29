// Isolated PostgreSQL regression; no upstream requests or DATABASE_URL.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, readdir, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

const spec = (path, fallback) => path ? pathToFileURL(path).href : fallback
const { PGlite } = await import(spec(process.env.PGLITE_MODULE, '@electric-sql/pglite'))
const { PGLiteSocketServer } = await import(spec(process.env.PGLITE_SOCKET_MODULE, '@electric-sql/pglite-socket'))
const db = new PGlite()
const socketDir = await mkdtemp(join(tmpdir(), 'model-current-xiaoxiao-'))
const server = new PGLiteSocketServer({ db, path: join(socketDir, '.s.PGSQL.5432'), maxConnections: 5 })
const passthrough = process.argv.includes('--passthrough')
const platform = process.argv.includes('--platform')
const aicost = process.argv.includes('--aicost')
const workerRouting = process.argv.includes('--worker-routing')
const full = process.argv.includes('--full') || passthrough || platform || aicost || workerRouting
async function run(packagePath, pattern) {
  const child = spawn(process.env.GO_BINARY || 'go', ['test', packagePath, '-run', pattern, '-count=1', '-v'], {
    cwd: new URL('../', import.meta.url), stdio: 'inherit', env: { ...process.env, XIAOXIAO_VIDEO_TEST_SOCKET_DIR: socketDir,
      MODEL_CURRENT_TEST_SOCKET_DIR: socketDir, XIAOXIAO_GENERATION_E2E: full ? '1' : '',
      // The video tests use native requests. Seed their published model without
      // applying the old quote parameter ceiling to the fixture setup.
      XIAOXIAO_NATIVE_PASSTHROUGH_TEST: (passthrough || packagePath === './internal/modeltemplate') ? '1' : '' },
  })
  const code = await new Promise((resolve, reject) => { child.once('error', reject); child.once('close', resolve) })
  assert.equal(code, 0)
}
try {
  await db.exec('CREATE TABLE xiaoxiao_video_test_marker(isolated boolean); INSERT INTO xiaoxiao_video_test_marker VALUES (true);')
  if (full) {
    const migrations = new URL('../migrations/', import.meta.url)
    for (const file of (await readdir(migrations)).filter(name => /^\d+_.+\.sql$/.test(name)).sort()) {
      const version = Number(file.split('_')[0])
      const sql = await readFile(new URL(file, migrations), 'utf8')
      await db.exec(`BEGIN;\n${sql}\nINSERT INTO schema_migrations(version,name,checksum)
        VALUES (${version},'fixture-${version}',repeat('0',64)) ON CONFLICT(version) DO NOTHING;\nCOMMIT;`)
    }
    await db.exec(`INSERT INTO operators(id,account,account_normalized,password_hash)
      VALUES ('95000000-0000-4000-8000-000000000001','operatorfixture','operatorfixture','test');
      CREATE TABLE model_current_test_marker(id integer); INSERT INTO model_current_test_marker VALUES (1);`)
  }
  await server.start()
  if (workerRouting) {
    await run('./internal/generation', '^TestWorker(StateRouting|TransactionRetry|ClaimsAndPostsUnknownBill)Postgres$')
  } else if (aicost) {
    await run('./internal/generation', '^TestAICostOriginalBillingPostgres$')
  } else if (platform) {
    await run('./internal/generation', '^TestPlatformXiaoxiaoVideoCompletionBeforeCachePostgres$')
  } else if (full) {
    await run('./internal/modeltemplate', '^TestOperatorModelConfigurationPG$/^saved_Gemini_Omni_markup')
    await run('./internal/generation', passthrough ? '^TestXiaoxiaoNativeVideoPassthroughPostgres$' : '^TestXiaoxiaoPublishedVideoEndToEndPostgres$')
  }
  if (!passthrough && !aicost && !workerRouting) await run('./internal/generation', '^TestXiaoxiao(HeldVideoSettlement|FinalStatement)Postgres$')
} finally {
  try {
    await server.stop()
    await db.close()
  } finally {
    // Delete only the freshly created private socket directory above.
    await rm(socketDir, { recursive: true })
  }
}
