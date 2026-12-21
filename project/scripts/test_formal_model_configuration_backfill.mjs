// Integration test using only a fresh in-memory PostgreSQL (PGlite) instance.
// Run from project: node scripts/test_formal_model_configuration_backfill.mjs \
//   .cache/current-model-pg-check/node_modules/@electric-sql/pglite/dist/index.js
import assert from 'node:assert/strict'
import { readdir, readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const { PGlite } = await import(pathToFileURL(resolve(process.argv[2])))
const db = new PGlite()
const migrations = new URL('../migrations/', import.meta.url)
const version = name => Number(name.split('_')[0])
const files = (await readdir(migrations)).filter(name => /^\d+_.+\.sql$/.test(name)).sort()
const operator = uuid(1)
const source = uuid(2)
const scope = 'primary-token'
const past = '2020-01-01T00:00:00Z'
const priceRule = { unit: 'request', per_request: '1' }
const directConstraints = { platform_media_config_version: 1, result_hosts: ['aicost.me'],
  quote_contract: { fixed_maximum: 1, platform_maximum: 1, parameters: { n: { minimum: 1, maximum: 1 } } } }
const directParameters = { n: 1 }
const directPublicPrice = 'one point per request'

function uuid(n) {
  return `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`
}

function fixture(n, name) {
  return { id: uuid(10 + n), model: `mdl-${n.toString(16).padStart(32, '0')}`, upstream: name,
    spec: { model_name: name, model_type: 'image', quota_type: 1, model_price: 1,
      enable_groups: ['fixture'], group_ratios: { fixture: 1 }, supported_endpoint_types: ['image-generation'] },
    price: uuid(100 + n), capability: uuid(200 + n), test: uuid(300 + n), review: uuid(400 + n) }
}

async function apply(file) {
  const sql = await readFile(new URL(file, migrations), 'utf8')
  await db.transaction(tx => tx.exec(sql))
}

async function offering(f, { status = 'draft', publishedAt = null, listedAt = null } = {}) {
  await db.query(`INSERT INTO public.model_offerings
    (id,public_model_id,upstream_model_id,display_name,capability,status,created_by,updated_by,upstream_snapshot_id,channel_scope,published_at,listed_at)
    VALUES ($1,$2,$3,$3,'image_generation',$4,$5,$5,$6,$7,$8,$9)`,
  [f.id, f.model, f.upstream, status, operator, source, scope, publishedAt, listedAt])
}

async function template(f, version, linked) {
  const specification = { schema_version: 1, model_id: f.model, capabilities: [], description: `saved editor row ${version}` }
  await db.query(`INSERT INTO public.model_capability_template_versions
    (model_id,version,specification,created_by,offering_id) VALUES ($1,$2,$3,$4,$5)`,
  [f.model, version, specification, operator, linked ? f.id : null])
  return specification
}

async function price(f) {
  const reference = { provider: 'aicost', snapshot_id: source, model_id: f.upstream, upstream_spec: f.spec }
  await db.query(`INSERT INTO public.price_versions
    (id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
    VALUES ($1,$2,1,'request',$3,$4,'point',$5,$6)`, [f.price, f.id, priceRule, reference, past, operator])
  return reference
}

async function reviewedPublication(f, identity = f.model, publish = true) {
  await db.query(`INSERT INTO public.model_capabilities
    (id,offering_id,endpoint_type,request_schema,response_schema,constraints_json,test_status,tested_at,updated_by)
    VALUES ($1,$2,'image_generation','{}','{}','{}','passed',$3,$4)`, [f.capability, f.id, past, operator])
  await db.query(`INSERT INTO public.model_tests
    (id,offering_id,endpoint_type,test_status,upstream_request_id,evidence,tested_by,tested_at)
    VALUES ($1,$2,'image_generation','passed','fixture-request',$3,$4,$5)`,
  [f.test, f.id, { credential_scope: scope, upstream_model_id: f.upstream, usage_reconciled: true, result_verified: true }, operator, past])
  await db.query(`INSERT INTO public.model_publication_reviews
    (id,offering_id,decision,source_snapshot_id,source_reviewed,public_copy_reviewed,upstream_visible,
     credential_scope,upstream_model_id,reviewed_display_name,reviewed_public_model_id,reviewed_capability,reviewed_endpoint_type,
     capability_id,adapter_reviewed,contract_passed,reviewed_public_parameters,reviewed_request_schema,reviewed_response_schema,
     reviewed_constraints,test_id,test_credential_scope,test_upstream_model_id,usage_reconciled,result_verified,price_version_id,
     reviewed_billing_unit,public_price_rule,reviewed_pricing_rule,max_points,conversion_verified,upper_bound_verified,
     price_public_copy_reviewed,evidence_summary,reviewed_by)
    VALUES ($1,$2,'approved',$3,true,true,true,$4,$5,$5,$6,'image_generation','image_generation',
     $7,true,true,'{"size":{"enum":["1024x1024"]}}','{}','{}','{}',$8,$4,$5,true,true,$9,
     'request','{"rule":"one point per request"}',$10,1,true,true,true,'reviewed fixture',$11)`,
   [f.review, f.id, source, scope, f.upstream, identity, f.capability, f.test, f.price, priceRule, operator])
   if (publish) await db.query(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, [f.id])
}

async function directPublication(f, { withdrawn = false, newerEdit = false } = {}) {
  await offering(f)
  const reference = await price(f)
  const liveSpec = await template(f, 1, true)
  await db.query(`INSERT INTO public.model_activation_contracts
    (id,offering_id,price_version_id,source_snapshot_id,credential_scope,upstream_model_id,endpoint_type,
    constraints_json,public_parameters,public_price_rule,max_points,activated_by)
    VALUES (gen_random_uuid(),$1,$2,$3,$4,$5,'image_generation',$6,$7,$8,1,$9)`,
  [f.id, f.price, source, scope, f.upstream, directConstraints, directParameters, directPublicPrice, operator])
  await db.query(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, [f.id])
  if (withdrawn) await db.query(`UPDATE public.model_offerings SET status='unpublished' WHERE id=$1`, [f.id])
  const latestSpec = newerEdit ? await template(f, 2, true) : liveSpec
  return { reference, liveSpec, latestSpec }
}

async function historicalEvidence() {
  const tables = ['model_capability_template_versions', 'price_versions', 'model_publication_reviews',
    'model_tests', 'model_capabilities', 'model_activation_contracts', 'model_public_call_names']
  return Promise.all(tables.map(async table => {
    const { rows } = await db.query(`SELECT to_jsonb(h) AS evidence FROM public.${table} h ORDER BY to_jsonb(h)::text`)
    return [table, rows]
  }))
}

try {
  await db.waitReady
  for (const file of files.filter(name => version(name) <= 69)) await apply(file)

  const linked = fixture(1, 'linked-editor')
  const unbound = fixture(2, 'unbound-editor')
  const withdrawn = fixture(3, 'previously-published')
  const listed = fixture(4, 'previously-listed')
  const retired = fixture(5, 'retired-editor')
  const catalog = fixture(6, 'catalog-only')
  const retiredCatalog = fixture(7, 'retired-catalog-only')
  const existing = fixture(8, 'already-current')
  const reviewed = fixture(9, 'legacy-reviewed')
  const staleReview = fixture(10, 'stale-review')
  const retiredHistory = fixture(11, 'retired-with-publication-history')
  const directLive = fixture(12, 'direct-serving-with-newer-editor-revision')
  const directWithdrawnEdited = fixture(13, 'direct-withdrawn-with-new-edit')
  const directWithdrawnMatching = fixture(14, 'direct-withdrawn-with-matching-edit')
  const fixtures = [linked, unbound, withdrawn, listed, retired, catalog, retiredCatalog, existing, reviewed, staleReview, retiredHistory,
    directLive, directWithdrawnEdited, directWithdrawnMatching]

  await db.query(`INSERT INTO public.operators(id,account,account_normalized,password_hash)
    VALUES ($1,'operator','operator','fixture')`, [operator])
  await db.query(`INSERT INTO public.upstream_catalog_snapshots(id,source_scope,payload,payload_sha256,fetch_status)
    VALUES ($1,$2,$3,repeat('0',64),'succeeded')`, [source, scope, { data: { models: fixtures.map(f => f.spec) } }])
  await offering(linked)
  await template(linked, 1, false)
  const linkedSpec = await template(linked, 2, true)
  const linkedReference = await price(linked)
  await offering(unbound)
  const unboundSpec = await template(unbound, 1, false)
  await offering(withdrawn, { status: 'unpublished', publishedAt: past })
  await offering(listed, { listedAt: past })
  await offering(retired, { status: 'retired' })
  await template(retired, 1, true)
  await offering(retiredHistory, { status: 'retired', publishedAt: past })
  await offering(catalog)
  await price(catalog)
  await offering(retiredCatalog, { status: 'retired' })
  await price(retiredCatalog)
  await offering(existing)
  await template(existing, 1, true)
  await db.query(`INSERT INTO public.model_current_configurations(offering_id,revision,specification,updated_by)
    VALUES ($1,7,'{"keep":"already current"}',$2)`, [existing.id, operator])
  await offering(reviewed)
  const reviewedReference = await price(reviewed)
  const reviewedSpec = await template(reviewed, 1, true)
  await offering(staleReview)
  const staleReference = await price(staleReview)
  // Review-only publications predate the separate activation-only gate. Leave
  // the approval gate enabled so this fixture must satisfy real legacy evidence.
  await db.exec(`ALTER TABLE public.model_offerings DISABLE TRIGGER model_offerings_connectivity_gate`)
  await reviewedPublication(reviewed)
  await reviewedPublication(staleReview)
  await db.exec(`ALTER TABLE public.model_offerings ENABLE TRIGGER model_offerings_connectivity_gate`)
  await db.query(`INSERT INTO public.model_tests(id,offering_id,endpoint_type,test_status,tested_by)
    VALUES ($1,$2,'image_generation','failed',$3)`, [uuid(399), staleReview.id, operator])
  const recheckReview = f => db.query(`UPDATE public.model_offerings SET display_name=display_name WHERE id=$1`, [f.id])
  await recheckReview(reviewed)
  await assert.rejects(recheckReview(staleReview), /matching approved review and current evidence/)
  const active = await directPublication(directLive, { newerEdit: true })
  const edited = await directPublication(directWithdrawnEdited, { withdrawn: true, newerEdit: true })
  const matching = await directPublication(directWithdrawnMatching, { withdrawn: true })

  const { rows: before } = await db.query(`SELECT o.id,o.status,o.published_at::text,o.listed_at::text,
      to_jsonb(c) AS configuration
    FROM public.model_offerings o LEFT JOIN public.model_current_configurations c ON c.offering_id=o.id`)
  const baseline = Object.fromEntries(before.map(row => [row.id, row]))
  assert.equal(before.length, fixtures.length)
  assert.deepEqual(before.filter(row => row.configuration !== null).map(row => row.id), [existing.id])
  for (const f of [reviewed, staleReview]) assert.equal(baseline[f.id].status, 'published')
  const history = await historicalEvidence()
  assert.equal(history.find(([table]) => table === 'model_publication_reviews')[1].length, 2)

  const migration = files.find(name => version(name) === 70)
  assert.ok(migration, 'expected migration 70')
  await apply(migration)

  const { rows: after } = await db.query(`SELECT o.id,o.status,o.published_at::text,o.listed_at::text,
      to_jsonb(c) AS configuration
    FROM public.model_offerings o LEFT JOIN public.model_current_configurations c ON c.offering_id=o.id`)
  const result = Object.fromEntries(after.map(row => [row.id, row]))
  assert.equal(after.length, fixtures.length, 'retain every offering')
  assert.deepEqual(await historicalEvidence(), history, 'legacy records and aliases must not be rewritten')
  assert.deepEqual(result[existing.id], baseline[existing.id], 'keep existing current revision/token and data')

  for (const f of [catalog, retiredCatalog, retired, retiredHistory]) {
    assert.deepEqual(result[f.id], baseline[f.id], `${f.upstream}: seed price is not formal configuration`)
  }
  const normalizeStatus = [listed, reviewed, staleReview]
  const preserveProjection = [directLive, directWithdrawnMatching]
  for (const f of fixtures.filter(f => ![catalog, retiredCatalog, retired, retiredHistory, existing].includes(f))) {
    const row = result[f.id]
    const current = row.configuration
    assert.ok(current, `${f.upstream}: expected a current configuration`)
    assert.equal(current.revision, 1, `${f.upstream}: first mutable revision`)
    assert.ok(current.config_token, `${f.upstream}: needs an optimistic concurrency token`)
    assert.equal(row.published_at, baseline[f.id].published_at, `${f.upstream}: preserve publication history`)
    assert.equal(row.listed_at, null, `${f.upstream}: no obsolete display-only listing`)
    const wantsProjection = preserveProjection.includes(f)
    const projection = { endpoint_type: 'image_generation', execution_constraints: directConstraints,
      public_parameters: directParameters, public_price_rule: directPublicPrice, max_points: 1 }
    for (const [field, value] of Object.entries(projection)) {
      assert.deepEqual(current[field], wantsProjection ? value : null, `${f.upstream}: serving projection (${field})`)
    }
    const expectedStatus = normalizeStatus.includes(f) ? 'unpublished' : baseline[f.id].status
    assert.equal(row.status, expectedStatus, `${f.upstream}: lifecycle state`)
  }
  for (const [f, specification] of [[linked, linkedSpec], [unbound, unboundSpec], [reviewed, reviewedSpec],
    [directLive, active.liveSpec], [directWithdrawnEdited, edited.latestSpec], [directWithdrawnMatching, matching.liveSpec]]) {
    assert.deepEqual(result[f.id].configuration.specification, specification, `${f.upstream}: preserve the correct editor or live revision`)
  }
  for (const [f, reference] of [[linked, linkedReference], [reviewed, reviewedReference], [staleReview, staleReference],
    [directLive, active.reference], [directWithdrawnEdited, edited.reference], [directWithdrawnMatching, matching.reference]]) {
    const { billing_unit, pricing_rule, upstream_reference, verified_channel_scope } = result[f.id].configuration
    assert.deepEqual({ billing_unit, pricing_rule, upstream_reference, verified_channel_scope }, {
      billing_unit: 'request', pricing_rule: priceRule, upstream_reference: reference, verified_channel_scope: scope,
    }, `${f.upstream}: keep the exact saved price provenance`)
  }
  const republish = f => db.query(`UPDATE public.model_offerings SET status='published' WHERE id=$1`, [f.id])
  await assert.rejects(republish(reviewed),
    /published model requires matching saved configuration/, 'a downlisted review cannot republish without a serving configuration')
  await assert.rejects(republish(directWithdrawnEdited),
    /published model requires matching saved configuration/, 'an edited model cannot republish with a superseded activation')
  await republish(directWithdrawnMatching)
  const reviewIdentityMigration = files.find(name => version(name) === 87)
  if (reviewIdentityMigration) {
    // Exercise the real legacy review gate without the unrelated direct
    // activation gate, on fresh unpublished records that have no current config.
    await apply(reviewIdentityMigration)
    await db.exec(`ALTER TABLE public.model_offerings DISABLE TRIGGER model_offerings_connectivity_gate`)
    for (const [index, identity] of [[15, 'self'], [16, 'other'], [17, 'legacy']]) {
      const f = fixture(index, linked.upstream)
      await offering(f, { status: 'unpublished' })
      await price(f)
      await reviewedPublication(f, identity === 'self' ? f.id : identity === 'other' ? linked.id : f.model, false)
      const publish = () => db.query(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, [f.id])
      if (identity === 'other') await assert.rejects(publish(), /matching approved review and current evidence/)
      else await publish()
    }
  }
  console.log('Formal model configuration backfill and preserved legacy evidence passed on isolated PostgreSQL.')
} finally {
  await db.close()
}
