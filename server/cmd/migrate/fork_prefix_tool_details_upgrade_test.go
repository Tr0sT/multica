package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"math/rand/v2"
	"sort"
	"testing"
	"time"
)

func TestForkToolDetailsAndVerificationPrefixCollisionUpgrade(t *testing.T) {
	fork := []string{"757_agent_tool_details_visibility"}
	upstream := []string{"757_verification_code_hash_and_lockout", "758_verification_code_lockout_email_idx"}
	combined := append(append([]string(nil), fork...), upstream...)
	for _, source := range []string{"fresh", "fork", "upstream"} {
		t.Run(source, func(t *testing.T) {
			admin := openTestPool(t)
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			schema := fmt.Sprintf("fork_visibility_%d_%d", time.Now().UnixNano(), rand.Uint32())
			ident := pgx.Identifier{schema}.Sanitize()
			if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				c, stop := context.WithTimeout(context.Background(), 30*time.Second)
				defer stop()
				if _, err := admin.Exec(c, "DROP SCHEMA "+ident+" CASCADE"); err != nil {
					t.Error(err)
				}
			})
			pool := openTestPoolWithSearchPath(t, schema)
			exec := func(q string) {
				t.Helper()
				if _, err := pool.Exec(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			exec("CREATE TABLE schema_migrations(version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now()); CREATE TABLE agent(id int PRIMARY KEY); CREATE TABLE verification_code(email text NOT NULL,code text NOT NULL); INSERT INTO agent VALUES(1); INSERT INTO verification_code VALUES('test@example.invalid','synthetic')")
			options := runOptions{SchemaMigrationsTable: schema + ".schema_migrations", AdvisoryLockKey: int64(rand.Uint64()&0x7fffffffffffffff) | 1}
			apply := func(versions []string, direction string) {
				t.Helper()
				options.Direction = direction
				options.Hooks = hooksForDirection(direction)
				options.Files = realMigrationFiles(t, versions, direction)
				sort.Strings(options.Files)
				if direction == "down" {
					sort.Sort(sort.Reverse(sort.StringSlice(options.Files)))
				}
				if err := runMigrations(ctx, pool, options); err != nil {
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
			if source == "fork" {
				apply(fork, "up")
				exec("UPDATE agent SET tool_details_visibility='restricted'")
			}
			if source == "upstream" {
				apply(upstream, "up")
				exec("INSERT INTO verification_code_lockout(email,consecutive_failures) VALUES('test@example.invalid',3)")
			}
			before := history()
			apply(combined, "up")
			after := history()
			if len(after) != len(combined) {
				t.Fatalf("history: %v", after)
			}
			for _, v := range combined {
				if _, ok := after[v]; !ok {
					t.Fatalf("missing %s", v)
				}
			}
			for v, ts := range before {
				if !after[v].Equal(ts) {
					t.Fatalf("replayed %s", v)
				}
			}
			apply(combined, "up")
			for v, ts := range history() {
				if !after[v].Equal(ts) {
					t.Fatalf("replayed %s", v)
				}
			}
			var visibility, code string
			want := "everyone"
			if source == "fork" {
				want = "restricted"
			}
			if err := pool.QueryRow(ctx, "SELECT tool_details_visibility FROM agent WHERE id=1").Scan(&visibility); err != nil || visibility != want {
				t.Fatalf("visibility %q: %v", visibility, err)
			}
			if err := pool.QueryRow(ctx, "SELECT code FROM verification_code").Scan(&code); err != nil || code != "synthetic" {
				t.Fatalf("verification data lost: %v", err)
			}
			assertIndexValidity(t, pool, schema, "uq_verification_code_lockout_email", true)
			if source == "upstream" {
				var n int
				if err := pool.QueryRow(ctx, "SELECT consecutive_failures FROM verification_code_lockout").Scan(&n); err != nil || n != 3 {
					t.Fatalf("lockout data lost: %d %v", n, err)
				}
			}
			if source == "fresh" {
				apply(combined, "down")
				if len(history()) != 0 {
					t.Fatal("rollback retained history")
				}
				var exists bool
				if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=$1 AND ((table_name='agent' AND column_name='tool_details_visibility') OR (table_name='verification_code' AND column_name='code_hash'))) OR to_regclass($2) IS NOT NULL", schema, schema+".verification_code_lockout").Scan(&exists); err != nil || exists {
					t.Fatalf("rollback retained schema: %v", err)
				}
				apply(combined, "up")
				if len(history()) != len(combined) {
					t.Fatal("reapply failed")
				}
				assertIndexValidity(t, pool, schema, "uq_verification_code_lockout_email", true)
			}
		})
	}
}
