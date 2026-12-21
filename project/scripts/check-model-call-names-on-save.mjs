// Isolated in-memory test; does not read DATABASE_URL.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'

const { PGlite } = await import(process.env.PGLITE_MODULE ? pathToFileURL(process.env.PGLITE_MODULE).href : '@electric-sql/pglite')
const db = new PGlite()
const dir = new URL('../migrations/', import.meta.url)
const migrations = readdirSync(dir).filter(name => /^\d+_.+\.sql$/.test(name)).sort()
const migrate = name => db.exec(`BEGIN;\n${readFileSync(new URL(name, dir), 'utf8')}\nCOMMIT;`)
const uuid = n => `12345678-0000-4000-8000-${String(n).padStart(12, '0')}`
const model = n => `mdl-${n.toString(16).padStart(32, '0')}`
const operator = uuid(1)
const offering = (n, upstream, status = 'unpublished') => db.query(`INSERT INTO model_offerings
  (id,public_model_id,upstream_model_id,display_name,capability,channel_scope,status,created_by,updated_by)
  VALUES ($1,$2,$3,$3,'text',$4,$5,$6,$6)`, [uuid(n), model(n), upstream, `channel:test-${n}`, status, operator])
const save = n => db.query(`INSERT INTO model_current_configurations(offering_id,updated_by) VALUES ($1,$2)`, [uuid(n), operator])
const owner = async name => (await db.query('SELECT offering_id FROM model_public_call_names WHERE call_name=$1', [name])).rows[0]?.offering_id
const primary = async n => (await db.query('SELECT model_public_call_name($1) AS name', [model(n)])).rows[0].name

try {
  for (const file of migrations.filter(name => Number(name.split('_')[0]) < 72)) await migrate(file)
  await db.query('INSERT INTO operators(id,account,account_normalized,password_hash) VALUES ($1,$2,$2,$3)', [operator, 'offline', 'offline'])
  await offering(2, 'existing')
  await save(2)
  await db.query(`UPDATE model_current_configurations SET specification=$1 WHERE offering_id=$2`,
    [{ schema_version: 1, model_id: model(2), capabilities: [] }, uuid(2)])
  await db.query('SELECT allocate_model_public_call_name($1,$2)', [model(2), 'existing'])
  await offering(3, 'existing')
  await db.query('SELECT allocate_model_public_call_name($1,$2)', [model(3), 'existing'])
  await offering(8, 'legacy-draft', 'draft')
  await offering(9, 'legacy-testing', 'testing')
  for (const file of migrations.filter(name => [72, 73, 74].includes(Number(name.split('_')[0])))) await migrate(file)
  assert.equal(await owner('existing'), uuid(2))
  assert.equal(await primary(2), 'existing-01')
  assert.equal(await primary(3), 'existing-02')
  assert.deepEqual((await db.query('SELECT status FROM model_offerings WHERE id IN ($1,$2) ORDER BY id', [uuid(8), uuid(9)])).rows,
    [{ status: 'unpublished' }, { status: 'unpublished' }])
  assert.equal(await owner('legacy-draft'), undefined, 'unconfigured legacy candidates do not reserve names')
  await assert.rejects(offering(10, 'invalid-state', 'draft'), { code: '23514' })
  assert.deepEqual((await db.query(`SELECT to_regclass('public.model_execution_probe_attempts') AS configured,
    to_regclass('public.model_connectivity_attempts') AS legacy`)).rows, [{ configured: null, legacy: null }])
  await offering(4, 'foo-2')
  assert.equal(await owner('foo-2'), undefined)
  await save(4)
  assert.equal(await primary(4), 'foo-2')
  await offering(5, 'foo-2-backup-01')
  await save(5)
  await offering(6, 'foo-2')
  await save(6)
  assert.equal(await primary(6), 'foo-2-backup-02')
  assert.deepEqual(await Promise.all(['foo-2', 'foo-2-backup-01', 'foo-2-backup-02'].map(owner)), [uuid(4), uuid(5), uuid(6)],
    'saving an unpublished model reserves its name without changing occupied names')
  await db.query("UPDATE model_offerings SET status='retired' WHERE id IN ($1,$2)", [uuid(5), uuid(6)])
  await db.query('DELETE FROM model_current_configurations WHERE offering_id IN ($1,$2)', [uuid(5), uuid(6)])
  await offering(7, 'foo-2')
  await save(7)
  assert.equal(await owner('foo-2-backup-01'), uuid(5), 'retired different model is not reclaimable')
  assert.equal(await owner('foo-2-backup-02'), uuid(7), 'retired same model is reclaimed')
  await db.query("UPDATE model_offerings SET status='unpublished' WHERE id=$1", [uuid(6)])
  await save(6)
  assert.equal(await primary(6), 'foo-2-backup-03', 'original owner cannot take back a claimed name')
  await db.query('DELETE FROM model_current_configurations WHERE offering_id=$1', [uuid(6)])
  await save(6)
  assert.equal(await primary(6), 'foo-2-backup-03', 'still-owned name is preserved')
  await db.exec(`SET enable_seqscan=off`)
  const planFor = async (query, values) => JSON.stringify((await db.query(`EXPLAIN (FORMAT JSON) ${query}`, values)).rows)
  assert.match(await planFor('SELECT offering_id FROM model_public_call_names WHERE call_name=$1', ['foo-2']), /model_public_call_names_pkey/)
  assert.match(await planFor('SELECT id FROM model_offerings WHERE channel_scope=$1 AND upstream_model_id=$2', ['channel:test-6', 'foo-2']), /model_offerings_channel_model_lookup_idx/)
  await offering(11, '火山-超分-720p')
  await save(11)
  await offering(12, '火山-超分-720p')
  await save(12)
  assert.equal(await primary(11), '火山-超分-720p')
  assert.equal(await primary(12), '火山-超分-720p-backup-01')
  await offering(13, uuid(13))
  await save(13)
  assert.equal(await primary(13), `model-${uuid(13)}`, 'new call names must not look like raw offering IDs')
  const templateMigration = migrations.find(name => name.startsWith('000081_'))
  if (templateMigration) {
    const current = async () => (await db.query('SELECT specification,revision,config_token FROM model_current_configurations WHERE offering_id=$1', [uuid(2)])).rows[0]
    const old = await current()
    await migrate(templateMigration)
    assert.deepEqual(await current(), { ...old, specification: { ...old.specification, model_id: uuid(2) } })
    const bindingGuard = migrations.find(name => name.startsWith('000086_'))
    if (bindingGuard) {
      await migrate(bindingGuard)
      await assert.rejects(db.query(`UPDATE model_current_configurations SET specification=$1 WHERE offering_id=$2`,
        [{ ...old.specification, model_id: uuid(3) }, uuid(2)]), { code: '23514' })
      await assert.rejects(db.query(`UPDATE model_current_configurations SET specification='{}' WHERE offering_id=$1`, [uuid(2)]), { code: '23514' })
      assert.deepEqual(await current(), { ...old, specification: { ...old.specification, model_id: uuid(2) } })
    }
  }
  const retirement = migrations.find(name => name.startsWith('000089_'))
  if (retirement) {
    for (const prefix of ['000087_', '000088_']) await migrate(migrations.find(name => name.startsWith(prefix)))
    await migrate(retirement)
    assert.equal(await primary(2), 'existing-01')
    assert.equal(await owner('existing'), uuid(2))
    assert.equal(await owner('foo-2-backup-02'), uuid(7))
    const lookup = async key => (await db.query('SELECT offering_id_for_legacy_model_key($1) AS id', [key])).rows[0].id
    assert.equal(await lookup(model(2)), uuid(2))
    assert.equal(await lookup(uuid(2)), uuid(2))
    assert.equal(await lookup('existing'), null)
    await assert.rejects(db.query('UPDATE model_offerings SET historical_model_key=$1 WHERE id=$2', [model(30), uuid(2)]), { code: '23514' })
    assert.equal((await db.query(`SELECT count(*)::int AS n FROM information_schema.columns
      WHERE table_schema='public' AND table_name='model_offerings' AND column_name='public_model_id'`)).rows[0].n, 0)
  }
  console.log('model call names on save: PASS')
} finally {
  await db.close()
}
