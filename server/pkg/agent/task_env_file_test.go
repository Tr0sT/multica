package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForkMattermostFileCatalogPooledOverlay(t *testing.T) {
	const key = "MULTICA_MATTERMOST_FILE_CATALOG"
	path := filepath.Join(t.TempDir(), "task-env.json")
	for _, k := range TaskEnvVolatileKeys {
		t.Setenv(k, "")
	}
	t.Setenv(key, "stale-catalog")
	t.Setenv(TaskEnvFileEnv, path)
	if _, ok := PreparePooledChildEnv(map[string]string{key: "stale-catalog"}, path, "")[key]; ok {
		t.Fatal("pooled process retained a previous task's Mattermost catalog")
	}
	for _, catalog := range []string{"first-catalog", "second-catalog"} {
		if err := WriteTaskEnvFile(path, map[string]string{key: catalog}); err != nil {
			t.Fatal(err)
		}
		if err := ApplyTaskEnvFileOverlay(); err != nil {
			t.Fatal(err)
		}
		if got := os.Getenv(key); got != catalog {
			t.Fatalf("catalog = %q, want %q", got, catalog)
		}
	}
	if err := ClearTaskEnvFile(path); err != nil {
		t.Fatal(err)
	}
	if err := ApplyTaskEnvFileOverlay(); err != nil {
		t.Fatal(err)
	}
	if _, ok := os.LookupEnv(key); ok {
		t.Fatal("inactive pooled task retained a Mattermost catalog")
	}
}
