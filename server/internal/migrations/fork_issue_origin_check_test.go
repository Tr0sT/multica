package migrations

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// issue_origin_type_check is widened by recreating it from a full literal
// list, so an upstream migration that adds an origin silently drops the fork's
// mattermost_chat. Fail when the last definition lacks it; the repair is a new
// union migration plus a pre-migration hook on the upstream VALIDATE step (see
// FORK-MIGRATIONS.md).
func TestLastIssueOriginCheckKeepsMattermostChat(t *testing.T) {
	dir := realMigrationsDir(t)
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	type definition struct {
		prefix int
		name   string
		sql    string
	}
	var definitions []definition
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(content), "ADD CONSTRAINT issue_origin_type_check") {
			continue
		}
		name := filepath.Base(file)
		prefix := 0
		for _, r := range name {
			if r < '0' || r > '9' {
				break
			}
			prefix = prefix*10 + int(r-'0')
		}
		definitions = append(definitions, definition{prefix: prefix, name: name, sql: string(content)})
	}
	if len(definitions) == 0 {
		t.Fatal("no migration defines issue_origin_type_check")
	}
	sort.Slice(definitions, func(i, j int) bool {
		if definitions[i].prefix != definitions[j].prefix {
			return definitions[i].prefix < definitions[j].prefix
		}
		return definitions[i].name < definitions[j].name
	})
	last := definitions[len(definitions)-1]
	for _, origin := range []string{"'mattermost_chat'", "'weixin_chat'"} {
		if !strings.Contains(last.sql, origin) {
			t.Fatalf("%s is the last migration to define issue_origin_type_check and omits %s", last.name, origin)
		}
	}
}
