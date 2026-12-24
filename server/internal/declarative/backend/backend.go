// Package backend defines the operations that the workspace configuration engine uses.
package backend

import "github.com/multica-ai/multica/server/internal/declarative/model"

// TeamBridgeOperations is needed only for snapshots that include TeamBridge.
type TeamBridgeOperations interface {
	ListTeamBridgeInstallations() ([]model.TeamBridgeInstallation, error)
	DownloadTeamBridgeImage(string) (model.TeamBridgeImage, error)
	UploadTeamBridgeImage(model.TeamBridgeImage) (string, error)
	VerifyTeamBridgeBot(model.TeamBridgeBotInput, string, []model.TeamBridgeAllowedUser) error
	InstallTeamBridgeBot(string, model.TeamBridgeBotInput) (model.TeamBridgeInstallation, error)
	UpdateTeamBridgeBot(string, model.TeamBridgeBotInput) error
	RevokeTeamBridgeBot(string) error
}

// TeamBridgeTokenOperations is required only when a bot token is managed.
type TeamBridgeTokenOperations interface {
	ExportTeamBridgeToken(installationID string) (string, error)
	ImportTeamBridgeToken(installationID, token string) error
}

type Backend interface {
	ListSkills() ([]model.Skill, error)
	GetSkill(skillID string) (model.Skill, error)
	CreateSkill(input model.SkillInput) (model.Skill, error)
	UpdateSkill(skillID string, input model.SkillInput) (model.Skill, error)
	UpsertSkillFile(skillID string, input model.SkillFileInput) (model.SkillFile, error)
	DeleteSkillFile(skillID, fileID string) error

	ListAgents() ([]model.Agent, error)
	GetAgent(agentID string) (model.Agent, error)
	ListAgentSkills(agentID string) ([]model.SkillSummary, error)
	CreateAgent(input model.AgentInput) (model.Agent, error)
	UpdateAgent(agentID string, input model.AgentInput) (model.Agent, error)
	SetAgentSkills(agentID string, skillIDs []string) error

	ListRuntimes() ([]model.Runtime, error)
}

type AgentOperations interface {
	GetAgentEnv(agentID string) (map[string]string, error)
	SetAgentEnv(agentID, file string) error
	ArchiveAgent(agentID string) error
	RestoreAgent(agentID string) error
}

type SquadOperations interface {
	ListSquads() ([]model.Squad, error)
	GetSquad(squadID string) (model.Squad, error)
	CreateSquad(input model.SquadInput) (model.Squad, error)
	UpdateSquad(squadID string, input model.SquadInput, fields []string) (model.Squad, error)
	ListSquadMembers(squadID string) ([]model.SquadMember, error)
	AddSquadMember(squadID string, member model.SquadMember) error
	SetSquadMemberRole(squadID string, member model.SquadMember) error
	RemoveSquadMember(squadID string, member model.SquadMember) error
}

// WorkspaceMCPReader exposes metadata only. Stored library entries are write-only
// in Multica and cannot be reconstructed by an exporter.
type WorkspaceMCPReader interface {
	ListWorkspaceMCPServers() ([]model.WorkspaceMCPServer, error)
}

// Optional capabilities keep older mock/backends usable for agent-only projects.
type ProjectOperations interface {
	ListProjects() ([]model.WorkspaceProject, error)
	GetProject(string) (model.WorkspaceProject, error)
	CreateProject(model.ProjectInput) (model.WorkspaceProject, error)
	UpdateProject(string, model.ProjectInput, []string) (model.WorkspaceProject, error)
	ListProjectResources(string) ([]model.ProjectResource, error)
	AddProjectResource(string, model.ProjectResourceSpec) (model.ProjectResource, error)
	UpdateProjectResource(string, string, model.ProjectResourceSpec) error
	RemoveProjectResource(string, string) error
}
type AutopilotOperations interface {
	ListAutopilots() ([]model.Autopilot, error)
	GetAutopilot(string) (model.AutopilotDetail, error)
	CreateAutopilot(model.AutopilotInput) (model.Autopilot, error)
	UpdateAutopilot(string, model.AutopilotInput, []string) error
	AddAutopilotTrigger(string, model.AutopilotTriggerSpec) (model.AutopilotTrigger, error)
	UpdateAutopilotTrigger(string, string, model.AutopilotTriggerSpec) error
	DeleteAutopilotTrigger(string, string) error
}

type Workspace struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type WorkspaceLister interface {
	ListWorkspaces() ([]Workspace, error)
}
