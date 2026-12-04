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

// The fork (585/586: mattermost_chat) and upstream (667/668: weixin_chat) each
// rebuild issue_origin_type_check from their own list. Run the real SQL through
// the real runner in every order a database can meet them and require that
// both origins stay writable and that existing rows never block a VALIDATE.
func TestIssueOriginCheckKeepsForkAndUpstreamChannels(t *testing.T) {
	fork := []string{"585_issue_origin_mattermost_chat", "586_issue_origin_mattermost_chat_validate"}
	upstream := []string{"667_issue_origin_weixin_chat", "668_issue_origin_weixin_chat_validate"}
	union := []string{"764_issue_origin_channel_union", "765_issue_origin_channel_union_validate"}
	all := append(append(append([]string(nil), fork...), upstream...), union...)

	for _, source := range []string{"fresh", "fork-rows", "upstream-rows", "applied-before-hooks"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			admin := openTestPool(t)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			schema := fmt.Sprintf("fork_origin_%d_%d", time.Now().UnixNano(), rand.Uint32())
			ident := pgx.Identifier{schema}.Sanitize()
			if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if _, err := admin.Exec(cleanupCtx, "DROP SCHEMA "+ident+" CASCADE"); err != nil {
					t.Errorf("cleanup schema: %v", err)
				}
			})
			pool := openTestPoolWithSearchPath(t, schema)
			if _, err := pool.Exec(ctx, `
				CREATE TABLE issue (id TEXT PRIMARY KEY, origin_type TEXT,
					CONSTRAINT issue_origin_type_check CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat')));
				CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now());
				INSERT INTO issue VALUES ('historical', 'autopilot');
			`); err != nil {
				t.Fatal(err)
			}
			options := runOptions{
				SchemaMigrationsTable: schema + ".schema_migrations",
				AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
			}
			apply := func(versions []string, direction string, hooks map[string]preMigrationHook) error {
				options.Direction = direction
				options.Hooks = hooks
				options.Files = realMigrationFiles(t, versions, direction)
				sort.Strings(options.Files)
				if direction == "down" {
					sort.Sort(sort.Reverse(sort.StringSlice(options.Files)))
				}
				return runMigrations(ctx, pool, options)
			}
			up := func(versions []string) {
				t.Helper()
				if err := apply(versions, "up", hooksForDirection("up")); err != nil {
					t.Fatalf("up %v from %s: %v", versions, source, err)
				}
			}
			insert := func(id, origin string) error {
				_, err := pool.Exec(ctx, "INSERT INTO issue VALUES ($1, $2)", id, origin)
				return err
			}
			mustInsert := func(id, origin string) {
				t.Helper()
				if err := insert(id, origin); err != nil {
					t.Fatalf("insert %s origin: %v", origin, err)
				}
			}

			switch source {
			case "fork-rows":
				// A fork deployment that created Mattermost issues before
				// upstream's WeChat migrations arrived.
				up(fork)
				mustInsert("mattermost", "mattermost_chat")
			case "upstream-rows":
				// An upstream database with WeChat issues adopting the fork:
				// 585/586 are unrecorded and run after 667/668.
				up(upstream)
				mustInsert("weixin", "weixin_chat")
			case "applied-before-hooks":
				// The published history without the hooks: 667 silently
				// removed mattermost_chat. This is the state 764 repairs.
				if err := apply(append(append([]string(nil), fork...), upstream...), "up", nil); err != nil {
					t.Fatal(err)
				}
				if err := insert("rejected", "mattermost_chat"); err == nil {
					t.Fatal("expected the pre-fix constraint to reject mattermost_chat")
				}
				mustInsert("weixin", "weixin_chat")
			}

			up(all)
			up(all) // repeated apply is a no-op

			var definition string
			var validated bool
			if err := pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid), convalidated FROM pg_constraint
				WHERE connamespace = $1::regnamespace AND conname = 'issue_origin_type_check'`, schema).Scan(&definition, &validated); err != nil {
				t.Fatal(err)
			}
			if !validated {
				t.Fatalf("constraint left NOT VALID: %s", definition)
			}
			mustInsert("new-mattermost", "mattermost_chat")
			mustInsert("new-weixin", "weixin_chat")
			mustInsert("new-telegram", "telegram_chat")
			if err := insert("bogus", "not_an_origin"); err == nil {
				t.Fatal("constraint accepted an unknown origin")
			}
			var kept int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM issue WHERE id IN ('historical', 'mattermost', 'weixin')").Scan(&kept); err != nil {
				t.Fatal(err)
			}
			want := map[string]int{"fresh": 1, "fork-rows": 2, "upstream-rows": 2, "applied-before-hooks": 2}[source]
			if kept != want {
				t.Fatalf("kept %d pre-existing rows, want %d", kept, want)
			}

			// Rolling the repair back must not strand rows of either origin.
			if err := apply(union, "down", hooksForDirection("down")); err != nil {
				t.Fatalf("down union: %v", err)
			}
			mustInsert("after-down-mattermost", "mattermost_chat")
			mustInsert("after-down-weixin", "weixin_chat")
			up(union)
		})
	}
}
