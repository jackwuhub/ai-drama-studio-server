// Run against a disposable embedded PostgreSQL: supply the path to PGlite's
// package entry (the project does not add an application dependency on it).
import assert from 'node:assert/strict'
import { readdir, readFile } from 'node:fs/promises'
import { pathToFileURL } from 'node:url'
import { resolve } from 'node:path'

const { PGlite } = await import(pathToFileURL(resolve(process.argv[2])))
const db = new PGlite()
try {
  await db.waitReady
  const dir = new URL('../migrations/', import.meta.url)
  for (const name of (await readdir(dir)).filter(name => name.endsWith('.sql')).sort()) {
    const sql = await readFile(new URL(name, dir), 'utf8')
    await db.transaction(tx => tx.exec(sql))
  }
  const [operator, owner, source, offering, quote, job, call] = Array.from({ length: 7 }, (_, i) => `00000000-0000-4000-8000-${String(i + 1).padStart(12, '0')}`)
  const model = `mdl-${'1'.repeat(32)}`
  const rule = { unit: 'request', per_request: '1' }
  const lookup = { snapshot_id: source, model_id: 'upstream-example', upstream_spec: { model_name: 'upstream-example' } }
  await db.query(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'operator','operator','fixture')`, [operator])
  await db.query(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'owner','owner','fixture')`, [owner])
  await db.query(`INSERT INTO public.model_source_receipts(id,source_scope,fetch_status,fetched_at) VALUES ($1,'primary-token','succeeded',clock_timestamp())`, [source])
  await db.query(`INSERT INTO public.model_offerings(id,public_model_id,upstream_model_id,display_name,capability,created_by,updated_by,upstream_snapshot_id,channel_scope)
       VALUES ($1,$2,'upstream-example','Fixture','image_generation',$3,$3,$4,'primary-token')`, [offering, model, operator, source])
  await assert.rejects(db.query(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, [offering]))
  const { rows: [{ config_token: token }] } = await db.query(`INSERT INTO public.model_current_configurations
       (offering_id,billing_unit,pricing_rule,upstream_reference,endpoint_type,execution_constraints,public_parameters,public_price_rule,max_points,updated_by)
       VALUES ($1,'request',$2,$3,'image_generation','{}','{}','one',100,$4) RETURNING config_token`, [offering, rule, lookup, operator])
  const publish = () => db.query(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, [offering])
  await publish()
  const usage = { requests: 1, images: 0, seconds: 0, uncached_input: 0, output: 0, cache_read: 0, cache_write: 0 }
  const fingerprint = 'a'.repeat(64)
  const snapshot = { config_token: token, pricing_rule: rule, parameters_fingerprint: fingerprint, expected_usage: usage, maximum_usage: usage }
  const createQuote = snap => db.query(`INSERT INTO public.quotes
       (id,user_id,offering_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,model_quote_snapshot)
       VALUES ($1,$2,$3,'{}',1,1,clock_timestamp()+interval '5 minutes',true,$4)`, [quote, owner, offering, snap])
  await assert.rejects(createQuote({ ...snapshot, pricing_rule: { ...rule, per_request: '2' } }), /matching bounded configuration/)
  await createQuote(snapshot)
  await db.query(`UPDATE public.quotes SET consumed_at=clock_timestamp() WHERE id=$1`, [quote])
  const billing = { config_token: token, billing_unit: 'request', pricing_rule: rule, upstream_reference: lookup, max_points: 100 }
  await db.query(`INSERT INTO public.generation_jobs
    (id,user_id,quote_id,offering_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,model_billing_snapshot)
    VALUES ($1,$2,$3,$4,'image_generation','submitting','fixture',$5,'{}',1,$6)`, [job, owner, quote, offering, fingerprint, billing])
  await db.query(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,credential_scope,upstream_model_id,status,request_fingerprint,dispatch_constraints,dispatch_pricing)
     VALUES ($1,$2,1,'primary-token','upstream-example','submitting',$3,'{}',$4)`, [call, job, fingerprint, lookup.upstream_spec])
  await assert.rejects(db.query(`UPDATE public.quotes SET model_quote_snapshot='{}' WHERE id=$1`, [quote]), /immutable/)
  await assert.rejects(db.query(`UPDATE public.generation_jobs SET model_billing_snapshot='{}' WHERE id=$1`, [job]), /immutable/)
  await assert.rejects(db.query(`UPDATE public.upstream_calls SET dispatch_constraints='{"rewritten":true}' WHERE id=$1`, [call]), /immutable/)
  await db.query(`UPDATE public.model_current_configurations SET config_token=gen_random_uuid(),revision=revision+1,pricing_rule=$2 WHERE offering_id=$1`, [offering, { ...rule, per_request: '2' }])
  await db.query(`UPDATE public.model_offerings SET status='unpublished' WHERE id=$1`, [offering])
  await publish()
  const { rows: [result] } = await db.query(`SELECT j.model_billing_snapshot->'pricing_rule' price,
     (SELECT count(*)::int FROM public.model_current_configurations) configs,
     (SELECT count(*)::int FROM public.price_versions) historical_prices,
     (SELECT count(*)::int FROM public.model_activation_contracts) historical_contracts
     FROM public.generation_jobs j WHERE j.id=$1`, [job])
  assert.deepEqual(result, { price: rule, configs: 1, historical_prices: 0, historical_contracts: 0 })
  console.log('Single model configuration and immutable quote/job/dispatch snapshots passed on isolated PostgreSQL.')
} finally {
  await db.close()
}
