package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// These independently published migrations touch unrelated objects. Exercise
// the real runner in a fresh schema and both possible prior histories.
func TestForkPluginWorkspaceAndVerificationSendPrefixCollisionUpgrade(t *testing.T) {
	const plugin = "1079_agent_plugin_version_workspace_idx"
	const verify = "1079_verification_code_send"
	both := []string{plugin, verify}
	for _, prior := range []string{"", plugin, verify} {
		t.Run(prior, func(t *testing.T) {
			ctx := t.Context()
			admin := openTestPool(t)
			schema := fmt.Sprintf("fork_plugin_verify_%d_%d", time.Now().UnixNano(), rand.Uint32())
			ident := pgx.Identifier{schema}.Sanitize()
			if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+ident+" CASCADE"); err != nil {
					t.Error(err)
				}
			})
			pool := openTestPoolWithSearchPath(t, schema)
			if _, err := pool.Exec(ctx, "CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now()); CREATE TABLE agent_plugin_version (workspace_id UUID NOT NULL); INSERT INTO agent_plugin_version VALUES ('00000000-0000-4000-8000-000000000101')"); err != nil {
				t.Fatal(err)
			}
			opts := runOptions{SchemaMigrationsTable: schema + ".schema_migrations", AdvisoryLockKey: int64(rand.Uint64()&0x7fffffffffffffff) | 1}
			apply := func(versions []string, direction string) {
				t.Helper()
				opts.Direction = direction
				opts.Hooks = hooksForDirection(direction)
				opts.Files = realMigrationFiles(t, versions, direction)
				sort.Strings(opts.Files)
				if direction == "down" {
					sort.Sort(sort.Reverse(sort.StringSlice(opts.Files)))
				}
				if err := runMigrations(ctx, pool, opts); err != nil {
					t.Fatal(err)
				}
			}
			history := func() map[string]time.Time {
				t.Helper()
				rows, err := pool.Query(ctx, "SELECT version, applied_at FROM schema_migrations")
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				got := map[string]time.Time{}
				for rows.Next() {
					var v string
					var ts time.Time
					if err := rows.Scan(&v, &ts); err != nil {
						t.Fatal(err)
					}
					got[v] = ts
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				return got
			}
			if prior != "" {
				apply([]string{prior}, "up")
			}
			if prior == verify {
				if _, err := pool.Exec(ctx, "INSERT INTO verification_code_send VALUES ('fixture@example.invalid','login',now(),3,now())"); err != nil {
					t.Fatal(err)
				}
			}
			before := history()
			apply(both, "up")
			after := history()
			if len(after) != 2 || after[plugin].IsZero() || after[verify].IsZero() {
				t.Fatalf("incorrect full migration history: %v", after)
			}
			for v, ts := range before {
				if !after[v].Equal(ts) {
					t.Fatalf("replayed %s", v)
				}
			}
			apply(both, "up")
			for v, ts := range history() {
				if !after[v].Equal(ts) {
					t.Fatalf("replayed %s", v)
				}
			}
			var valid bool
			if err := pool.QueryRow(ctx, "SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass($1)", schema+".idx_agent_plugin_version_workspace").Scan(&valid); err != nil || !valid {
				t.Fatalf("index invalid: %v", err)
			}
			var pluginRows int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM agent_plugin_version").Scan(&pluginRows); err != nil || pluginRows != 1 {
				t.Fatalf("plugin rows lost: %v", err)
			}
			if prior == verify {
				var sends int
				if err := pool.QueryRow(ctx, "SELECT sent_count FROM verification_code_send WHERE email='fixture@example.invalid'").Scan(&sends); err != nil || sends != 3 {
					t.Fatalf("verification rows lost: %v", err)
				}
			}
			apply(both, "down")
			if len(history()) != 0 {
				t.Fatal("rollback retained migration history")
			}
			var gone bool
			if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NULL AND to_regclass($2) IS NULL", schema+".idx_agent_plugin_version_workspace", schema+".verification_code_send").Scan(&gone); err != nil || !gone {
				t.Fatalf("rollback retained objects: %v", err)
			}
			apply(both, "up")
			if len(history()) != 2 {
				t.Fatal("reapply failed")
			}
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM agent_plugin_version").Scan(&pluginRows); err != nil || pluginRows != 1 {
				t.Fatalf("plugin rows lost after rollback: %v", err)
			}
		})
	}
}
