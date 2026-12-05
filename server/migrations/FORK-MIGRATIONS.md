# Fork migration collisions

Migration identity is the complete filename stem, for example
`585_issue_origin_mattermost_chat`, not just `585`. The runner records that full
identity in `schema_migrations`, checks it before applying SQL, and rolls it back
by the same identity. Do not rename or renumber published migrations, rewrite
recorded versions, or combine their SQL to resolve a numeric-prefix collision.

## Explicit allowlist

`fork-prefix-allowlist.json` is the single reviewed list of permitted collisions.
It is read by tests only; it does not change runtime migration ordering,
readiness, SQL, history, or concurrent-index cleanup hooks.

Each entry has a numeric `prefix`, the **complete set** of exact `versions`
(without `.up.sql` / `.down.sql`), and a non-empty `reason`. For example:

```json
{
  "prefix": 585,
  "versions": [
    "585_issue_origin_mattermost_chat",
    "585_issue_workflow_owner"
  ],
  "reason": "Independently published migrations; preserve persisted identities."
}
```

An entry does not permit every migration bearing that number. A third version,
renamed/missing member, stale entry, duplicate allowance, duplicate member,
wildcard, or unexplained collision fails CI. All named versions must exist in
both directions. Historical upstream duplicates through 128 keep the existing
upstream policy; other unlisted prefixes remain unique.

## Reviewing a future collision

1. Keep both published identities and their SQL unchanged. Inspect the actual
   operations, dependencies, forward/reverse ordering, and migration hooks.
   Distinct names alone do not establish that their DDL is compatible.
2. Add one entry for a new prefix, or add an exact version to the existing group
   when a third migration collides. Explain why they coexist in `reason`.
3. Add or extend PostgreSQL-backed upgrade coverage in the same PR. Exercise
   fresh schema, already-applied fork and already-applied upstream paths,
   repeated apply without replay, retained data/history/indexes, and safe
   rollback/reapply. Do not mark an upgrade test successful when no database ran.
4. Run the migration lint/identity tests and relevant runner tests, then the full
   applicable CI. The allowlist is not a waiver for a failing SQL migration.

Upstream later renumbered the unchanged `665_runtime_rate_limit` SQL to
`673_runtime_rate_limit`. On this fork the original `665_runtime_rate_limit`
version was already published and may be present in `schema_migrations`.
Keep its exact existing SQL, filename and migration history; do **not** replay
identical DDL under `673` or rewrite past versions. The fork retains the two
independently published `665` identities, with their PostgreSQL-backed
upgrade and rollback regression below.

Collision coverage:
- `server/cmd/migrate/fork_prefix_upgrade_test.go`: prefixes 585-587, six SQL
  files, real runner, isolated PostgreSQL schemas.
- `server/cmd/migrate/fork_prefix_marketplace_upgrade_test.go`: prefixes
  595-602, sixteen SQL files, real runner, isolated PostgreSQL schemas. Marketplace
  indexes and sidebar/unread/WeCom install-session objects remain independent; note that upstream's
  599 primary-key attachment renames its 598 index to `issue_unread_pkey`.

- `server/cmd/migrate/fork_prefix_runtime_rate_limit_upgrade_test.go`: exact prefix 665,
  `665_runtime_rate_limit` (a standalone runtime snapshot table) and
  `665_weixin_state` (independent Weixin login/account-state tables). Their
  original SQL and published full identities remain unchanged. The test runs
  the real PostgreSQL migration runner on isolated fresh, Weixin-first and
  rate-limits-first schemas, preserves existing rows/history, and checks
  repeat application and rollback/reapply.

Full clean installation remains covered by CI's normal migration step.
These are targeted upgrade tests, not full production backup/restore tests.
Rollback of Mattermost origins must continue to fail while rows using that
origin remain; this policy does not remove that guard.

From the repository root, with the checkout's managed test environment active:

```sh
(cd server && go test -race ./internal/migrations -count=1)
(cd server && go test -race ./cmd/migrate -run '^TestFork.*PrefixCollisionsUpgrade$' -count=1 -v)
```

The fork retains published 757_agent_tool_details_visibility rather than replaying byte-identical upstream 761_agent_tool_details_visibility. It coexists with 757_verification_code_hash_and_lockout (separate tables); 758_verification_code_lockout_email_idx follows the verification migration. PostgreSQL regression: TestForkToolDetailsAndVerificationPrefixCollisionUpgrade.

## issue.origin_type CHECK

`issue_origin_type_check` is widened by dropping and recreating it from a full
literal list. The fork's `585_issue_origin_mattermost_chat` and upstream's
`667_issue_origin_weixin_chat` each list their own origin only, so the one applied
second removes the other. `764_issue_origin_channel_union` /
`765_issue_origin_channel_union_validate` recreate the union, and the
pre-migration hooks for `586_…_validate` and `668_…_validate` in
`server/cmd/migrate/main.go` apply the same list before either VALIDATE, so
existing rows of the other origin do not abort an upgrade.

When upstream publishes another migration that recreates this constraint:

1. Register `widenIssueOriginCheckHook` for its VALIDATE migration and add the
   new origin to the hook's list.
2. Add a new union migration pair with the same list, numbered above it.
3. Extend `server/cmd/migrate/fork_issue_origin_union_test.go`.

`TestLastIssueOriginCheckKeepsMattermostChat` fails until step 2 is done.

Upstream account deletion introduced 764_account_deletion and
765_account_deletion_user_idx after the fork published its 764/765
origin repair. The user/verification/account_deletion objects and
the issue CHECK are independent. Retain all four published identities
and the existing concurrent-index cleanup hook for the upstream index.
PostgreSQL regression: TestForkAccountDeletionAndOriginPrefixCollisionsUpgrade
(fresh, fork-first, upstream-first, replay, independent rollback/reapply).
