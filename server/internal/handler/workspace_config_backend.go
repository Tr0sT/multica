package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/declarative/backend"
	decl "github.com/multica-ai/multica/server/internal/declarative/model"
)

// Dispatch resource operations through the same handlers as the UI. They enforce
// visibility, ownership, runtime access, auditing, validation and events.
// No URL, credentials or command line comes from the archive.
type configBackend struct {
	h              *Handler
	request        *http.Request
	ws             string
	withoutSecrets bool
	project        *decl.Project
	agentOwners    map[string]string
	agentChanges   map[string][]string
	runtimes       []decl.Runtime
}

// Require every supported resource type. A missing capability would otherwise
// silently exclude a collection from the configuration archive.
var (
	_ backend.Backend                   = (*configBackend)(nil)
	_ backend.AgentOperations           = (*configBackend)(nil)
	_ backend.SquadOperations           = (*configBackend)(nil)
	_ backend.ProjectOperations         = (*configBackend)(nil)
	_ backend.AutopilotOperations       = (*configBackend)(nil)
	_ backend.TeamBridgeOperations      = (*configBackend)(nil)
	_ backend.TeamBridgeTokenOperations = (*configBackend)(nil)
)

func (b *configBackend) subrequest(method, query, contentType string, data io.Reader, params ...string) (*http.Request, error) {
	rc := chi.NewRouteContext()
	for i := 0; i < len(params); i += 2 {
		rc.URLParams.Add(params[i], params[i+1])
	}
	ctx := context.WithValue(b.request.Context(), chi.RouteCtxKey, rc)
	req, err := http.NewRequestWithContext(ctx, method, "/"+query, data)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-User-ID", requestUserID(b.request))
	req.Header.Set("X-Workspace-ID", b.ws)
	req.Header.Set("Content-Type", contentType)
	return req, nil
}

func (b *configBackend) call(fn http.HandlerFunc, method, id string, input, out any, params ...string) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	method, query, _ := strings.Cut(method, "?")
	if query != "" {
		query = "?" + query
	}
	req, err := b.subrequest(method, query, "application/json", body, append([]string{"id", id}, params...)...)
	if err != nil {
		return err
	}
	return configResponse(fn, req, out)
}

func configResponse(fn http.HandlerFunc, req *http.Request, out any) error {
	if err := req.Context().Err(); err != nil {
		return err
	}
	response := httptest.NewRecorder()
	fn(response, req)
	if response.Code < 200 || response.Code >= 300 {
		// Response bodies may contain validation input or secrets.
		return fmt.Errorf("resource request failed (HTTP %d)", response.Code)
	}
	if out != nil {
		return json.Unmarshal(response.Body.Bytes(), out)
	}
	return nil
}

func (b *configBackend) ListSkills() (out []decl.Skill, err error) {
	err = b.call(b.h.ListSkills, "GET", "", nil, &out)
	return
}

func (b *configBackend) GetSkill(id string) (out decl.Skill, err error) {
	err = b.call(b.h.GetSkill, "GET?include=content", id, nil, &out)
	return
}

func (b *configBackend) saveSkill(id string, in decl.SkillInput) (decl.Skill, error) {
	data, err := os.ReadFile(in.ContentFile)
	if err != nil {
		return decl.Skill{}, err
	}
	payload := CreateSkillRequest{Name: in.Name, Description: in.Description, Content: string(data)}
	var out decl.Skill
	if id == "" {
		err = b.call(b.h.CreateSkill, "POST", id, payload, &out)
	} else {
		err = b.call(b.h.UpdateSkill, "PUT", id, payload, &out)
	}
	return out, err
}

func (b *configBackend) CreateSkill(in decl.SkillInput) (decl.Skill, error) {
	return b.saveSkill("", in)
}

func (b *configBackend) UpdateSkill(id string, in decl.SkillInput) (decl.Skill, error) {
	return b.saveSkill(id, in)
}

func (b *configBackend) UpsertSkillFile(id string, in decl.SkillFileInput) (decl.SkillFile, error) {
	data, err := os.ReadFile(in.ContentFile)
	if err != nil {
		return decl.SkillFile{}, err
	}
	var out decl.SkillFile
	err = b.call(b.h.UpsertSkillFile, "PUT", id, CreateSkillFileRequest{Path: in.Path, Content: string(data)}, &out)
	return out, err
}

func (b *configBackend) DeleteSkillFile(id, file string) error {
	return b.call(b.h.DeleteSkillFile, "DELETE", id, nil, nil, "fileId", file)
}

func (b *configBackend) ListRuntimes() (out []decl.Runtime, err error) {
	err = b.call(b.h.ListAgentRuntimes, "GET", "", nil, &out)
	b.runtimes = out
	return
}

func (b *configBackend) ListAgents() (out []decl.Agent, err error) {
	err = b.call(b.h.ListAgents, "GET?include_archived=true", "", nil, &out)
	return
}

func (b *configBackend) GetAgent(id string) (decl.Agent, error) {
	var out struct {
		decl.Agent
		OwnerID      string `json:"owner_id"`
		ArgsRedacted bool   `json:"custom_args_redacted"`
	}
	err := b.call(b.h.GetAgent, "GET", id, nil, &out)
	if err == nil && !b.withoutSecrets && out.ArgsRedacted {
		return decl.Agent{}, fmt.Errorf("agent %q has redacted arguments", out.Name)
	}
	if b.agentOwners != nil {
		b.agentOwners[out.Name] = out.OwnerID
	}
	return out.Agent, err
}

func (b *configBackend) ListAgentSkills(id string) (out []decl.SkillSummary, err error) {
	err = b.call(b.h.ListAgentSkills, "GET", id, nil, &out)
	return
}

func (b *configBackend) SetAgentSkills(id string, ids []string) error {
	return b.call(b.h.SetAgentSkills, "PUT", id, SetAgentSkillsRequest{SkillIDs: ids}, nil)
}

func (b *configBackend) GetAgentEnv(id string) (map[string]string, error) {
	// Comparisons do not reveal values to the user or create audit events.
	if b.project != nil {
		req, err := b.subrequest("GET", "", "", nil, "id", id)
		if err != nil {
			return nil, err
		}
		a, _, ok := b.h.authorizeAgentEnv(httptest.NewRecorder(), req)
		if !ok {
			return nil, fmt.Errorf("cannot compare agent environment")
		}
		return b.h.agentCustomEnv(a)
	}
	var out AgentEnvResponse
	err := b.call(b.h.GetAgentEnv, "GET", id, nil, &out)
	return out.CustomEnv, err
}

func (b *configBackend) SetAgentEnv(id, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var in UpdateAgentEnvRequest
	if err = json.Unmarshal(data, &in.CustomEnv); err != nil {
		return err
	}
	return b.call(b.h.UpdateAgentEnv, "PUT", id, in, nil)
}

func (b *configBackend) ArchiveAgent(id string) error {
	return b.call(b.h.ArchiveAgent, "POST", id, nil, nil)
}

func (b *configBackend) RestoreAgent(id string) error {
	return b.call(b.h.RestoreAgent, "POST", id, nil, nil)
}

func (b *configBackend) CreateAgent(in decl.AgentInput) (decl.Agent, error) {
	return b.saveAgent("", in)
}

func (b *configBackend) UpdateAgent(id string, in decl.AgentInput) (decl.Agent, error) {
	return b.saveAgent(id, in)
}

func (b *configBackend) saveAgent(id string, in decl.AgentInput) (decl.Agent, error) {
	// Only send changed fields. In particular, resending a runtime binding
	// rechecks private access and can reset provider-specific settings.
	changed := func(field string) bool {
		return id == "" || slices.Contains(b.agentChanges[in.Name], field)
	}
	body := map[string]any{"name": in.Name}
	if changed("description") {
		body["description"] = in.Description
	}
	if changed("instructions") {
		body["instructions"] = in.Instructions
	}
	if changed("runtime") && in.RuntimeID != "" {
		body["runtime_id"] = in.RuntimeID
	}
	if changed("model") {
		body["model"] = in.Model
	}
	if changed("thinkingLevel") {
		body["thinking_level"] = in.ThinkingLevel
	}
	if changed("maxConcurrentTasks") {
		body["max_concurrent_tasks"] = in.MaxConcurrentTasks
	}
	if changed("permission") {
		body["permission_mode"] = in.PermissionMode
		body["invocation_targets"] = in.InvocationTargets
	}
	if changed("serviceTier") && in.ServiceTier != nil {
		body["service_tier"] = *in.ServiceTier
	}
	if !in.WithoutSecrets {
		if changed("runtimeConfig") {
			body["runtime_config"] = in.RuntimeConfig
		}
		if changed("customArgs") {
			body["custom_args"] = append([]string{}, in.CustomArgs...)
		}
		if changed("mcpConfig") && in.ManageMCPConfig {
			data, err := os.ReadFile(in.MCPConfigFile)
			if err != nil {
				return decl.Agent{}, err
			}
			body["mcp_config"] = json.RawMessage(data)
		}
	}
	var out decl.Agent
	var err error
	if id == "" {
		err = b.call(b.h.CreateAgent, "POST", id, body, &out)
	} else {
		err = b.call(b.h.UpdateAgent, "PUT", id, body, &out)
	}
	return out, err
}

func (b *configBackend) ListSquads() (out []decl.Squad, err error) {
	err = b.call(b.h.ListSquads, "GET", "", nil, &out)
	return
}

func (b *configBackend) GetSquad(id string) (out decl.Squad, err error) {
	err = b.call(b.h.GetSquad, "GET", id, nil, &out)
	return
}

func (b *configBackend) CreateSquad(in decl.SquadInput) (out decl.Squad, err error) {
	err = b.call(b.h.CreateSquad, "POST", "", map[string]string{"name": in.Name, "description": in.Description, "leader_id": in.LeaderID}, &out)
	return
}

func (b *configBackend) UpdateSquad(id string, in decl.SquadInput, fields []string) (out decl.Squad, err error) {
	body := map[string]string{}
	if slices.Contains(fields, "description") {
		body["description"] = in.Description
	}
	if slices.Contains(fields, "instructions") {
		body["instructions"] = in.Instructions
	}
	if slices.Contains(fields, "leader") {
		body["leader_id"] = in.LeaderID
	}
	err = b.call(b.h.UpdateSquad, "PUT", id, body, &out)
	return
}

func (b *configBackend) ListSquadMembers(id string) (out []decl.SquadMember, err error) {
	err = b.call(b.h.ListSquadMembers, "GET", id, nil, &out)
	return
}

func (b *configBackend) AddSquadMember(id string, m decl.SquadMember) error {
	return b.call(b.h.AddSquadMember, "POST", id, m, nil)
}

func (b *configBackend) SetSquadMemberRole(id string, m decl.SquadMember) error {
	return b.call(b.h.UpdateSquadMemberRole, "PATCH", id, m, nil)
}

func (b *configBackend) RemoveSquadMember(id string, m decl.SquadMember) error {
	return b.call(b.h.RemoveSquadMember, "DELETE", id, m, nil)
}
