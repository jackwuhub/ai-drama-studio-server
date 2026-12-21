// Run in an isolated in-memory PostgreSQL instance. No database URL is read.
// PGLITE_MODULE may point to the installed PGlite ESM entrypoint.
import assert from 'node:assert/strict'
import { readFile, readdir } from 'node:fs/promises'
import { pathToFileURL } from 'node:url'

const modulePath = process.env.PGLITE_MODULE
const { PGlite } = await import(modulePath ? pathToFileURL(modulePath).href : '@electric-sql/pglite')
const db = new PGlite()
const migrations = new URL('../migrations/', import.meta.url)
const files = (await readdir(migrations)).filter(name => /^\d+_.+\.sql$/.test(name)).sort()
const apply = async file => db.exec(`BEGIN;\n${await readFile(new URL(file, migrations), 'utf8')}\nCOMMIT;`)
const id = i => `97500000-0000-4000-8000-${String(i).padStart(12, '0')}`
const [operator, buyer, offering, other, old, live, otherPrice, receipt, quote, job, missing, legacy, newJob, newQuote, newJobDual, futurePrice, backdatedJob] =
  Array.from({ length: 17 }, (_, i) => id(i + 1))
const call = id(18)
const scope = 'channel:price-version-fixture'
const upstream = 'fixture-price-version'
const unit = 'request'
const rule = n => JSON.stringify({ unit, per_request: String(n) })
const source = JSON.stringify({ snapshot_id: receipt, model_id: upstream, upstream_spec: { icon: 'fixture' },
  price_multiplier: '1', aicost_billing: { points_per_usd: '2' } })
const maximum = 9
const fingerprint = '0'.repeat(64)
const usage = { requests: 1, images: 0, seconds: 0, uncached_input: 0, output: 0, cache_read: 0, cache_write: 0 }

const savePrice = (priceID, offeringID, version, at, n, retired = null, created = at) => db.query(
  `INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,
     currency_or_unit,effective_at,retired_at,created_by,created_at) VALUES ($1,$2,$3,$4,$5,$6,'points',$7,$8,$9,$10)`,
  [priceID, offeringID, version, unit, rule(n), source, at, retired, operator, created],
)
const updateConfiguration = n => db.query(`UPDATE public.model_current_configurations
  SET pricing_rule=$1,config_token=gen_random_uuid(),revision=revision+1,updated_at=clock_timestamp() WHERE offering_id=$2`,
  [rule(n), offering])
const updateConfigurationPrice = (n, priceID) => db.query(`UPDATE public.model_current_configurations
  SET pricing_rule=$1,price_version_id=$2,config_token=gen_random_uuid(),revision=revision+1,updated_at=clock_timestamp()
  WHERE offering_id=$3`, [rule(n), priceID, offering])
const insertQuote = (quoteID, n, priceID = null, compact = false) => db.query(`INSERT INTO public.quotes
  (id,user_id,offering_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,model_quote_snapshot,price_version_id)
  SELECT $1,$2,offering_id,'{}',1,1,clock_timestamp()+interval '5 minutes',true,
    jsonb_build_object('config_token',config_token,'parameters_fingerprint',$4::text,'expected_usage',$5::jsonb,'maximum_usage',$5::jsonb)
    || CASE WHEN $8::boolean THEN '{}'::jsonb ELSE jsonb_build_object('pricing_rule',$3::jsonb) END,$7::uuid
  FROM public.model_current_configurations WHERE offering_id=$6`, [quoteID, buyer, rule(n), fingerprint, usage, offering, priceID, compact])
const insertJob = (jobID, at, priceID = null, snapshot = true, quoteID = null, compact = false, extra = {}) => db.query(`INSERT INTO public.generation_jobs
  (id,user_id,offering_id,quote_id,price_version_id,model_billing_snapshot,capability,status,
   idempotency_key,request_fingerprint,validated_parameters,quoted_points,created_at)
  SELECT $1::uuid,$2,offering_id,$3,$4,CASE WHEN $5::boolean THEN jsonb_build_object('config_token',config_token,'max_points',max_points)
    || CASE WHEN $9::boolean THEN '{}'::jsonb ELSE jsonb_build_object('billing_unit',billing_unit,'pricing_rule',pricing_rule,'upstream_reference',upstream_reference) END
    || $10::jsonb END,
    'image_generation','submitting',$1::uuid::text,$6,'{}',1,COALESCE($7,clock_timestamp())
  FROM public.model_current_configurations WHERE offering_id=$8`, [jobID, buyer, quoteID, priceID, snapshot, fingerprint, at, offering, compact, extra])
const jobRecord = async jobID => (await db.query(`SELECT price_version_id,model_billing_snapshot,status
  FROM public.generation_jobs WHERE id=$1`, [jobID])).rows[0]
const quoteRecord = async quoteID => (await db.query(`SELECT price_version_id,model_quote_snapshot,consumed_at
  FROM public.quotes WHERE id=$1`, [quoteID])).rows[0]
const configurationLink = async () => (await db.query(`SELECT price_version_id FROM public.model_current_configurations
  WHERE offering_id=$1`, [offering])).rows[0].price_version_id
const allPrices = async () => (await db.query(`SELECT * FROM public.price_versions ORDER BY offering_id, version_no`)).rows

try {
  for (const file of files.filter(name => Number(name.split('_')[0]) < 75)) await apply(file)
  await db.query(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'priceoperator','priceoperator','fixture')`, [operator])
  await db.query(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'pricebuyer','pricebuyer','fixture')`, [buyer])
  await db.query(`INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at)
    VALUES ($1,$2,'fixture','succeeded',clock_timestamp())`, [receipt, scope])
  await db.query(`INSERT INTO public.model_offerings(id,upstream_snapshot_id,public_model_id,upstream_model_id,
    display_name,capability,created_by,updated_by,channel_scope,status) VALUES
    ($1,$3,'mdl-97500000000040008000000000000001',$4,'Fixture','image_generation',$5,$5,$6,'unpublished'),
    ($2,$3,'mdl-97500000000040008000000000000002',$4,'Other fixture','image_generation',$5,$5,$6,'unpublished')`,
  [offering, other, receipt, upstream, operator, scope])
  const [before, cutover, after, later] = [-300_000, -200_000, -100_000, -50_000].map(offset => new Date(Date.now() + offset).toISOString())
  await savePrice(old, offering, 1, before, 1, cutover)
  await savePrice(live, offering, 2, cutover, 2)
  await savePrice(otherPrice, other, 1, before, 1)
  await savePrice(futurePrice, offering, 3, before, 3, later, later)
  await db.query(`INSERT INTO public.model_current_configurations(offering_id,updated_by,billing_unit,pricing_rule,upstream_reference,
    endpoint_type,execution_constraints,public_parameters,public_price_rule,max_points)
    VALUES ($1,$2,$3,$4,$5,'image_generation','{}','{}','fixture',$6)`,
  [offering, operator, unit, rule(1), source, maximum])
  await db.query(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, [offering])

  await insertQuote(quote, 1)
  await db.query(`UPDATE public.quotes SET consumed_at=clock_timestamp() WHERE id=$1`, [quote])
  await insertJob(job, before, null, true, quote)
  await db.query(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,credential_scope,upstream_model_id,status,
    request_fingerprint,dispatch_constraints,dispatch_pricing)
    VALUES ($1,$2,1,$3,$4,'submitting',$5,'{}','{"icon":"fixture"}')`, [call, job, scope, upstream, fingerprint])
  await insertJob(missing, after) // A matching rule exists, but the version was no longer effective.
  await insertJob(legacy, before, old, false)
  await updateConfiguration(3)
  await insertJob(backdatedJob, after) // The exact version was backdated but created only later.
  await updateConfiguration(2)
  const pricesBefore = await allPrices()
  const [jobBefore, missingBefore, legacyBefore, quoteBefore, backdatedBefore] = await Promise.all([
    jobRecord(job), jobRecord(missing), jobRecord(legacy), quoteRecord(quote), jobRecord(backdatedJob),
  ])

  const migration = files.find(name => name.startsWith('000075_'))
  assert.ok(migration)
  await apply(migration)
  assert.deepEqual(await allPrices(), pricesBefore, 'backfill must not change legacy selection inputs')
  assert.equal(await configurationLink(), live)
  assert.deepEqual(await jobRecord(job), { ...jobBefore, price_version_id: old })
  assert.deepEqual(await jobRecord(missing), missingBefore)
  assert.deepEqual(await jobRecord(legacy), legacyBefore)
  assert.deepEqual(await jobRecord(backdatedJob), backdatedBefore)
  assert.deepEqual(await quoteRecord(quote), quoteBefore)

  await db.query(`UPDATE public.generation_jobs SET status='running' WHERE id=$1`, [job])
  assert.equal((await jobRecord(job)).status, 'running')
  await db.query(`UPDATE public.upstream_calls SET status='running' WHERE id=$1`, [call])
  await assert.rejects(db.query(`UPDATE public.upstream_calls SET dispatch_pricing='{}' WHERE id=$1`, [call]), /dispatch model snapshot is immutable/)
  await assert.rejects(db.query(`UPDATE public.generation_jobs SET price_version_id=NULL WHERE id=$1`, [job]), /snapshot is immutable/)
  await assert.rejects(db.query(`UPDATE public.generation_jobs SET model_billing_snapshot=NULL WHERE id=$1`, [job]), /snapshot is immutable/)
  await assert.rejects(db.query(`UPDATE public.quotes SET price_version_id=$1 WHERE id=$2`, [old, quote]), /immutable/)

  await updateConfiguration(2) // Old editor re-save without a price change.
  assert.equal(await configurationLink(), live)
  await insertQuote(newQuote, 2)
  assert.equal((await quoteRecord(newQuote)).price_version_id, null)
  await insertJob(newJob, null) // Existing app insert remains valid.
  assert.equal((await jobRecord(newJob)).price_version_id, null)
  await assert.rejects(insertJob(newJobDual, null, old), /match its admitted billing terms/)
  await assert.rejects(insertJob(newJobDual, null, otherPrice), /match its admitted billing terms/)
  await insertJob(newJobDual, null, live)
  assert.equal((await jobRecord(newJobDual)).price_version_id, live)
  await updateConfiguration(3) // Old editor repricing clears a stale link.
  assert.equal(await configurationLink(), null)
  await assert.rejects(updateConfigurationPrice(3, live), /match the active price version/)
  await assert.rejects(updateConfigurationPrice(1, otherPrice), /match the active price version/)
  await updateConfigurationPrice(2, live)
  assert.equal(await configurationLink(), live)
  await db.query(`UPDATE public.price_versions SET retired_at=clock_timestamp() WHERE id=$1`, [live])
  await updateConfiguration(2) // An old writer still works if an external operation has retired the version.
  assert.equal(await configurationLink(), null)

  process.stdout.write('PASS: exact job/config links, immutable historical evidence, unchanged legacy selectors and old-writer compatibility\n')

  const runtimeMigration = files.find(name => name.startsWith('000076_'))
  if (runtimeMigration) {
    const oldQuote = await quoteRecord(newQuote)
    const oldJob = await jobRecord(newJob)
    await apply(runtimeMigration)
    assert.equal(await configurationLink(), null, 'do not fabricate versions for configurations not yet saved')
    const beforeSave = (await allPrices()).length
    await updateConfiguration(2)
    const version = await configurationLink()
    assert.ok(version)
    assert.equal((await allPrices()).length, beforeSave + 1)
    await updateConfiguration(2)
    assert.equal(await configurationLink(), version, 'no-op price must reuse the immutable version')
    assert.equal((await allPrices()).length, beforeSave + 1)

    const newDualQuote = id(19)
    const newDualJob = id(20)
    await assert.rejects(db.query(`INSERT INTO public.quotes
       (id,user_id,offering_id,price_version_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,model_quote_snapshot)
       SELECT $1,user_id,offering_id,$2,validated_parameters,quoted_points,q.max_points,expires_at,evidence_eligible,
         jsonb_set(model_quote_snapshot,'{config_token}',to_jsonb(c.config_token))
       FROM public.quotes q JOIN public.model_current_configurations c USING (offering_id) WHERE q.id=$3`,
    [newDualQuote, live, newQuote]), /match the admitted model price/)
    await db.query(`INSERT INTO public.quotes
       (id,user_id,offering_id,price_version_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,model_quote_snapshot)
       SELECT $1,user_id,offering_id,$2,validated_parameters,quoted_points,q.max_points,expires_at,evidence_eligible,
         jsonb_set(model_quote_snapshot,'{config_token}',to_jsonb(c.config_token))
       FROM public.quotes q JOIN public.model_current_configurations c USING (offering_id) WHERE q.id=$3`,
    [newDualQuote, version, newQuote])
    await db.query(`UPDATE public.quotes SET consumed_at=clock_timestamp() WHERE id=$1`, [newDualQuote])
    await insertJob(newDualJob, null, version, true, newDualQuote)
    assert.equal((await jobRecord(newDualJob)).price_version_id, version)

    const jobsBeforeReprice = await jobRecord(newDualJob)
    await updateConfiguration(4)
    const nextVersion = await configurationLink()
    assert.notEqual(nextVersion, version)
    const { rows: [cut] } = await db.query(`SELECT prev.retired_at=next.effective_at AS adjacent,
      prev.pricing_rule AS prev_rule,next.pricing_rule AS next_rule FROM public.price_versions prev,public.price_versions next
      WHERE prev.id=$1 AND next.id=$2`, [version, nextVersion])
    assert.deepEqual(cut, { adjacent: true, prev_rule: JSON.parse(rule(2)), next_rule: JSON.parse(rule(4)) })
    assert.deepEqual(await quoteRecord(newQuote), oldQuote)
    assert.deepEqual(await jobRecord(newJob), oldJob)
    assert.deepEqual(await jobRecord(newDualJob), jobsBeforeReprice)

    // Manual evidence remains independently verifiable without the optional
    // import tables; changing markup never needs the directory payload.
    const manual = id(21)
    const manualReceipt = id(22)
    const manualUpstream = 'manual-price-fixture'
    const manualSpec = { model_name: manualUpstream, icon: 'private-fixture' }
    const manualSource = { provider: 'aicost', snapshot_id: manualReceipt, model_id: manualUpstream, upstream_spec: manualSpec }
    await db.query(`INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at,manual_spec_digest)
      VALUES ($1,$2,'operator-manual-aicost-v1','succeeded',clock_timestamp(),sha256(convert_to(($3::jsonb)::text,'UTF8')))`,
    [manualReceipt, scope, manualSpec])
    await db.query(`INSERT INTO public.model_offerings(id,upstream_snapshot_id,public_model_id,upstream_model_id,
      display_name,capability,created_by,updated_by,channel_scope,status)
      VALUES ($1,$2,'mdl-97500000000040008000000000000003',$3,'Manual','image_generation',$4,$4,$5,'unpublished')`,
    [manual, manualReceipt, manualUpstream, operator, scope])
    await db.exec('DROP TABLE public.upstream_catalog_snapshots,public.model_import_defaults RESTRICT;')
    await db.query(`INSERT INTO public.model_current_configurations(offering_id,updated_by,billing_unit,pricing_rule,
      upstream_reference,verified_channel_scope) VALUES ($1,$2,'request',$3,$4,$5)`,
    [manual, operator, rule(1), manualSource, scope])
    await db.query(`UPDATE public.model_current_configurations SET pricing_rule=$1 WHERE offering_id=$2`, [rule(2), manual])
    await assert.rejects(db.query(`UPDATE public.model_current_configurations SET upstream_reference=$1 WHERE offering_id=$2`,
      [{ ...manualSource, upstream_spec: { ...manualSpec, icon: 'forged' } }, manual]), /must match its source receipt/)
    assert.equal((await db.query(`SELECT count(*)::int AS n FROM public.price_versions WHERE offering_id=$1
      AND verified_channel_scope=$2`, [manual, scope])).rows[0].n, 2)
    process.stdout.write('PASS: atomic current price versions, deduplicated saves and linked admissions\n')

    const compactMigration = files.find(name => name.startsWith('000077_'))
    if (compactMigration) {
      const compactJob = id(23)
      await assert.rejects(insertJob(compactJob, null, nextVersion, true, null, true), /requires matching current configuration/)
      const beforeCompact = await jobRecord(newDualJob)
      await apply(compactMigration)
      assert.deepEqual(await jobRecord(newDualJob), beforeCompact, 'migration must not rewrite old admission evidence')
      await assert.rejects(insertJob(compactJob, null, null, true, null, true), /requires matching current configuration/)
      await assert.rejects(insertJob(compactJob, null, version, true, null, true), /must match the admitted model price/)
      await assert.rejects(insertJob(compactJob, null, nextVersion, true, null, true, { max_points: 1 }), /requires matching current configuration/)
      await assert.rejects(insertJob(compactJob, null, nextVersion, true, null, true, { arbitrary: 'evidence' }), /requires matching current configuration/)
      await insertJob(compactJob, null, nextVersion, true, null, true)
      const compact = await jobRecord(compactJob)
      assert.deepEqual(Object.keys(compact.model_billing_snapshot).sort(), ['config_token', 'max_points'])
      assert.equal(compact.model_billing_snapshot.max_points, maximum)
      await db.query(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,credential_scope,upstream_model_id,status,
        request_fingerprint,dispatch_constraints,dispatch_pricing)
        VALUES ($1,$2,1,$3,$4,'submitting',$5,'{}','{"icon":"fixture"}')`, [id(24), compactJob, scope, upstream, fingerprint])
      await db.query(`UPDATE public.generation_jobs SET status='running' WHERE id=$1`, [compactJob])
      assert.equal((await jobRecord(compactJob)).status, 'running')
      await assert.rejects(db.query(`UPDATE public.generation_jobs SET model_billing_snapshot='{}' WHERE id=$1`, [compactJob]), /snapshot is immutable/)
      await insertJob(id(25), null, nextVersion) // Old writer with real price and full snapshot.
      await insertJob(id(26), null) // Still permit a complete legacy snapshot without a price.
      assert.equal((await jobRecord(id(25))).model_billing_snapshot.billing_unit, unit)
      assert.equal((await jobRecord(id(26))).model_billing_snapshot.billing_unit, unit)

      // Run the actual consuming SQL in embedded PostgreSQL even on hosts
      // without a disposable server for the Go integration tests.
      const project = new URL('../', import.meta.url)
      const walletSource = await readFile(new URL('internal/wallet/read_repository.go', project), 'utf8')
      const walletSelect = walletSource.match(/`SELECT j\.id::text,j\.offering_id::text[\s\S]+?WHERE `/)?.[0].slice(1, -1)
      assert.ok(walletSelect, 'wallet consumption SQL projection')
      const { rows: [walletRow] } = await db.query(`${walletSelect} j.id=$1`, [compactJob], { rowMode: 'array' })
      assert.equal(walletRow[10], unit)
      assert.equal(walletRow[12], 'fixture')

      const jobsSource = await readFile(new URL('internal/jobs/read_repository.go', project), 'utf8')
      const jobsColumns = jobsSource.match(/const modelIdentityColumns = `([^`]+)` \+ jobBillingSnapshotSQL \+ `([^`]+)`/)
      const jobsFrom = jobsSource.match(/const userJobsFromSQL = `([^`]+)`/)?.[1]
      assert.ok(jobsColumns && jobsFrom, 'jobs model icon projection')
      const { rows: [jobsRow] } = await db.query(`SELECT j.id${jobsColumns[1]}to_jsonb(j)->'model_billing_snapshot'${jobsColumns[2]}${jobsFrom} WHERE j.id=$1`, [compactJob], { rowMode: 'array' })
      assert.equal(jobsRow[2], 'fixture')

      // Settlement and the background billing worker lock/read the same job
      // projection; resolve the Go SQL constants rather than duplicate it.
      const dispatchGo = await readFile(new URL('internal/generation/dispatch_repository.go', project), 'utf8')
      const settlementGo = await readFile(new URL('internal/generation/postpay_settlement_repository.go', project), 'utf8')
      const dispatchFragments = Object.fromEntries([...dispatchGo.matchAll(/^const (\w+) = (.+)$/gm)].map(([, name, value]) => [name, value]))
      const expandSQL = source => [...source.matchAll(/`([^`]*)`|\b(\w+)\b/g)].map(([, text, name]) => {
        if (text !== undefined) return text
        assert.ok(dispatchFragments[name], `unknown SQL fragment: ${name}`)
        return expandSQL(dispatchFragments[name])
      }).join('')
      const settlementParts = settlementGo.match(/QueryRow\(ctx, (`SELECT j\.status,c\.status,[\s\S]+?FOR UPDATE OF j,c`),/)
      assert.ok(settlementParts, 'worker/settlement billing projection')
      const { rows: [settlement] } = await db.query(expandSQL(settlementParts[1]), [compactJob, buyer, id(24)], { rowMode: 'array' })
      assert.equal(settlement[4], unit)
      assert.deepEqual(settlement[5], JSON.parse(rule(4)))
      assert.deepEqual(settlement[8], JSON.parse(source))

      const reportSource = await readFile(new URL('internal/opsstats/queries_repository.go', project), 'utf8')
      const reportSQL = reportSource.match(/const refreshSQL = `([^`]+)`/)?.[1]
      assert.ok(reportSQL, 'operations report SQL')
      // Back the same compact job with matched upstream and wallet ledger rows.
      await db.query(`UPDATE public.generation_jobs SET charged_points=4 WHERE id=$1`, [compactJob])
      await db.query(`UPDATE public.upstream_calls SET consume_raw=1,refund_raw=0,reconciliation_status='matched',status='succeeded' WHERE id=$1`, [id(24)])
      await db.query(`INSERT INTO public.usage_records(id,job_id,upstream_call_id,sequence_no,source,upstream_request_id,upstream_event_id,
        usage_dimensions,upstream_consume,upstream_refund,reconciliation_status,occurred_at)
        VALUES ($1,$2,$3,1,'upstream_log','compact-request','compact-request','{}',1,0,'matched',clock_timestamp())`, [id(27), compactJob, id(24)])
      await db.query(`INSERT INTO public.wallet_ledger(id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after,description)
        VALUES ($1,$2,'generation_charge',$3,-4,0,0,0,'fixture')`, [id(28), buyer, compactJob])
      const { rows: [{ cutoff }] } = await db.query('SELECT clock_timestamp() AS cutoff')
      await db.query(reportSQL, [new Date(cutoff.getTime() + 1), 1])
      const { rows: [total] } = await db.query(`SELECT sum(matched_jobs)::int AS jobs,sum(matched_net_points)::int AS points,
        sum(matched_points_usd)::int AS converted FROM public.ops_stats_half_hour`)
      assert.deepEqual(total, { jobs: 1, points: 4, converted: 2 })
      process.stdout.write('PASS: immutable compact admissions with guarded version links and unchanged historical evidence\n')

      const separation = files.find(name => name.startsWith('000079_'))
      if (separation) {
        await apply(separation)
        await db.query(`INSERT INTO public.schema_migrations(version,name,checksum) VALUES (76,'price-runtime-fixture',repeat('0',64))`)
        const physical = async offeringID => (await db.query(`SELECT price_version_id,billing_unit,pricing_rule,upstream_reference,verified_channel_scope
          FROM public.model_current_configurations WHERE offering_id=$1`, [offeringID])).rows[0]
        assert.equal((await physical(offering)).billing_unit, unit, 'migration must not rewrite existing configs')
        const currentCompaction = files.find(name => name.startsWith('000080_'))
        if (currentCompaction) {
          const before = await allPrices()
          const configStamp = async () => (await db.query(`SELECT revision,config_token,updated_at FROM public.model_current_configurations WHERE offering_id=$1`, [offering])).rows[0]
          const stamp = await configStamp()
          await apply(currentCompaction)
          assert.deepEqual(await configStamp(), stamp)
          assert.deepEqual(await allPrices(), before)
          assert.deepEqual(await physical(offering), { price_version_id: nextVersion, billing_unit: null, pricing_rule: null,
            upstream_reference: null, verified_channel_scope: null })
        }
        const save = (n, offeringID = offering, terms = source, verified = null) => db.query(`UPDATE public.model_current_configurations
          SET billing_unit=$1,pricing_rule=$2,upstream_reference=$3,verified_channel_scope=$4,
            config_token=gen_random_uuid(),revision=revision+1,updated_at=clock_timestamp()
          WHERE offering_id=$5`, [unit, rule(n), terms, verified, offeringID])
        await save(4)
        assert.deepEqual(await physical(offering), { price_version_id: nextVersion, billing_unit: null, pricing_rule: null,
          upstream_reference: null, verified_channel_scope: null })
        const runtimeGo = await readFile(new URL('internal/models/current_configuration_runtime_repository.go', project), 'utf8')
        Object.assign(dispatchFragments, Object.fromEntries([...runtimeGo.matchAll(/^(?:const\s+|\s+)(\w+)\s*=\s*(`[^`]*`(?:\s*\+\s*(?:`[^`]*`|\w+))*)\s*$/gm)]
          .map(([, name, expression]) => [name, expression])))
        const publicFrom = expandSQL(dispatchFragments.currentConfigurationPublicFrom)
        const { rows: [listing] } = await db.query(`SELECT ${expandSQL(dispatchFragments.currentRuleSQL)} AS rule
          ${publicFrom} AND o.id=$2`, [new Date(Date.now() + 1000), offering])
        assert.deepEqual(listing.rule, JSON.parse(rule(4)))
        await db.query(`UPDATE public.model_offerings SET status='unpublished' WHERE id=$1`, [offering])
        await db.query(`UPDATE public.model_offerings SET status='published', published_at=clock_timestamp() WHERE id=$1`, [offering])
        const compactQuotes = files.find(name => name.startsWith('000083_'))
        if (compactQuotes) {
          await apply(compactQuotes)
          await assert.rejects(insertQuote(id(29), 4, null, true), /requires matching bounded configuration/)
          await assert.rejects(insertQuote(id(29), 4, version, true), /quote price link/)
          await insertQuote(id(29), 4, nextVersion, true)
          assert.equal((await quoteRecord(id(29))).model_quote_snapshot.pricing_rule, undefined)
          const quoteCompaction = files.find(name => name.startsWith('000084_'))
          if (quoteCompaction) {
            await insertQuote(id(32), 4, nextVersion)
            const linked = await quoteRecord(id(32))
            const unlinked = await quoteRecord(quote)
            await apply(quoteCompaction)
            const { pricing_rule, ...storedEvidence } = linked.model_quote_snapshot
            assert.ok(pricing_rule)
            assert.deepEqual(await quoteRecord(id(32)), { ...linked, model_quote_snapshot: storedEvidence })
            assert.deepEqual(await quoteRecord(quote), unlinked)
            await assert.rejects(db.query(`UPDATE public.quotes SET model_quote_snapshot='{}' WHERE id=$1`, [id(32)]), /snapshot is immutable/)
          }
        } else await insertQuote(id(29), 4)
        await db.query(`UPDATE public.quotes SET consumed_at=clock_timestamp() WHERE id=$1`, [id(29)])
        await insertJob(id(30), null, nextVersion, true, id(29), true)
        await db.query(`INSERT INTO public.upstream_calls(id,job_id,sequence_no,credential_scope,upstream_model_id,status,
          request_fingerprint,dispatch_constraints,dispatch_pricing)
          VALUES ($1,$2,1,$3,$4,'submitting',$5,'{}','{"icon":"fixture"}')`, [id(31), id(30), scope, upstream, fingerprint])
        await save(5)
        assert.notEqual((await physical(offering)).price_version_id, nextVersion)
        assert.equal((await physical(offering)).upstream_reference, null)
        const { rows: [resolved] } = await db.query(`SELECT (public.current_configuration_with_price(c)).pricing_rule AS pricing_rule
          FROM public.model_current_configurations c WHERE offering_id=$1`, [offering])
        assert.deepEqual(resolved.pricing_rule, JSON.parse(rule(5)))
        await save(2, manual, manualSource, scope)
        const manualPointer = (await physical(manual)).price_version_id
        await save(3, manual, manualSource, scope)
        assert.notEqual((await physical(manual)).price_version_id, manualPointer)
        assert.equal((await physical(manual)).verified_channel_scope, null)
        await assert.rejects(save(3, manual, { ...manualSource, upstream_spec: { ...manualSpec, icon: 'forged' } }, scope), /must match its source receipt/)
        assert.equal((await jobRecord(id(30))).price_version_id, nextVersion)
        process.stdout.write('PASS: config saves retain only immutable price links while publication and admissions still validate\n')
      }
      const historicalCompaction = files.find(name => name.startsWith('000078_'))
      if (historicalCompaction) {
        const [beforeCompaction, unmatched, oldPriceOnly, historicalQuote] = await Promise.all([
          jobRecord(job), jobRecord(missing), jobRecord(legacy), quoteRecord(quote),
        ])
        await apply(historicalCompaction)
        const { config_token, max_points } = beforeCompaction.model_billing_snapshot
        assert.deepEqual(await jobRecord(job), { ...beforeCompaction, model_billing_snapshot: { config_token, max_points } })
        assert.deepEqual(await jobRecord(missing), unmatched)
        assert.deepEqual(await jobRecord(legacy), oldPriceOnly)
        assert.deepEqual(await quoteRecord(quote), historicalQuote)
        assert.deepEqual(Object.keys((await jobRecord(compactJob)).model_billing_snapshot).sort(), ['config_token', 'max_points'])
        await assert.rejects(db.query(`UPDATE public.generation_jobs SET model_billing_snapshot='{}' WHERE id=$1`, [job]), /snapshot is immutable/)
        process.stdout.write('PASS: compact provably equivalent historical prices without changing unmatched evidence\n')
      }
    }
  }
} catch (error) {
  process.stderr.write(`${error.message}${error.code ? ` (${error.code})` : ''}\n${error.detail ?? ''}\n${error.query ?? ''}\n`)
  process.exitCode = 1
} finally {
  await db.close()
}
