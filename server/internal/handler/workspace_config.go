package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/declarative/backend"
	"github.com/multica-ai/multica/server/internal/declarative/exporter"
	decl "github.com/multica-ai/multica/server/internal/declarative/model"
	"github.com/multica-ai/multica/server/internal/declarative/reconcile"
	"github.com/multica-ai/multica/server/internal/declarative/workspace"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type configChange struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Action string   `json:"action"`
	Fields []string `json:"fields"`
}

type configTarget struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Slug        string         `json:"slug"`
	OmitSecrets bool           `json:"omit_secrets"`
	Changes     []configChange `json:"changes"`
}

type configPlan struct {
	WorkspaceID string         `json:"workspace_id"`
	Targets     []configTarget `json:"targets"`
	Review      string         `json:"review"`
	Applied     bool           `json:"applied"`
}

type configCatalog []backend.Workspace

func (c configCatalog) ListWorkspaces() ([]backend.Workspace, error) {
	return c, nil
}

// Only the signed-in user's administrable workspaces can be targets. A
// workspace-bound credential must never expand to the user's other memberships.
func (b *configBackend) catalog() (configCatalog, error) {
	r := b.request
	member, _ := ctxMember(r.Context())
	rows, err := b.h.Queries.ListWorkspaces(r.Context(), member.UserID)
	if err != nil {
		return nil, err
	}
	var result configCatalog
	for _, row := range rows {
		id := uuidToString(row.ID)
		if roleAllowed(row.Role, "owner", "admin") && !patBoundToOtherWorkspace(r, id) {
			result = append(result, backend.Workspace{ID: id, Slug: row.Slug, Name: row.Name})
		}
	}
	return result, nil
}

// Reauthorize by ID and replace both the member and workspace context for
// every child. Neither a directory name nor the active workspace grants access.
func (b *configBackend) scoped(id string) (*configBackend, error) {
	r := b.request
	member, err := b.h.getWorkspaceMember(r.Context(), requestUserID(r), id)
	if err != nil || !roleAllowed(member.Role, "owner", "admin") || patBoundToOtherWorkspace(r, id) {
		return nil, errors.New("workspace owner or admin access required")
	}
	ctx := middleware.SetMemberContext(r.Context(), id, member)
	return &configBackend{h: b.h, request: r.WithContext(ctx), ws: id, withoutSecrets: b.withoutSecrets}, nil
}

func (b *configBackend) exportAll(options exporter.Options) error {
	catalog, err := b.catalog()
	if err != nil {
		return err
	}
	backends := make(map[string]backend.Backend, len(catalog))
	for _, ws := range catalog {
		scope, err := b.scoped(ws.ID)
		if err != nil {
			return fmt.Errorf("workspace %q: %w", ws.Slug, err)
		}
		backends[ws.ID] = scope
	}
	e := exporter.WorkspaceExporter{
		Catalog:    catalog,
		BackendFor: func(id string) backend.Backend { return backends[id] },
	}
	_, err = e.Export(options)
	return err
}

func (h *Handler) configAccess(w http.ResponseWriter, r *http.Request) *configBackend {
	w.Header().Set("Cache-Control", "no-store")
	member, ok := ctxMember(r.Context())
	if !ok || !roleAllowed(member.Role, "owner", "admin") || isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "Workspace configuration requires a human owner or admin.")
		return nil
	}
	return &configBackend{h: h, request: r, ws: ctxWorkspaceID(r.Context())}
}

func (h *Handler) ExportWorkspaceConfig(w http.ResponseWriter, r *http.Request) {
	b := h.configAccess(w, r)
	if b == nil {
		return
	}
	dir, err := os.MkdirTemp("", "multica-config-")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not stage configuration.")
		return
	}
	defer os.RemoveAll(dir)
	b.withoutSecrets = r.URL.Query().Get("secrets") != "include"
	options := exporter.Options{OutputDir: filepath.Join(dir, "snapshot"), WithoutSecrets: b.withoutSecrets, WithTeamBridge: r.URL.Query().Get("teambridge") == "true"}
	if r.URL.Query().Get("scope") == "all" {
		err = b.exportAll(options)
	} else {
		_, err = (exporter.Exporter{Backend: b}).Export(options)
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "Cannot export "+configProblem(err, dir))
		return
	}
	data, err := zipConfig(options.OutputDir)
	if errors.Is(err, errConfigSize) {
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not write configuration ZIP.")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="multica.zip"`)
	w.Write(data)
}

func (h *Handler) PlanWorkspaceConfig(w http.ResponseWriter, r *http.Request) {
	h.importWorkspaceConfig(w, r, false)
}

func (h *Handler) ApplyWorkspaceConfig(w http.ResponseWriter, r *http.Request) {
	h.importWorkspaceConfig(w, r, true)
}

func (h *Handler) importWorkspaceConfig(w http.ResponseWriter, r *http.Request, apply bool) {
	b := h.configAccess(w, r)
	if b == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxConfigZip+(1<<20))
	err := r.ParseMultipartForm(1 << 20)
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "Upload a workspace ZIP up to 32 MiB.")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "Missing workspace ZIP.")
		return
	}
	defer file.Close()
	if header.Size > maxConfigZip {
		writeError(w, http.StatusRequestEntityTooLarge, errConfigSize.Error())
		return
	}
	data, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Cannot read workspace ZIP.")
		return
	}
	dir, err := os.MkdirTemp("", "multica-config-")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not stage configuration.")
		return
	}
	defer os.RemoveAll(dir)
	manifest, err := unpackConfig(dir, data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entries, err := workspace.LoadEntries(manifest, b.ws)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "Invalid configuration in "+configProblem(err, dir))
		return
	}
	catalog, err := b.catalog()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Cannot list workspaces.")
		return
	}
	available := make(map[string]backend.Workspace, len(catalog))
	for _, ws := range catalog {
		available[ws.ID] = ws
	}
	plan := configPlan{WorkspaceID: b.ws}
	backends := make([]*configBackend, len(entries))
	// Check every binding before reading any target's state or verifying bots.
	for i, entry := range entries {
		ws, ok := available[entry.ID]
		if !ok {
			writeError(w, http.StatusForbidden, fmt.Sprintf("Workspace %q is unavailable or requires owner or admin access.", entry.Key))
			return
		}
		scope, err := b.scoped(ws.ID)
		if err != nil {
			writeError(w, http.StatusForbidden, "Cannot access workspace "+ws.Slug)
			return
		}
		scope.project = &entries[i].Project
		scope.withoutSecrets = scope.project.WithoutSecrets
		if err = scope.validateConfig(); err != nil {
			writeError(w, http.StatusUnprocessableEntity, ws.Slug+" — "+err.Error())
			return
		}
		backends[i] = scope
		plan.Targets = append(plan.Targets, configTarget{ID: ws.ID, Name: ws.Name, Slug: ws.Slug, OmitSecrets: scope.withoutSecrets, Changes: []configChange{}})
	}
	for i, scope := range backends {
		target := &plan.Targets[i]
		if err = scope.planConfig(target, dir); err != nil {
			writeError(w, http.StatusUnprocessableEntity, target.Slug+" — "+err.Error())
			return
		}
	}
	// Recompute on confirmation. Bind the preview to the actor, target, exact
	// archive and current change list without keeping uploaded credentials.
	digest := sha256.New()
	digest.Write(data)
	json.NewEncoder(digest).Encode(requestUserID(r))
	json.NewEncoder(digest).Encode(plan)
	plan.Review = hex.EncodeToString(digest.Sum(nil))
	if apply {
		if r.PostFormValue("review") != plan.Review {
			writeError(w, http.StatusConflict, "The configuration or plan changed. Review the ZIP again.")
			return
		}
		for i, scope := range backends {
			target := plan.Targets[i]
			if !slices.ContainsFunc(target.Changes, func(c configChange) bool { return c.Action != "noop" }) {
				continue
			}
			completed := 0
			engine := reconcile.Reconciler{Backend: scope}
			if err = engine.Apply(*scope.project, func(decl.Change) { completed++ }); err != nil {
				resource := configProblem(err, dir)
				if completed < len(target.Changes) {
					c := target.Changes[completed]
					resource = fmt.Sprintf("%s %q", c.Kind, c.Name)
				}
				writeError(w, http.StatusUnprocessableEntity, "Could not apply "+resource+" in "+target.Slug+". Earlier changes may have been saved. Review the ZIP again.")
				return
			}
		}
		plan.Applied = true
	}
	writeJSON(w, http.StatusOK, plan)
}

func (b *configBackend) planConfig(target *configTarget, dir string) error {
	b.agentOwners = make(map[string]string)
	engine := reconcile.Reconciler{Backend: b}
	changes, err := engine.Plan(*b.project)
	if err != nil {
		return errors.New("Cannot reconcile " + configProblem(err, dir))
	}
	b.agentChanges = make(map[string][]string)
	// Apply processes bots before projects and autopilots. Keep the preview and
	// failure location in that same order, including unchanged resources.
	slices.SortStableFunc(changes, func(a, b decl.Change) int { return configOrder(a.Kind) - configOrder(b.Kind) })
	for _, c := range changes {
		if c.Kind == "agent" && c.Action != "noop" {
			b.agentChanges[c.Name] = c.Fields
			if slices.Contains(c.Fields, "permission") && b.agentOwners[c.Name] != requestUserID(b.request) {
				return fmt.Errorf("Only the owner can change access to agent %q.", c.Name)
			}
		}
		target.Changes = append(target.Changes, configChange{Kind: c.Kind, Name: c.Name, Action: c.Action, Fields: append([]string{}, c.Fields...)})
	}
	return b.validateAgentChanges()
}

// Engine diagnostics can quote arbitrary YAML and secret JSON values.
// Only surface a resource identity or source path, never the diagnostic.
var configResource = regexp.MustCompile(`(?:TeamBridge bot|runtime selector|agent|skill|squad|project|autopilot|workspace)(?:s named)? "[^"\r\n]+"`)
var configLine = regexp.MustCompile(`line [0-9]+`)

func configProblem(err error, dir string) string {
	message := filepath.ToSlash(err.Error())
	if _, rel, found := strings.Cut(message, filepath.ToSlash(dir)+"/"); found {
		name, _, _ := strings.Cut(rel, ":")
		if line := configLine.FindString(message); line != "" {
			return name + " (" + line + ")"
		}
		return name
	}
	if resource := configResource.FindString(message); resource != "" {
		if strings.HasPrefix(resource, "runtime selector") {
			return resource + " in multica.yaml (expected one matching runtime)"
		}
		if strings.Contains(message, "duplicate") || strings.Contains(message, "multiple") {
			return "duplicate " + resource
		}
		return resource
	}
	if strings.Contains(message, "TeamBridge") {
		return "TeamBridge (check the integration, bot and credentials)"
	}
	return "multica.yaml"
}

func configOrder(kind string) int {
	return slices.Index([]string{"skill", "agent", "squad", "teambridge", "project", "autopilot"}, kind)
}

// Resolve member references before the first write. The declarative format
// preserves member IDs across workspaces, but membership is target-specific.
func (b *configBackend) validateConfig() error {
	checked := map[string]bool{}
	memberExists := func(id string) bool {
		if !checked[id] {
			if _, err := b.h.getWorkspaceMember(b.request.Context(), id, b.ws); err != nil {
				return false
			}
			checked[id] = true
		}
		return true
	}
	for _, s := range b.project.Squads {
		for _, m := range s.Members {
			if m.Type == "member" && !memberExists(m.ID) {
				return fmt.Errorf("Unknown member in squad %q.", s.Name)
			}
		}
	}
	for _, bot := range b.project.TeamBridge {
		// The CLI's accessTokenEnv refers to the user's shell, never the server.
		if bot.AccessTokenEnv != "" {
			return fmt.Errorf("TeamBridge bot %q must use accessTokenFile instead of accessTokenEnv.", bot.Name)
		}
	}
	for _, s := range b.project.Skills {
		files := make([]CreateSkillFileRequest, 0, len(s.Files))
		for _, f := range s.Files {
			if !validateFilePath(f.Path) {
				return fmt.Errorf("Invalid file path for skill %q.", s.Name)
			}
			files = append(files, CreateSkillFileRequest{Path: f.Path, Content: f.Content})
		}
		if err := validateSkillWriteBudget(s.Content, files); err != nil {
			return fmt.Errorf("Skill %q exceeds the file limits.", s.Name)
		}
	}
	for _, a := range b.project.Agents {
		for _, target := range a.InvocationTargets {
			if target.TargetType == "member" && (target.TargetID == nil || !memberExists(*target.TargetID)) {
				return fmt.Errorf("Unknown member in agent %q permissions.", a.Name)
			}
		}
		if utf8.RuneCountInString(a.Description) > maxAgentDescriptionLength || a.MaxConcurrentTasks > 1<<31-1 || validateAgentMaxConcurrentTasks(int32(a.MaxConcurrentTasks)) != nil {
			return fmt.Errorf("Check description and maxConcurrentTasks for agent %q.", a.Name)
		}
	}
	for _, p := range b.project.Projects {
		if p.Lead != nil && p.Lead.Type == "member" && !memberExists(p.Lead.ID) {
			return fmt.Errorf("Unknown lead for project %q.", p.Name)
		}
		if p.Resources == nil {
			continue
		}
		for _, item := range *p.Resources {
			raw, _ := json.Marshal(item.Ref)
			if _, err := validateAndNormalizeResourceRef(item.Type, raw); err != nil {
				return fmt.Errorf("Invalid %s resource in project %q.", item.Type, p.Name)
			}
		}
	}
	for _, a := range b.project.Autopilots {
		if a.Subscribers != nil {
			for _, id := range *a.Subscribers {
				if !memberExists(id) {
					return fmt.Errorf("Unknown subscriber for autopilot %q.", a.Name)
				}
			}
		}
		if a.Triggers == nil {
			continue
		}
		for _, t := range *a.Triggers {
			if t.Kind == "schedule" {
				if _, err := computeNextRun(t.Cron, t.Timezone); err != nil {
					return fmt.Errorf("Invalid schedule for autopilot %q.", a.Name)
				}
			}
		}
	}
	return nil
}

func (b *configBackend) validateAgentChanges() error {
	if len(b.agentChanges) == 0 {
		return nil
	}
	ids, err := reconcile.ResolveRuntimes(b.project.RuntimeSelectors, b.runtimes)
	if err != nil {
		return errors.New("Check runtime selectors in multica.yaml.")
	}
	member, _ := ctxMember(b.request.Context())
	for _, a := range b.project.Agents {
		fields, changed := b.agentChanges[a.Name]
		if !changed || a.Unbound {
			continue
		}
		runtimeID, err := util.ParseUUID(ids[a.RuntimeRef])
		if err != nil {
			return fmt.Errorf("Invalid runtime for agent %q.", a.Name)
		}
		rt, err := b.h.Queries.GetAgentRuntimeForWorkspace(b.request.Context(), db.GetAgentRuntimeForWorkspaceParams{ID: runtimeID, WorkspaceID: member.WorkspaceID})
		if err != nil {
			return fmt.Errorf("Cannot resolve runtime for agent %q.", a.Name)
		}
		if _, exists := b.agentOwners[a.Name]; !exists || slices.Contains(fields, "runtime") {
			if !b.h.canUseRuntimeForAgent(b.request, member, rt) {
				return fmt.Errorf("Cannot use private runtime for agent %q.", a.Name)
			}
		}
		if !a.WithoutSecrets && (agent.ValidateCustomArgs(rt.Provider, a.CustomArgs) != nil || agentsecret.HasMaskedValue(a.CustomArgs)) {
			return fmt.Errorf("Invalid customArgs for agent %q.", a.Name)
		}
		if !agent.IsKnownThinkingValue(rt.Provider, a.ThinkingLevel) ||
			(agent.ThinkingLevelRejectedWithoutModel(rt.Provider) && a.ThinkingLevel != "" && a.ModelID == "") ||
			(a.ServiceTier != nil && !agent.IsKnownServiceTier(rt.Provider, *a.ServiceTier)) {
			return fmt.Errorf("Check model, thinkingLevel and serviceTier for agent %q.", a.Name)
		}
	}
	return nil
}
