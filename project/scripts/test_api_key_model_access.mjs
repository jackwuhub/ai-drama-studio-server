// Run from project: node scripts/test_api_key_model_access.mjs <PGlite entry path>
// Uses a fresh in-memory PostgreSQL; never connects to configured databases.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const { PGlite } = await import(pathToFileURL(resolve(process.argv[2])))
const db = new PGlite()
try {
  await db.exec(`CREATE TABLE public.api_keys (id integer PRIMARY KEY);
    CREATE TABLE public.api_key_allowed_models (api_key_id integer, offering_id integer);
    INSERT INTO public.api_keys (id) VALUES (1), (2);
    INSERT INTO public.api_key_allowed_models VALUES (1, 10);`)
  const migration = await readFile(new URL('../migrations/000071_api_key_model_access_mode.sql', import.meta.url), 'utf8')
  await db.transaction(tx => tx.exec(migration))
  const { rows } = await db.query('SELECT id, model_access_mode FROM public.api_keys ORDER BY id')
  assert.deepEqual(rows, [{ id: 1, model_access_mode: 'allowlist' }, { id: 2, model_access_mode: 'allowlist' }])
  assert.deepEqual((await db.query('SELECT * FROM public.api_key_allowed_models')).rows, [{ api_key_id: 1, offering_id: 10 }])
  const { rows: inserted } = await db.query("INSERT INTO public.api_keys (id, model_access_mode) VALUES (3, 'all') RETURNING model_access_mode")
  assert.deepEqual(inserted, [{ model_access_mode: 'all' }])
  await assert.rejects(db.query("UPDATE public.api_keys SET model_access_mode='invalid'"), { code: '23514' })
  await assert.rejects(db.query('UPDATE public.api_keys SET model_access_mode=NULL'), { code: '23502' })
  process.stdout.write('API Key migration preserves old grants and rejects invalid access modes\n')
} finally {
  await db.close()
}
