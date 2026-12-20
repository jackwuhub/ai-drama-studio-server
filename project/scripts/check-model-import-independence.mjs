// Run against a fresh, in-memory PGlite database. No DATABASE_URL is read.
// Usage: PGLITE_MODULE=/absolute/path/to/pglite/dist/index.js node scripts/check-model-import-independence.mjs
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { pathToFileURL } from 'node:url'
import { spawn } from 'node:child_process'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const modulePath = process.env.PGLITE_MODULE
const { PGlite } = await import(modulePath ? pathToFileURL(modulePath).href : '@electric-sql/pglite')
const db = new PGlite()
const migrations = new URL('../migrations/', import.meta.url)
const [operator, snapshot, offering, price, activation, nextPrice, nextActivation] = Array.from({ length: 7 }, (_, i) =>
  `95000000-0000-4000-8000-${String(i + 1).padStart(12, '0')}`)
const spec = '{"model_name":"raw","model_type":"image","quota_type":1,"model_price":0.25,"supported_endpoint_types":["image-generation"],"enable_groups":["g"],"group_ratios":{"g":1}}'
const scope = 'channel:isolated-import-check'
const platformID = 'mdl-' + createHash('sha256').update(`aicost\0${scope}\0raw`).digest('hex').slice(0,32)
const source = `jsonb_build_object('provider','aicost','snapshot_id','${snapshot}','catalog_version','isolated',
  'model_id','raw','group','g','price_multiplier','1','upstream_spec','${spec}'::jsonb,
  'aicost_billing','{"markup_percent":"0","group":"g","quota_per_usd":500000,"points_per_usd":"4"}'::jsonb)`
const addActivation = (id, priceId) => db.exec(`INSERT INTO model_activation_contracts
  (id,offering_id,price_version_id,source_snapshot_id,credential_scope,upstream_model_id,endpoint_type,
   constraints_json,public_parameters,public_price_rule,max_points,activated_by)
  VALUES ('${id}','${offering}','${priceId}','${snapshot}','${scope}','raw','image_generation',
    '{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{"size":{"values":["1024x1024"]}}}}',
    '{"size":"1024x1024"}','fixture',2,'${operator}');
  UPDATE model_offerings SET status='published',published_at=clock_timestamp() WHERE id='${offering}';`)
const verifyActivation = async (id, priceId) => {
  const { rows } = await db.query(`SELECT public_model_id,current_model_activation_id(id,upstream_snapshot_id,
    upstream_model_id,published_at,clock_timestamp())::text AS activation_id FROM model_offerings WHERE id=$1`, [offering])
  assert.deepEqual(rows, [{ public_model_id: platformID, activation_id: id }])
  const prices = await db.query('SELECT verified_channel_scope FROM price_versions WHERE id=$1', [priceId])
  assert.equal(prices.rows[0].verified_channel_scope, scope)
}

const runHTTP = async (testName) => {
  const { PGLiteSocketServer } = await import(pathToFileURL(process.env.PGLITE_SOCKET_MODULE).href)
  const socketDir = mkdtempSync(join(tmpdir(), 'model-import-'))
  const server = new PGLiteSocketServer({ db, path: join(socketDir, '.s.PGSQL.5432') })
  try {
    await server.start()
    const child = spawn(process.env.GO_BINARY || 'go', ['test', './internal/httpapi', '-run', `^${testName}$`, '-count=1', '-v'], {
      cwd: new URL('../', import.meta.url), stdio: 'inherit', env: { ...process.env, MODEL_IMPORT_TEST_SOCKET_DIR: socketDir },
    })
    const code = await new Promise((resolve, reject) => { child.once('error', reject); child.once('close', resolve) })
    assert.equal(code, 0)
  } finally {
    try {
      await server.stop()
      // The socket bridge shares a single embedded session across clients.
      await db.exec('DEALLOCATE ALL;')
    } finally {
      rmSync(socketDir, { recursive: true })
    }
  }
}

try {
  // This fixture exercises the pre-cutover writer and immutable activations.
  // check-model-current-configuration.mjs exercises the new writer separately.
  const files = readdirSync(migrations).filter(name => /^\d+_.+\.sql$/.test(name) && Number(name.split('_')[0]) < 66).sort()
  for (const file of files.filter(name => Number(name.split('_')[0]) < 58)) {
    await db.exec(`BEGIN;\n${readFileSync(new URL(file, migrations), 'utf8')}\nCOMMIT;`)
  }
  await db.exec(`INSERT INTO operators(id,account,account_normalized,password_hash) VALUES ('${operator}','catalogcheck','catalogcheck','offline');
    INSERT INTO upstream_catalog_snapshots(id,source_scope,catalog_version,payload,payload_sha256,fetch_status)
    VALUES ('${snapshot}','${scope}','isolated','{"data":{"models":[${spec}]}}',repeat('0',64),'succeeded');
    INSERT INTO model_offerings(id,upstream_snapshot_id,public_model_id,upstream_model_id,display_name,capability,created_by,updated_by)
    VALUES ('${offering}','${snapshot}','preserved-public-id','raw','Offline model','image_generation','${operator}','${operator}');
    INSERT INTO price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
    VALUES ('${price}','${offering}',1,'request','{"unit":"request","per_request":"1"}',${source},'points',clock_timestamp(),'${operator}');`)
  await addActivation(activation, price)
  // A pre-existing saved template and its dependent attempt must be re-keyed
  // together while preserving the template version and receipt identity.
  const draft = '95000000-0000-4000-8000-000000000020'
  const draftID = 'mdl-' + createHash('sha256').update('aicost\0primary-token\0legacy-fixture').digest('hex').slice(0,32)
  await db.exec(`INSERT INTO model_offerings(id,public_model_id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
    VALUES ('${draft}','old-fixture','legacy-fixture','Legacy fixture','text','primary-token','${operator}','${operator}');
    INSERT INTO model_capability_template_versions(model_id,version,specification,created_by,offering_id)
    VALUES ('old-fixture',1,'{"schema_version":1,"model_id":"old-fixture","capabilities":[{"id":"text_chat","adapter":"openai_chat"}]}','${operator}','${draft}');`)
  await db.exec(`INSERT INTO model_execution_probe_attempts(receipt_id,model_id,template_version,endpoint_type,wire_protocol,credential_scope,mapping_json,parameters_json,operator_id,status)
    VALUES ('rekey-probe','old-fixture',1,'chat','openai_chat','primary-token','{"mode":"text_chat"}','{}','${operator}','pending');
    UPDATE model_execution_probe_attempts SET status='passed' WHERE receipt_id='rekey-probe';`)
  for (const file of files.filter(name => Number(name.split('_')[0]) >= 58)) {
    await db.exec(`BEGIN;\n${readFileSync(new URL(file, migrations), 'utf8')}\nCOMMIT;`)
  }
  const savedDraft = await db.query(`SELECT o.public_model_id, o.upstream_model_id, t.version::int,
    t.specification->>'model_id' AS configured_model_id FROM model_offerings o
    JOIN model_capability_template_versions t ON t.offering_id=o.id WHERE o.id=$1`, [draft])
  assert.deepEqual(savedDraft.rows, [{ public_model_id: draftID, upstream_model_id: 'legacy-fixture', version: 1, configured_model_id: draftID }])
  const probe = await db.query(`SELECT model_id, template_version::int, status FROM model_execution_probe_attempts WHERE receipt_id='rekey-probe'`)
  assert.deepEqual(probe.rows, [{ model_id: draftID, template_version: 1, status: 'passed' }])
  await db.exec(`INSERT INTO aicost_catalog_changes(snapshot_id,model_id,kind,fields)
    VALUES ('${snapshot}','raw','changed','[]');`)
  if (process.env.PGLITE_SOCKET_MODULE) {
    const applied = files.map(name => Number(name.split('_')[0]))
    await db.exec(`INSERT INTO schema_migrations(version,name,checksum)
      SELECT v,'fixture-'||v,repeat('0',64) FROM unnest(ARRAY[${applied.join(',')}]) v ON CONFLICT(version) DO NOTHING;
      CREATE TABLE model_import_test_marker(id integer);`)
    await runHTTP('TestModelDirectorySelectionHTTP')
  }
  // Drop only inside this freshly created DB. Explicit RESTRICT checks that
  // no production schema object is removed implicitly or left with a dead FK.
  await db.exec('DROP TABLE public.upstream_catalog_snapshots, public.model_import_defaults RESTRICT;')
  await verifyActivation(activation, price)
  const repository = readFileSync(new URL('../internal/models/connectivity_repository.go', import.meta.url), 'utf8')
  const projection = repository.match(/const activationPriceProjection = `([^`]+)`/)?.[1]
  assert.ok(projection)
  const ready = await db.query(`SELECT (${projection}) AS ready FROM model_offerings o
    JOIN model_source_receipts s ON s.id=o.upstream_snapshot_id JOIN price_versions p ON p.offering_id=o.id`, [new Date()])
  assert.equal(ready.rows[0].ready, true)
  await db.exec(`UPDATE model_offerings SET status='unpublished' WHERE id='${offering}';
    UPDATE price_versions SET retired_at=GREATEST(clock_timestamp()+interval '10 milliseconds',effective_at+interval '1 microsecond') WHERE id='${price}';`)
  const reprice = (sourceExpression) => db.exec(`INSERT INTO price_versions
    (id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
    SELECT '${nextPrice}',offering_id,2,billing_unit,'{"unit":"request","per_request":"1.2"}',
      ${sourceExpression},currency_or_unit,retired_at,created_by
    FROM price_versions WHERE id='${price}'; SELECT pg_sleep(0.02);`)
  // Different provenance would need a new import, which is unavailable here.
  await assert.rejects(() => reprice(`jsonb_set(upstream_reference,'{model_id}','"other-model"')`), { code: '42P01' })
  await reprice(`jsonb_set(upstream_reference,'{aicost_billing,markup_percent}','"20"')`)
  await addActivation(nextActivation, nextPrice)
  await verifyActivation(nextActivation, nextPrice)
  const history = await db.query(`SELECT p.pricing_rule->>'per_request' AS price FROM model_activation_contracts a
    JOIN price_versions p ON p.id=a.price_version_id WHERE a.id=$1`, [activation])
  assert.equal(history.rows[0].price, '1')
  const receipt = await db.query(`SELECT prices::int, activations::int, catalog_changes::int
    FROM model_catalog_retention_inventory WHERE snapshot_id=$1`, [snapshot])
  assert.deepEqual(receipt.rows, [{ prices: 2, activations: 2, catalog_changes: 1 }])
  if (process.env.PGLITE_SOCKET_MODULE) {
    await db.exec(`INSERT INTO users(id,account,account_normalized,password_hash) VALUES ('95000000-0000-4000-8000-000000000008','offlineuser','offlineuser','offline');
      INSERT INTO wallets(user_id,available_points) VALUES ('95000000-0000-4000-8000-000000000008',100);
      INSERT INTO activation_codes(id,code_hash,code_prefix,duration_option,status,created_by)
        VALUES ('95000000-0000-4000-8000-000000000010',decode('12','hex'),'test','1d','redeemed','${operator}');
      INSERT INTO activation_redemptions(id,activation_code_id,user_id,queue_position,effective_at,expires_at)
        VALUES ('95000000-0000-4000-8000-000000000011','95000000-0000-4000-8000-000000000010','95000000-0000-4000-8000-000000000008',1,clock_timestamp(),clock_timestamp()+interval '1 day');
      INSERT INTO user_activation_entitlements(user_id,continuous_expires_at,last_redemption_id)
        SELECT user_id,expires_at,id FROM activation_redemptions WHERE id='95000000-0000-4000-8000-000000000011';
    `)
    await runHTTP('TestImportFreeModelHTTP')
  }
  console.log('PASS: import tables removed with RESTRICT; active model, same-source repricing and historical records preserved')
} finally {
  await db.close()
}
