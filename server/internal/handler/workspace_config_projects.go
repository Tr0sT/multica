package handler

import (
	"errors"
	"slices"

	decl "github.com/multica-ai/multica/server/internal/declarative/model"
)

func (b *configBackend) ListProjects() ([]decl.WorkspaceProject, error) {
	var out struct {
		Projects []decl.WorkspaceProject
		Total    int
	}
	err := b.call(b.h.ListProjects, "GET", "", nil, &out)
	if err == nil && out.Total != len(out.Projects) {
		return nil, errors.New("incomplete project list")
	}
	return out.Projects, err
}

func (b *configBackend) GetProject(id string) (out decl.WorkspaceProject, err error) {
	err = b.call(b.h.GetProject, "GET", id, nil, &out)
	return
}

func (b *configBackend) CreateProject(in decl.ProjectInput) (decl.WorkspaceProject, error) {
	return b.UpdateProject("", in, []string{"description", "status", "icon", "startDate", "dueDate", "lead"})
}

func (b *configBackend) UpdateProject(id string, in decl.ProjectInput, fields []string) (out decl.WorkspaceProject, err error) {
	body := map[string]any{"title": in.Title}
	for _, f := range fields {
		switch f {
		case "description":
			body["description"] = in.Description
		case "status":
			body["status"] = in.Status
		case "icon":
			body["icon"] = in.Icon
		case "startDate":
			body["start_date"] = in.StartDate
		case "dueDate":
			body["due_date"] = in.DueDate
		case "lead":
			if in.LeadID != "" {
				for _, p := range b.project.Projects {
					if p.Name == in.Title && p.Lead != nil {
						body["lead_type"] = p.Lead.Type
						body["lead_id"] = in.LeadID
						break
					}
				}
			}
		}
	}
	if id == "" {
		err = b.call(b.h.CreateProject, "POST", "", body, &out)
	} else {
		err = b.call(b.h.UpdateProject, "PUT", id, body, &out)
	}
	return
}

func (b *configBackend) ListProjectResources(id string) ([]decl.ProjectResource, error) {
	var out struct{ Resources []decl.ProjectResource }
	err := b.call(b.h.ListProjectResources, "GET", id, nil, &out)
	return out.Resources, err
}

func (b *configBackend) AddProjectResource(id string, in decl.ProjectResourceSpec) (out decl.ProjectResource, err error) {
	err = b.call(b.h.CreateProjectResource, "POST", id, map[string]any{"resource_type": in.Type, "resource_ref": in.Ref, "label": in.Label, "position": in.Position}, &out)
	return
}

func (b *configBackend) UpdateProjectResource(id, child string, in decl.ProjectResourceSpec) error {
	return b.call(b.h.UpdateProjectResource, "PUT", id, map[string]any{"resource_ref": in.Ref, "label": in.Label, "position": in.Position}, nil, "resourceId", child)
}

func (b *configBackend) RemoveProjectResource(id, child string) error {
	return b.call(b.h.DeleteProjectResource, "DELETE", id, nil, nil, "resourceId", child)
}

func (b *configBackend) ListAutopilots() ([]decl.Autopilot, error) {
	var out struct{ Autopilots []decl.Autopilot }
	err := b.call(b.h.ListAutopilots, "GET", "", nil, &out)
	return out.Autopilots, err
}

func (b *configBackend) GetAutopilot(id string) (out decl.AutopilotDetail, err error) {
	err = b.call(b.h.GetAutopilot, "GET", id, nil, &out)
	return
}

func configAutopilotBody(in decl.AutopilotInput, fields []string) map[string]any {
	body := map[string]any{}
	if slices.Contains(fields, "description") {
		body["description"] = in.Description
	}
	if slices.Contains(fields, "agent") {
		body["assignee_type"] = "agent"
		body["assignee_id"] = in.AgentID
	}
	if slices.Contains(fields, "project") {
		if in.ProjectID != "" {
			body["project_id"] = in.ProjectID
		} else {
			body["project_id"] = nil
		}
	}
	if slices.Contains(fields, "status") {
		body["status"] = in.Status
	}
	if slices.Contains(fields, "mode") {
		body["execution_mode"] = in.Mode
	}
	if slices.Contains(fields, "issueTitleTemplate") {
		body["issue_title_template"] = in.IssueTitleTemplate
	}
	if slices.Contains(fields, "subscribers") && in.Subscribers != nil {
		members := []SubscriberInput{}
		for _, id := range *in.Subscribers {
			members = append(members, SubscriberInput{UserType: "member", UserID: id})
		}
		body["subscribers"] = members
	}
	return body
}

func (b *configBackend) CreateAutopilot(in decl.AutopilotInput) (out decl.Autopilot, err error) {
	body := configAutopilotBody(in, []string{"description", "agent", "project", "mode", "issueTitleTemplate", "subscribers"})
	body["title"] = in.Title
	err = b.call(b.h.CreateAutopilot, "POST", "", body, &out)
	return
}

func (b *configBackend) UpdateAutopilot(id string, in decl.AutopilotInput, fields []string) error {
	return b.call(b.h.UpdateAutopilot, "PATCH", id, configAutopilotBody(in, fields), nil)
}

func configTriggerBody(in decl.AutopilotTriggerSpec) map[string]any {
	body := map[string]any{"label": in.Label}
	if in.Kind == "schedule" {
		body["cron_expression"] = in.Cron
		body["timezone"] = in.Timezone
	}
	return body
}

func (b *configBackend) AddAutopilotTrigger(id string, in decl.AutopilotTriggerSpec) (out decl.AutopilotTrigger, err error) {
	body := configTriggerBody(in)
	body["kind"] = in.Kind
	err = b.call(b.h.CreateAutopilotTrigger, "POST", id, body, &out)
	return
}

func (b *configBackend) UpdateAutopilotTrigger(id, child string, in decl.AutopilotTriggerSpec) error {
	body := configTriggerBody(in)
	body["enabled"] = in.Enabled
	return b.call(b.h.UpdateAutopilotTrigger, "PATCH", id, body, nil, "triggerId", child)
}

func (b *configBackend) DeleteAutopilotTrigger(id, child string) error {
	return b.call(b.h.DeleteAutopilotTrigger, "DELETE", id, nil, nil, "triggerId", child)
}
