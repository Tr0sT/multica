package handler

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/declarative/config"
	"github.com/multica-ai/multica/server/internal/declarative/workspace"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func configWorkspace(t *testing.T, role string) string {
	t.Helper()
	id := dbfx.Insert(t, "workspace", testutil.Cols{"name": "Configuration", "slug": "config-" + uuid.NewString(), "issue_prefix": "CFG"})
	dbfx.Insert(t, "member", testutil.Cols{"workspace_id": id, "user_id": testUserID, "role": role})
	dbfx.Insert(t, "agent_runtime", testutil.Cols{"workspace_id": id, "owner_id": testUserID, "name": "Studio", "runtime_mode": "cloud", "provider": "codex", "status": "online", "device_info": "Test", "metadata": testutil.Raw("'{}'::jsonb"), "last_seen_at": testutil.Raw("now()")})
	return id
}

func configRequest(t *testing.T, ws, action string, data []byte, review string, status int) []byte {
	t.Helper()
	return configRequestAs(t, testUserID, ws, action, data, review, status)
}

func configRequestAs(t *testing.T, user, ws, action string, data []byte, review string, status int) []byte {
	t.Helper()
	router := chi.NewRouter()
	router.Route("/{id}", func(r chi.Router) {
		r.Use(middleware.RequireWorkspaceRoleFromURL(testHandler.Queries, "id", "owner", "admin"), RequireHumanActor)
		r.Post("/export", testHandler.ExportWorkspaceConfig)
		r.Post("/plan", testHandler.PlanWorkspaceConfig)
		r.Post("/apply", testHandler.ApplyWorkspaceConfig)
	})
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if data != nil {
		file, err := writer.CreateFormFile("file", "workspace.zip")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write(data); err != nil {
			t.Fatal(err)
		}
		if err = writer.WriteField("review", review); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/"+ws+"/"+action, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-User-ID", user)
	req.Header.Set("X-Workspace-ID", testWorkspaceID) // URL, not a stale UI header, selects the target.
	if review == "machine" {
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Workspace-ID", ws)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s returned %d (want %d): %.300s", action, w.Code, status, w.Body.String())
	}
	if status == 200 && w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("cacheable configuration")
	}
	return w.Body.Bytes()
}

func configZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const configSecret = "synthetic-private-value"

func configFixture() map[string]string {
	return map[string]string{
		"multica.yaml":                           "apiVersion: multica-declarative/v1alpha1\nruntimes:\n  main: {name: Studio, provider: codex}\n",
		"skills/shared/check/SKILL.md":           "---\nname: check\ndescription: Check releases\n---\n\nRead the checklist.\n",
		"skills/shared/check/references/list.md": "One\r\nTwo\n",
		"agents/team/editor/agent.yaml":          "name: Editor\nskills: [check]\ninstructionsFile: AGENT.md\nmultica:\n  runtime: main\n  permission: workspace\n  customEnvFile: custom-env.json\n  mcpConfigFile: mcp.json\n  customArgs: [--example=" + configSecret + "]\n  runtimeConfig: {sample: " + configSecret + "}\n",
		"agents/team/editor/AGENT.md":            "Review the release.\n",
		"agents/team/editor/custom-env.json":     `{"EXAMPLE":"` + configSecret + `"}`,
		"agents/team/editor/mcp.json":            `{"mcpServers":{"fixture":{"command":"fixture","env":{"EXAMPLE":"` + configSecret + `"}}}}`,
		"squads/review/squad.yaml":               "name: Review\nleader: Editor\ninstructions: Verify changes\nmembers:\n  - {type: member, id: " + testUserID + ", role: member}\n",
		"projects/launch/project.yaml":           "name: Launch\nstatus: planned\nlead: {type: agent, agent: Editor}\nresources:\n  - type: github_repo\n    ref: {url: https://github.com/example/launch}\n    position: 0\n",
		"autopilots/check/autopilot.yaml":        "name: Daily check\ndescription: Check release\nagent: Editor\nproject: Launch\nmode: create_issue\nstatus: paused\ntriggers:\n  - {kind: schedule, cron: '0 9 * * *', timezone: UTC, enabled: true}\n",
	}
}

func configPreview(t *testing.T, ws string, data []byte, action string) configPlan {
	t.Helper()
	raw := configRequest(t, ws, "plan", data, "", 200)
	if bytes.Contains(raw, []byte(configSecret)) {
		t.Fatal("preview exposed a secret")
	}
	var p configPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Applied || p.WorkspaceID != ws || len(p.Targets) != 1 || p.Targets[0].ID != ws || len(p.Targets[0].Changes) != 5 || p.Review == "" {
		t.Fatalf("invalid preview %+v", p)
	}
	for _, c := range p.Targets[0].Changes {
		if c.Action != action {
			t.Fatalf("want %s, got %+v", action, p.Targets[0].Changes)
		}
	}
	return p
}

func TestWorkspaceConfigRoundTrip(t *testing.T) {
	source := configWorkspace(t, "owner")
	data := configZip(t, configFixture())
	p := configPreview(t, source, data, "create")
	configRequest(t, source, "apply", data, p.Review, 200)
	configPreview(t, source, data, "noop")

	// Verify that the exported ZIP is accepted by the workspace manifest loader.
	full := configRequest(t, source, "export?secrets=include", nil, "", 200)
	manifest, err := unpackConfig(t.TempDir(), full)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := config.Load(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.WithoutSecrets || snapshot.Agents[0].CustomEnv["EXAMPLE"] != configSecret || snapshot.Skills[0].Files[0].Content != "One\r\nTwo\n" {
		t.Fatal("secret or supporting file did not round-trip")
	}
	configPreview(t, source, full, "noop")
	target := configWorkspace(t, "admin")
	p = configPreview(t, target, full, "create")
	configRequest(t, target, "apply", full, p.Review, 200)
	p = configPreview(t, target, full, "noop")
	configRequest(t, target, "apply", full, p.Review, 200)
	configPreview(t, target, full, "noop")

	omitted := configRequest(t, source, "export", nil, "", 200)
	dir := t.TempDir()
	manifest, err = unpackConfig(dir, omitted)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err = config.Load(manifest)
	if err != nil || !snapshot.WithoutSecrets || len(snapshot.TeamBridge) != 0 {
		t.Fatal("expected secrets: omit and no TeamBridge")
	}
	err = filepath.WalkDir(dir, func(name string, d os.DirEntry, e error) error {
		if e != nil || d.IsDir() {
			return e
		}
		content, e := os.ReadFile(name)
		if bytes.Contains(content, []byte(configSecret)) || d.Name() == "custom-env.json" || d.Name() == "mcp.json" {
			t.Fatal("secret material in default export")
		}
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	configPreview(t, target, omitted, "noop")
	files := configFixture()
	files["multica.yaml"] += "secrets: omit\n"
	delete(files, "agents/team/editor/custom-env.json")
	delete(files, "agents/team/editor/mcp.json")
	files["agents/team/editor/AGENT.md"] = "New instructions"
	changed := configZip(t, files)
	var update configPlan
	if err = json.Unmarshal(configRequest(t, target, "plan", changed, "", 200), &update); err != nil {
		t.Fatal(err)
	}
	configRequest(t, target, "apply", changed, update.Review, 200)
	after, err := unpackConfig(t.TempDir(), configRequest(t, target, "export?secrets=include", nil, "", 200))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(after)
	if err != nil {
		t.Fatal(err)
	}
	a := saved.Agents[0]
	if a.Instructions != "New instructions" || len(a.CustomArgs) != 1 || a.CustomArgs[0] != "--example="+configSecret ||
		a.RuntimeConfig["sample"] != configSecret || a.CustomEnv["EXAMPLE"] != configSecret || !bytes.Contains(a.MCPConfig, []byte(configSecret)) {
		t.Fatal("omit changed protected settings or failed to update instructions")
	}
}

func TestWorkspaceConfigPreflight(t *testing.T) {
	ws := configWorkspace(t, "owner")
	member := configWorkspace(t, "member")
	data := configZip(t, configFixture())
	for _, action := range []string{"export", "plan", "apply"} {
		configRequest(t, member, action, data, "", http.StatusForbidden)
		configRequest(t, ws, action, data, "machine", http.StatusForbidden)
	}
	p := configPreview(t, ws, data, "create")
	configRequest(t, ws, "apply", data, "", 409)
	other := configWorkspace(t, "owner")
	configRequest(t, other, "apply", data, p.Review, 409)
	files := configFixture()
	files["agents/team/editor/AGENT.md"] = "Changed"
	configRequest(t, ws, "apply", configZip(t, files), p.Review, 409)
	for _, tc := range []struct{ path, value, resource string }{
		{"agents/team/editor/agent.yaml", "unknown: " + configSecret, "agent.yaml"},
		{"agents/team/editor/custom-env.json", "{" + configSecret, "agent.yaml"},
		{"squads/review/squad.yaml", "name: Review\nleader: Missing", "Review"},
		{"squads/review/squad.yaml", strings.Replace(files["squads/review/squad.yaml"], testUserID, uuid.NewString(), 1), "Review"},
		{"agents/team/editor/agent.yaml", files["agents/team/editor/agent.yaml"] + "  thinkingLevel: 'invalid level!'\n", "Editor"},
		{"autopilots/check/autopilot.yaml", strings.Replace(files["autopilots/check/autopilot.yaml"], "0 9 * * *", "bad", 1), "Daily check"},
	} {
		invalid := configFixture()
		invalid[tc.path] = tc.value
		for _, action := range []string{"plan", "apply"} {
			msg := string(configRequest(t, ws, action, configZip(t, invalid), p.Review, 422))
			if !strings.Contains(msg, tc.resource) || strings.Contains(msg, configSecret) {
				t.Fatalf("unsafe or unclear error %s", msg)
			}
		}
	}
	configPreview(t, ws, data, "create") // cancellation, stale reviews and validation wrote nothing.
}

func TestWorkspaceConfigUnsafeZIP(t *testing.T) {
	for _, name := range []string{"../outside", "/absolute", `..\outside`, "folder/../escape"} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			if _, err := unpackConfig(t.TempDir(), configZip(t, map[string]string{"multica.yaml": "", name: ""})); err == nil {
				t.Fatal("unsafe or ambiguous ZIP accepted")
			}
		})
	}
}

// testdata/declarative is unmodified output from multica-declarative export
// --without-secrets (bf0ea635cbc5) with synthetic CLI responses, including
// resource and trigger IDs that do not exist on the target.
func TestWorkspaceConfigCLIExport(t *testing.T) {
	ws := configWorkspace(t, "owner")
	data, err := zipConfig("testdata/declarative")
	if err != nil {
		t.Fatal(err)
	}
	p := configPreview(t, ws, data, "create")
	configRequest(t, ws, "apply", data, p.Review, 200)
	configPreview(t, ws, data, "noop")
	configRequest(t, ws, "apply", data, p.Review, 409)
	exported := configRequest(t, ws, "export", nil, "", 200)
	manifest, err := unpackConfig(t.TempDir(), exported)
	if err != nil {
		t.Fatal(err)
	}
	project, err := config.Load(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if project.Squads[0].Leader != "Editor" || project.Projects[0].Lead.Agent != "Editor" || project.Autopilots[0].Project != "Product launch" || project.Autopilots[0].Agent != "Editor" || project.Agents[0].SkillAssignments[0].Name != "release-notes" {
		t.Fatal("references lost on export")
	}
}

func TestWorkspaceConfigTeamBridge(t *testing.T) {
	h, id, agentID := tokenHandlerFixture(t)
	r := newRequest(http.MethodPost, "/", nil)
	member, err := h.getWorkspaceMember(r.Context(), testUserID, testWorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	r = r.WithContext(middleware.SetMemberContext(r.Context(), testWorkspaceID, member))
	b := h.configAccess(httptest.NewRecorder(), r)
	items, err := b.ListTeamBridgeInstallations()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, i := range items {
		if i.ID == id && i.AgentID == agentID {
			found = true
		}
	}
	if !found {
		t.Fatal("TeamBridge binding missing")
	}
	token, err := b.ExportTeamBridgeToken(id)
	if err != nil || token != tokenHandlerSecret {
		t.Fatal("failed to restore managed bot token")
	}
	files := configFixture()
	files["teambridge/editor/bot.yaml"] = "name: Editor\nagent: Editor\nserverUrl: https://mattermost.example.test\nstatus: active\ncontext: {mode: message}\naccessMode: members\ndeniedReply: {mode: text, text: Denied}\naccessTokenEnv: SERVER_ENV\n"
	msg := configRequest(t, configWorkspace(t, "owner"), "plan", configZip(t, files), "", 422)
	if !bytes.Contains(msg, []byte("accessTokenFile")) {
		t.Fatalf("expected rejected environment reference: %s", msg)
	}
}

func TestWorkspaceConfigUpdateCollections(t *testing.T) {
	ws := configWorkspace(t, "admin")
	files := configFixture()
	original := configZip(t, files)
	first := configPreview(t, ws, original, "create")
	configRequest(t, ws, "apply", original, first.Review, 200)
	delete(files, "skills/shared/check/references/list.md")
	files["skills/shared/check/reference.md"] = "Replace the previous list."
	files["squads/review/squad.yaml"] = "name: Review\nleader: Editor\ninstructions: Updated\nmembers: []\n"
	files["projects/launch/project.yaml"] = "name: Launch\nstatus: in_progress\nresources: []\n"
	files["autopilots/check/autopilot.yaml"] = strings.Replace(files["autopilots/check/autopilot.yaml"], "0 9 * * *", "0 12 * * *", 1)
	updated := configZip(t, files)
	var p configPlan
	if err := json.Unmarshal(configRequest(t, ws, "plan", updated, "", 200), &p); err != nil {
		t.Fatal(err)
	}
	for _, c := range p.Targets[0].Changes {
		if c.Kind != "agent" && c.Action != "update" {
			t.Fatalf("expected update for %s", c.Kind)
		}
	}
	configRequest(t, ws, "apply", updated, p.Review, 200)
	configPreview(t, ws, updated, "noop")
}

func TestWorkspaceConfigAllWorkspaces(t *testing.T) {
	user := dbfx.Insert(t, "user", testutil.Cols{"name": "Config owner", "email": uuid.NewString() + "@example.test"})
	var ids []string
	for _, role := range []string{"owner", "admin", "owner", "member"} {
		ws := configWorkspace(t, "owner")
		dbfx.Insert(t, "member", testutil.Cols{"workspace_id": ws, "user_id": user, "role": role})
		ids = append(ids, ws)
	}
	request := func(action string, data []byte, review string, status int) []byte {
		return configRequestAs(t, user, ids[0], action, data, review, status)
	}
	// Same names are local to each ID. Directory keys need not match live slugs.
	files := map[string]string{
		"snapshot/multica.yaml":       fmt.Sprintf("apiVersion: multica-declarative/v1alpha1\nsecrets: omit\nworkspaces:\n  alpha: {id: %s}\n  beta: {id: %s}\n  empty: {id: %s}\n", ids[0], ids[1], ids[2]),
		"snapshot/empty/multica.yaml": "apiVersion: multica-declarative/v1alpha1\n",
	}
	for _, key := range []string{"alpha", "beta"} {
		for name, content := range configFixture() {
			if strings.HasSuffix(name, "/AGENT.md") {
				content = key
			}
			files["snapshot/"+key+"/"+name] = content
		}
	}
	preview := func(data []byte, action string) configPlan {
		t.Helper()
		var plan configPlan
		if err := json.Unmarshal(request("plan", data, "", 200), &plan); err != nil {
			t.Fatal(err)
		}
		if len(plan.Targets) != 3 {
			t.Fatalf("expected 3 managed targets, got %d", len(plan.Targets))
		}
		total := 0
		for _, target := range plan.Targets {
			if target.ID == ids[3] || !target.OmitSecrets {
				t.Fatal("included unauthorized workspace or lost root policy")
			}
			for _, change := range target.Changes {
				if change.Action != action {
					t.Fatalf("expected %s, got %+v", action, change)
				}
				total++
			}
		}
		if total != 10 {
			t.Fatalf("unexpected change count %d", total)
		}
		return plan
	}
	data := configZip(t, files)
	// Even an owner cannot bind to someone else's private runtime.
	if msg := request("plan", data, "", 422); !bytes.Contains(msg, []byte("private runtime")) {
		t.Fatalf("expected private runtime denial: %s", msg)
	}
	for _, id := range ids[:2] {
		dbfx.Exec(t, "UPDATE agent_runtime SET owner_id=$1 WHERE workspace_id=$2", user, id)
	}
	first := preview(data, "create")
	root := files["snapshot/multica.yaml"]
	files["snapshot/multica.yaml"] = strings.Replace(root, ids[1], ids[3], 1)
	request("apply", configZip(t, files), first.Review, 403)
	files["snapshot/multica.yaml"] = root
	files["snapshot/beta/multica.yaml"] = strings.Replace(files["snapshot/alpha/multica.yaml"], "Studio", "Missing", 1)
	request("apply", configZip(t, files), first.Review, 422)
	preview(data, "create")
	request("apply", data, first.Review, 200)
	preview(data, "noop")
	archive := request("export?scope=all", nil, "", 200)
	manifest, err := unpackConfig(t.TempDir(), archive)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := workspace.LoadEntries(manifest, ids[0])
	if err != nil || len(entries) != 3 {
		t.Fatalf("invalid workspace set: %v", err)
	}
	for _, entry := range entries {
		if entry.ID == ids[2] {
			if len(entry.Project.Agents) != 0 {
				t.Fatal("empty workspace was populated")
			}
			continue
		}
		expected := map[string]string{ids[0]: "alpha", ids[1]: "beta"}[entry.ID]
		if expected == "" || len(entry.Project.Agents) != 1 || entry.Project.Agents[0].Instructions != expected {
			t.Fatalf("wrong workspace binding for %s", entry.Key)
		}
	}
	next := preview(archive, "noop")
	request("apply", archive, next.Review, 200)
	preview(archive, "noop")
}
