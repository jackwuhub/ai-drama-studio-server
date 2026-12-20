# AICost current-price normalization

From the Go project directory, load the project's database environment (`DB_*`
or `DATABASE_URL`) as you would for the server. Preview first:

```sh
go run ./cmd/aicost-reprice
```

Preview is read-only. Its JSON lists before/after revisions, factors, point
prices, endpoints, and public parameters for non-retired current AICost
configurations whose stored factor is not `1`. It preserves model-specific
markup. A `contract_drift` entry means that the current server code would also
alter the execution contract or parameters; do not apply from that build.

After reviewing the output and confirming the database target, apply with the
UUID of an active operator:

```sh
go run ./cmd/aicost-reprice --apply --operator-id <operator-uuid>
```

Apply re-reads each candidate under the normal configuration locks and writes
all changes in one transaction. A preparation error, contract drift, or save
failure aborts the transaction. Preview does not reserve revisions; run again
to check the result or pick up any changes made since discovery.

There are no edits to legacy price versions, admitted jobs, job billing
snapshots, or wallet entries. A changed current configuration gets a new revision
and token. Existing unused quotes tied to the previous token may need to be
regenerated, and current-config connectivity evidence tied to that token can
become stale.
