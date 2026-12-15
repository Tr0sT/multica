// Package embedded exposes the pinned multica-declarative engine to Multica.
// Upstream currently ships its Go API under internal/. Keep this small adapter
// in the upstream module namespace so the server and CLI run the same code.
package embedded

import (
	"github.com/Tr0sT/multica-declarative/internal/backend"
	"github.com/Tr0sT/multica-declarative/internal/config"
	"github.com/Tr0sT/multica-declarative/internal/exporter"
	"github.com/Tr0sT/multica-declarative/internal/model"
	"github.com/Tr0sT/multica-declarative/internal/reconcile"
	"github.com/Tr0sT/multica-declarative/internal/workspace"
)

// Require all capabilities at compile time. Upstream discovers optional
// collections via type assertions and would otherwise silently skip them.
type Backend interface {
	backend.Backend
	backend.AgentOperations
	backend.SquadOperations
	backend.ProjectOperations
	backend.AutopilotOperations
	backend.TeamBridgeOperations
	backend.TeamBridgeTokenOperations
}

type (
	Exporter               = exporter.Exporter
	Options                = exporter.Options
	Reconciler             = reconcile.Reconciler
	Project                = model.Project
	Change                 = model.Change
	Skill                  = model.Skill
	SkillInput             = model.SkillInput
	SkillFile              = model.SkillFile
	SkillFileInput         = model.SkillFileInput
	SkillSummary           = model.SkillSummary
	Agent                  = model.Agent
	AgentInput             = model.AgentInput
	Runtime                = model.Runtime
	Squad                  = model.Squad
	SquadInput             = model.SquadInput
	SquadMember            = model.SquadMember
	WorkspaceProject       = model.WorkspaceProject
	ProjectInput           = model.ProjectInput
	ProjectResource        = model.ProjectResource
	ProjectResourceSpec    = model.ProjectResourceSpec
	Autopilot              = model.Autopilot
	AutopilotDetail        = model.AutopilotDetail
	AutopilotInput         = model.AutopilotInput
	AutopilotTrigger       = model.AutopilotTrigger
	AutopilotTriggerSpec   = model.AutopilotTriggerSpec
	TeamBridgeInstallation = model.TeamBridgeInstallation
	TeamBridgeBotInput     = model.TeamBridgeBotInput
	TeamBridgeImage        = model.TeamBridgeImage
	TeamBridgeAllowedUser  = model.TeamBridgeAllowedUser
)

const MaxTeamBridgeImageBytes = model.MaxTeamBridgeImageBytes

func Load(path string) (Project, error) {
	return config.Load(path)
}

func ResolveRuntimes(project Project, runtimes []Runtime) (map[string]string, error) {
	return reconcile.ResolveRuntimes(project.RuntimeSelectors, runtimes)
}

type Workspace = backend.Workspace
type Entry = workspace.Entry

type Catalog []Workspace

func (c Catalog) ListWorkspaces() ([]Workspace, error) { return c, nil }

func ExportAll(options Options, catalog Catalog, backends map[string]Backend) error {
	e := exporter.WorkspaceExporter{Catalog: catalog, BackendFor: func(id string) backend.Backend { return backends[id] }}
	_, err := e.Export(options)
	return err
}

// LoadEntries never inspects the parent of the uploaded root. Only a
// workspace-set manifest can route writes outside the current workspace.
func LoadEntries(path, currentID string) ([]Entry, error) {
	manifest, err := workspace.Read(path)
	if err != nil {
		return nil, err
	}
	if manifest == nil {
		project, err := Load(path)
		if err != nil {
			return nil, err
		}
		return []Entry{{ID: currentID, Project: project, ConfigPath: path}}, nil
	}
	set, err := workspace.Load(path, config.LoadOptions{})
	if err != nil {
		return nil, err
	}
	return set.Entries, nil
}
