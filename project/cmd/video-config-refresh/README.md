# Refresh a published video model's saved upload configuration

Run from the Go project directory, using the usual application database settings
(`DB_*` or `DATABASE_URL`). Name each exact **public** model ID explicitly.

```sh
# Default: a read-only preview, with no advisory or row locks.
go run ./cmd/video-config-refresh --model-id public-model-one --model-id public-model-two

# Only after reviewing the preview and obtaining approval for the write:
go run ./cmd/video-config-refresh --model-id public-model-one --model-id public-model-two \
  --apply --operator-id '<active-operator-uuid>'
```

This command targets only current published ordinary video offerings with a saved
image upload slot and a frozen contract that does not yet have
`platform_video_uploads`. A missing, ineligible, or already refreshed target
fails the batch. The report compares revisions, public video modes, input names,
upload slot policies, and stored price summary without printing upstream source
data. `changed_projection_fields` names the fields that would change; an
`apply_blockers` entry means the proposed refresh cannot be applied.

Apply independently rechecks eligibility and protection of the stored template,
upstream source, price, executable bounds, and non-template adapter fields. It
requires an active operator and uses the editor's advisory and offering locks,
with a compare-and-swap of each current revision in a single transaction. It
does not modify historical prices, jobs, or offering status.

For ordinary video models with the obsolete display-only projection, use
`--repair-legacy` with exact offering UUIDs. Preview first. This mode rebuilds
the route from the saved operator template and existing price, preserving the
listing status. The computed public price description and reservation ceiling
may change, but the billing unit, price rule, and upstream source must not.
