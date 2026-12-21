// Isolated, in-memory PostgreSQL with the repository migration chain. This
// script does not open a network database or honor any database URL.
import assert from 'node:assert/strict'
import { readdir, readFile } from 'node:fs/promises'
import { pathToFileURL } from 'node:url'

const path = process.env.PGLITE_MODULE
const { PGlite } = await import(path ? pathToFileURL(path).href : '@electric-sql/pglite')
const db = new PGlite()
const root = new URL('../', import.meta.url)
const migrationRoot = new URL('migrations/', root)
const files = (await readdir(migrationRoot)).filter(name => /^\d+_.+\.sql$/.test(name)).sort()
const id = n => `97600000-0000-4000-8000-${String(n).padStart(12, '0')}`
const [operator, user, offering, sourceID, firstJob, otherJob, call, live, receipt, archivedOnlyOffering, onlyJob] = Array.from({ length: 11 }, (_, i) => id(i + 1))
const scope = 'channel:archive-fixture'
const native = 'archive-fixture'
const source = { provider: 'aicost', snapshot_id: sourceID, model_id: native, group: 'archive-group', price_multiplier: '1',
  upstream_spec: { model_name: native, icon: 'openai' }, aicost_billing: { group: 'archive-group', points_per_usd: '3' } }
const rule = { unit: 'request', per_request: '4.123456' }
const doc = { config_token: receipt, max_points: 5, billing_unit: 'request', pricing_rule: rule, upstream_reference: source }
const snapshot = async job => (await db.query(`SELECT to_jsonb(j)-'price_version_id' AS evidence,price_version_id
  FROM public.generation_jobs j WHERE j.id=$1`, [job])).rows[0]
const asset = file => readFile(new URL(file, root), 'utf8')
const runMigration = async file => db.exec(`BEGIN;\n${await readFile(new URL(file, migrationRoot), 'utf8')}\nCOMMIT;`)

try {
  for (const file of files.filter(name => Number(name.split('_')[0]) < 90)) await runMigration(file)
  await db.query(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'archiveoperator','archiveoperator','test')`, [operator])
  await db.query(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'archivebuyer','archivebuyer','test')`, [user])
  await db.query(`INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at)
    VALUES ($1,$2,'fixture','succeeded',clock_timestamp())`, [sourceID, scope])
  await db.query(`INSERT INTO public.model_offerings(id,upstream_snapshot_id,upstream_model_id,
    display_name,capability,created_by,updated_by,channel_scope,status)
    VALUES ($1,$2,$3,'Fixture','image_generation',$4,$4,$5,'unpublished'),
           ($6,$2,'archive-only','Archive only','image_generation',$4,$4,$5,'unpublished')`,
  [offering, sourceID, native, operator, scope, archivedOnlyOffering])
  const insertHistorical = (job, offeringID, input) => db.query(`INSERT INTO public.generation_jobs
    (id,user_id,offering_id,model_billing_snapshot,capability,status,idempotency_key,request_fingerprint,
     validated_parameters,quoted_points,created_at,upstream_request_id,due_points)
    VALUES ($1::uuid,$2,$3,$4,'image_generation','settlement_pending',$1::uuid::text,repeat('0',64),
       '{}',4,clock_timestamp()-interval '20 minutes','fixture-request',4)`, [job, user, offeringID, input])
  // Simulate rows from a prior version, including one malformed row. The
  // very old fixture is not a freshly admissible request under today's config.
  await db.exec('ALTER TABLE public.generation_jobs DISABLE TRIGGER generation_jobs_current_model_evidence;')
  await insertHistorical(firstJob, offering, doc)
  await insertHistorical(otherJob, offering, { ...doc, pricing_rule: { unit: 'request', per_request: '1e2' } })
  await insertHistorical(onlyJob, archivedOnlyOffering, doc)
  await db.exec('ALTER TABLE public.generation_jobs ENABLE TRIGGER generation_jobs_current_model_evidence;')
  await db.exec('ALTER TABLE public.upstream_calls DISABLE TRIGGER upstream_calls_current_model_evidence;')
  await db.query(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,credential_scope,upstream_model_id,status,
    request_fingerprint,dispatch_constraints,dispatch_pricing,upstream_request_id,consume_raw,refund_raw,reconciliation_status)
    VALUES ($1,$2,1,$3,$4,'succeeded',repeat('0',64),'{"aicost_billing":{"group":"archive-group"}}',$5,'fixture-request',2,0,'matched')`,
  [call, firstJob, scope, native, source.upstream_spec])
  await db.exec('ALTER TABLE public.upstream_calls ENABLE TRIGGER upstream_calls_current_model_evidence;')
  await db.query(`INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,
    currency_or_unit,effective_at,created_by) VALUES ($1,$2,1,'request','{"unit":"request","per_request":"8"}',
      '{"provider":"aicost","group":"live-group"}','points',clock_timestamp(),$3)`, [live, offering, operator])

  const selectors = await asset('internal/models/catalog_repository.go')
  const groupTemplate = selectors.match(/const fixedAICostGroupQuery = `([^`]+)` \+ manualCatalogVersion \+ `([^`]+)`/)
  assert.ok(groupTemplate)
  const groupSQL = groupTemplate[1] + 'operator-manual-aicost-v1' + groupTemplate[2]
  const candidateGo = await asset('internal/models/connectivity_repository.go')
  const latestJoin = candidateGo.match(/const latestOfferingPriceJoin = `([^`]+)`/)?.[1]
  assert.ok(latestJoin)
  const selectLatest = async target => (await db.query(`SELECT p.id AS id FROM public.model_offerings o ${latestJoin} WHERE o.id=$1`, [target])).rows[0].id
  const selectGroup = async model => (await db.query(groupSQL, [model, scope])).rows[0]?.group_name

  const dispatch = await asset('internal/generation/dispatch_repository.go')
  const settlement = await asset('internal/generation/postpay_settlement_repository.go')
  const parts = Object.fromEntries([...dispatch.matchAll(/^const (\w+) = (.+)$/gm)].map(([, name, value]) => [name, value]))
  const expand = value => [...value.matchAll(/`([^`]*)`|\b(\w+)\b/g)].map(([, text, name]) => {
    if (text !== undefined) return text
    assert.ok(parts[name], name)
    return expand(parts[name])
  }).join('')
  const settleSQL = expand(settlement.match(/QueryRow\(ctx, (`SELECT j\.status,c\.status,[\s\S]+?FOR UPDATE OF j,c`),/)[1])
  const settlementTerms = async () => (await db.query(settleSQL, [firstJob, user, call], { rowMode: 'array' })).rows[0]
  const beforeTerms = await settlementTerms()
  const before = await snapshot(firstJob)

  const migration = files.find(name => name.startsWith('000090_'))
  assert.ok(migration)
  await runMigration(migration)
  assert.equal((await snapshot(firstJob)).price_version_id, null, 'deploying schema must not start backfill')
  await db.exec(`CREATE ROLE archival_app_fixture;
    GRANT SELECT ON public.generation_jobs TO archival_app_fixture;
    GRANT UPDATE (price_version_id) ON public.generation_jobs TO archival_app_fixture;
    GRANT INSERT ON public.price_versions TO archival_app_fixture;
    SET ROLE archival_app_fixture;`)
  await assert.rejects(db.query('SELECT * FROM public.backfill_job_snapshot_price_versions(NULL,1)'), /permission denied/)
  await assert.rejects(db.query(`INSERT INTO public.price_versions(id,offering_id,billing_unit,pricing_rule,upstream_reference,currency_or_unit,snapshot_job_id)
    VALUES ($1,$2,'request',$3,$4,'points',$5)`, [id(13), offering, rule, source, firstJob]), /maintenance privileges/)
  await db.exec('RESET ROLE;')
  await assert.rejects(db.query('SELECT * FROM public.backfill_job_snapshot_price_versions(NULL,501)'), /batch size/)
  const backfill = async (cursor, compact = false) => (await db.query('SELECT * FROM public.backfill_job_snapshot_price_versions($1,1,$2)', [cursor, compact])).rows[0]
  assert.deepEqual(await backfill(null), { next_job_id: firstJob, examined: 1, linked: 1, compacted: 0 })
  assert.deepEqual(await backfill(firstJob, true), { next_job_id: otherJob, examined: 1, linked: 0, compacted: 0 })
  assert.deepEqual(await backfill(otherJob, true), { next_job_id: onlyJob, examined: 1, linked: 1, compacted: 1 })
  assert.deepEqual(await backfill(onlyJob), { next_job_id: null, examined: 0, linked: 0, compacted: 0 })
  assert.deepEqual(await backfill(null), { next_job_id: firstJob, examined: 1, linked: 0, compacted: 0 })
  const after = await snapshot(firstJob)
  const archived = after.price_version_id
  assert.ok(archived)
  assert.deepEqual(after.evidence, before.evidence)
  const { rows: [stored] } = await db.query(`SELECT snapshot_job_id,version_no,effective_at,retired_at,created_by,verified_channel_scope,
    billing_unit,pricing_rule,upstream_reference FROM public.price_versions WHERE id=$1`, [archived])
  assert.deepEqual(stored, { snapshot_job_id: firstJob, version_no: null, effective_at: null, retired_at: null, created_by: null,
    verified_channel_scope: null, billing_unit: 'request', pricing_rule: rule, upstream_reference: source })
  assert.deepEqual(await settlementTerms(), beforeTerms)
  assert.deepEqual(await backfill(null, true), { next_job_id: firstJob, examined: 1, linked: 0, compacted: 1 })
  const compacted = await snapshot(firstJob)
  assert.deepEqual(compacted.evidence.model_billing_snapshot, { config_token: receipt, max_points: 5 })
  assert.deepEqual({ ...compacted.evidence, model_billing_snapshot: { ...compacted.evidence.model_billing_snapshot,
    billing_unit: stored.billing_unit, pricing_rule: stored.pricing_rule, upstream_reference: stored.upstream_reference } }, before.evidence)
  assert.deepEqual(await settlementTerms(), beforeTerms)
  assert.deepEqual(await backfill(null, true), { next_job_id: firstJob, examined: 1, linked: 0, compacted: 0 })
  await db.query(`UPDATE public.generation_jobs SET status='succeeded',charged_points=4 WHERE id=$1`, [firstJob])
  assert.equal((await snapshot(firstJob)).evidence.status, 'succeeded', 'normal settlement status and amounts remain writable')
  assert.equal((await snapshot(otherJob)).price_version_id, null)
  assert.equal(await selectLatest(offering), live)
  assert.equal(await selectLatest(archivedOnlyOffering), null)
  assert.equal(await selectGroup(native), 'live-group')
  assert.equal(await selectGroup('archive-only'), undefined)
  await assert.rejects(db.query(`UPDATE public.price_versions SET version_no=2 WHERE id=$1`, [archived]), /immutable/)
  await assert.rejects(db.query(`UPDATE public.generation_jobs SET price_version_id=$1 WHERE id=$2`, [archived, otherJob]), /snapshot is immutable|cannot be attached/)
  await assert.rejects(db.query(`INSERT INTO public.quotes(id,user_id,offering_id,price_version_id,validated_parameters,quoted_points,max_points,expires_at)
    VALUES ($1,$2,$3,$4,'{}',1,1,clock_timestamp()+interval '1 minute')`, [id(12), user, offering, archived]), /cannot authorize admission or publication/)

  // A normal config save can still choose its existing active slot even with
  // an archive (retired_at NULL) on the same offering.
  await db.query(`INSERT INTO public.model_current_configurations(offering_id,updated_by,billing_unit,pricing_rule,upstream_reference)
    VALUES ($1,$2,'request','{"unit":"request","per_request":"8"}','{"provider":"aicost","group":"live-group"}')`, [offering, operator])
  assert.equal((await db.query(`SELECT price_version_id FROM public.model_current_configurations WHERE offering_id=$1`, [offering])).rows[0].price_version_id, live)
  assert.equal((await snapshot(firstJob)).price_version_id, archived)
  process.stdout.write('PASS: bounded job-only archive, unchanged settlement terms, no latest/group/current/quote selection\n')
} catch (error) {
  process.stderr.write(`${error.message}\n${error.detail ?? ''}\n${error.query ?? ''}\n`)
  process.exitCode = 1
} finally {
  await db.close()
}
