// Isolated PostgreSQL engine; never reads DATABASE_URL.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'

const { PGlite } = await import(process.env.PGLITE_MODULE ? pathToFileURL(process.env.PGLITE_MODULE).href : '@electric-sql/pglite')
const db = new PGlite()
const migrationsDir = new URL('../migrations/', import.meta.url)
const migrations = readdirSync(migrationsDir).filter(name => /^\d+_.+\.sql$/.test(name)).sort()
const uuid = n => `12345678-0000-4000-8000-${String(n).padStart(12, '0')}`
const model = n => `mdl-${n.toString(16).padStart(32, '0')}`
const operator = uuid(1)
const addOffering = (n, upstream) => db.query(`INSERT INTO public.model_offerings
  (id,public_model_id,upstream_model_id,display_name,capability,channel_scope,status,created_by,updated_by)
  VALUES ($1,$2,$3,$3,'text',$4,'unpublished',$5,$5)`, [uuid(n), model(n), upstream, `channel:test-${n}`, operator])
const saveOffering = n => db.query(`INSERT INTO public.model_current_configurations(offering_id,updated_by) VALUES ($1,$2)`, [uuid(n), operator])
const setSkill = (n, list) => db.query(`INSERT INTO public.skills (id,name,category,purpose,created_by,updated_by,applicable_models,applicable_capabilities,status)
  VALUES ($1,'test','filter','test',$2,$2,$3::jsonb,'["text"]','published')`, [uuid(n), operator, JSON.stringify(list)])
const applies = async (skill, offering) => (await db.query(`SELECT EXISTS (SELECT 1 FROM public.skills s
  WHERE s.id=$1::uuid AND s.status='published' AND jsonb_typeof(s.applicable_models)='array'
    AND (s.applicable_models='[]'::jsonb OR (EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=82) AND s.applicable_models ? $2::text))
    AND s.applicable_capabilities ? 'text') AS ok`, [uuid(skill), uuid(offering)])).rows[0].ok

try {
  const pending = migrations.find(name => name.startsWith('000082_'))
  assert.ok(pending)
  for (const file of migrations.filter(name => name < pending)) {
    try {
      await db.exec(`BEGIN;\n${readFileSync(new URL(file, migrationsDir), 'utf8')}\nCOMMIT;`)
    } catch (error) {
      throw new Error(`migration ${file}: ${error.message}`)
    }
  }
  await db.query(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'offline','offline','offline')`, [operator])
  for (const n of [2, 3]) await addOffering(n, 'shared-upstream')
  await saveOffering(2)
  await db.query(`UPDATE public.model_offerings SET status='retired' WHERE id=$1`, [uuid(2)])
  await saveOffering(3)
  assert.deepEqual((await db.query(`SELECT offering_id FROM public.model_public_call_names WHERE call_name='shared-upstream'`)).rows,
    [{ offering_id: uuid(3) }], 'fixture actually reclaims the old call name')

  await setSkill(4, [model(2), 'shared-upstream', uuid(3), 'missing'])
  await setSkill(5, [])
  await setSkill(6, ['shared-upstream'])
  await setSkill(7, [uuid(2)])
  await setSkill(8, { [uuid(3)]: true })
  await setSkill(9, null)
  await setSkill(10, [123, null, ''])
  assert.equal(await applies(7, 2), false, 'UUID-like historical list is not trusted before migration')
  assert.equal(await applies(5, 3), true)

  await db.exec(`BEGIN;\n${readFileSync(new URL(pending, migrationsDir), 'utf8')}
    INSERT INTO public.schema_migrations(version,name,checksum) VALUES(82,'test',repeat('0',64));
    COMMIT;`)
  const lists = (await db.query(`SELECT applicable_models FROM public.skills ORDER BY id`)).rows.map(row => row.applicable_models)
  assert.deepEqual(lists, [
    [uuid(2), 'legacy-unresolved:shared-upstream', `legacy-unresolved:${uuid(3)}`, 'legacy-unresolved:missing'],
    [], ['legacy-unresolved:shared-upstream'], [`legacy-unresolved:${uuid(2)}`],
    [`legacy-unresolved-json:{"${uuid(3)}": true}`], ['legacy-unresolved-json:null'],
    ['legacy-unresolved-json:123', 'legacy-unresolved-json:null', 'legacy-unresolved:'],
  ])
  assert.equal(await applies(4, 2), true, 'exact old ID preserves authorization on its original offering')
  assert.equal(await applies(4, 3), false, 'new owner of the alias cannot inherit authorization')
  assert.equal(await applies(5, 3), true, 'empty list remains unrestricted')
  for (const n of [6, 7, 8, 9, 10]) {
    assert.equal(await applies(n, 2), false)
    assert.equal(await applies(n, 3), false)
  }

  await assert.rejects(setSkill(11, ['shared-upstream']), { code: '23514' })
  await assert.rejects(setSkill(12, [null]), { code: '23514' })
  await assert.rejects(setSkill(13, [`${uuid(2)}\n`]), { code: '23514' })
  await setSkill(14, [uuid(3)])
  assert.equal(await applies(14, 3), true)
  assert.equal(await applies(14, 2), false)
  process.stdout.write('Skill offering migration and alias rebind checks passed (in-memory PGlite).\n')
} finally {
  await db.close()
}
