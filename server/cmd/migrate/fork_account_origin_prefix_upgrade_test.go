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

// The published 764/765 origin repair and account deletion migrations
// operate on disjoint objects. Preserve each identity through both upgrade
// orders and rollback without replaying or narrowing the issue origin CHECK.
func TestForkAccountDeletionAndOriginPrefixCollisionsUpgrade(t *testing.T) {
	fork := []string{"764_issue_origin_channel_union", "765_issue_origin_channel_union_validate"}
	upstream := []string{"764_account_deletion", "765_account_deletion_user_idx", "766_account_deletion_due_idx"}
	combined := append(append([]string(nil), fork...), upstream...)
	for _, source := range []string{"fresh", "fork", "upstream"} {
		t.Run(source, func(t *testing.T) {
			admin := openTestPool(t)
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			schema := fmt.Sprintf("fork_account_origin_%d_%d", time.Now().UnixNano(), rand.Uint32())
			ident := pgx.Identifier{schema}.Sanitize()
			if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
				defer stop()
				if _, err := admin.Exec(cleanup, "DROP SCHEMA "+ident+" CASCADE"); err != nil {
					t.Error(err)
				}
			})
			pool := openTestPoolWithSearchPath(t, schema)
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			const uid = "00000000-0000-4000-8000-000000000001"
			exec(`CREATE TABLE schema_migrations(version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now());
                CREATE TABLE issue(id TEXT PRIMARY KEY, origin_type TEXT NOT NULL,
                    CONSTRAINT issue_origin_type_check CHECK (origin_type IN ('autopilot','quick_create','lark_chat','slack_chat','agent_create','dingtalk_chat','wecom_chat','telegram_chat','weixin_chat')));
                CREATE TABLE "user"(id UUID PRIMARY KEY, email TEXT NOT NULL);
                CREATE TABLE verification_code(email TEXT NOT NULL, code TEXT NOT NULL);
                INSERT INTO issue VALUES ('existing-weixin','weixin_chat');
                INSERT INTO "user" VALUES ('00000000-0000-4000-8000-000000000001','fixture@example.invalid');
                INSERT INTO verification_code VALUES ('fixture@example.invalid','synthetic');`)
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
					t.Fatalf("%s %v: %v", direction, versions, err)
				}
			}
			history := func() map[string]time.Time {
				t.Helper()
				rows, err := pool.Query(ctx, "SELECT version, applied_at FROM schema_migrations")
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				result := map[string]time.Time{}
				for rows.Next() {
					var v string
					var ts time.Time
					if err := rows.Scan(&v, &ts); err != nil {
						t.Fatal(err)
					}
					result[v] = ts
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				return result
			}
			assertHistory := func(want []string, old map[string]time.Time) {
				t.Helper()
				got := history()
				if len(got) != len(want) {
					t.Fatalf("history %v, want %v", got, want)
				}
				for _, v := range want {
					ts, exists := got[v]
					if !exists {
						t.Fatalf("missing migration %s", v)
					}
					if prev, ok := old[v]; ok && !prev.Equal(ts) {
						t.Fatalf("replayed migration %s", v)
					}
				}
			}
			assertOrigins := func() {
				t.Helper()
				var valid bool
				if err := pool.QueryRow(ctx, "SELECT convalidated FROM pg_constraint WHERE connamespace=$1::regnamespace AND conname='issue_origin_type_check'", schema).Scan(&valid); err != nil || !valid {
					t.Fatalf("origin CHECK not validated: %v", err)
				}
				exec("INSERT INTO issue VALUES ('probe-mm','mattermost_chat'), ('probe-wx','weixin_chat') ON CONFLICT DO NOTHING")
				if _, err := pool.Exec(ctx, "INSERT INTO issue VALUES ('invalid','invalid')"); err == nil {
					t.Fatal("origin CHECK accepted unknown origin")
				}
				var count int
				if err := pool.QueryRow(ctx, "SELECT count(*) FROM issue WHERE id='existing-weixin' AND origin_type='weixin_chat'").Scan(&count); err != nil || count != 1 {
					t.Fatalf("existing Weixin issue was lost: %v", err)
				}
			}
			assertAccount := func() {
				t.Helper()
				assertIndexValidity(t, pool, schema, "uq_account_deletion_user", true)
				assertIndexValidity(t, pool, schema, "idx_account_deletion_due", true)
				var email, code, purpose string
				if err := pool.QueryRow(ctx, `SELECT u.email, v.code, v.purpose FROM "user" u JOIN verification_code v ON v.email=u.email WHERE u.id=$1`, uid).Scan(&email, &code, &purpose); err != nil || email != "fixture@example.invalid" || code != "synthetic" {
					t.Fatalf("account fixture lost: %v", err)
				}
				want := "login"
				if source == "upstream" {
					want = "account_deletion"
				}
				if purpose != want {
					t.Fatalf("purpose=%s, want %s", purpose, want)
				}
				if source == "upstream" {
					var step string
					if err := pool.QueryRow(ctx, "SELECT step FROM account_deletion WHERE user_id=$1", uid).Scan(&step); err != nil || step != "personal_data" {
						t.Fatalf("existing deletion job lost: %v", err)
					}
				}
			}
			switch source {
			case "fork":
				apply(fork, "up")
				exec("INSERT INTO issue VALUES ('existing-mm','mattermost_chat')")
			case "upstream":
				apply(upstream, "up")
				exec("UPDATE verification_code SET purpose='account_deletion'")
				exec("INSERT INTO account_deletion(user_id,step) VALUES ($1,'personal_data')", uid)
			}
			before := history()
			apply(combined, "up")
			assertHistory(combined, before)
			after := history()
			apply(combined, "up")
			assertHistory(combined, after)
			assertOrigins()
			assertAccount()
			// The fork down scripts preserve the validated union even when
			// Mattermost rows exist. Account data and indexes remain intact.
			apply(fork, "down")
			assertHistory(upstream, after)
			assertOrigins()
			assertAccount()
			apply(fork, "up")
			assertHistory(combined, afterForVersions(after, upstream))
			assertOrigins()
			assertAccount()
			if source == "fresh" {
				// No existing deletion job is destroyed by the reverse path.
				keep := history()
				apply(upstream, "down")
				assertHistory(fork, keep)
				assertOrigins()
				var removed bool
				if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NULL", schema+".account_deletion").Scan(&removed); err != nil || !removed {
					t.Fatalf("account table survived rollback: %v", err)
				}
				apply(upstream, "up")
				assertHistory(combined, afterForVersions(keep, fork))
				assertOrigins()
				assertAccount()
			}
		})
	}
}

func afterForVersions(history map[string]time.Time, versions []string) map[string]time.Time {
	result := make(map[string]time.Time, len(versions))
	for _, v := range versions {
		result[v] = history[v]
	}
	return result
}
