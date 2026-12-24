package handler

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"

	decl "github.com/multica-ai/multica/server/internal/declarative/model"
	"github.com/multica-ai/multica/server/internal/integrations/mattermost"
)

func (b *configBackend) ListTeamBridgeInstallations() ([]decl.TeamBridgeInstallation, error) {
	if b.h.MattermostInstall == nil {
		return nil, errors.New("TeamBridge is not configured")
	}
	var out struct {
		Installations []MattermostInstallationResponse
	}
	if err := b.call(b.h.ListMattermostInstallations, "GET", b.ws, nil, &out); err != nil {
		return nil, err
	}
	items := make([]decl.TeamBridgeInstallation, 0, len(out.Installations))
	for _, v := range out.Installations {
		mode := string(v.AttachmentMode)
		i := decl.TeamBridgeInstallation{
			ID: v.ID, WorkspaceID: v.WorkspaceID, AgentID: v.AgentID,
			ServerURL: v.ServerURL, BotUserID: v.BotUserID, BotUsername: v.BotUsername,
			Status: v.Status, InstallerUserID: v.InstallerUserID, InstalledAt: v.InstalledAt,
			CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
			AccessMode: string(v.AccessMode), AttachmentMode: &mode,
		}
		i.Context.Mode = v.Context.Mode
		i.Context.LookbackHours = v.Context.LookbackHours
		if v.Context.ExtendedLookbackHours != nil {
			i.Context.Mode = "channel"
			i.Context.LookbackHours = *v.Context.ExtendedLookbackHours
		}
		i.DeniedReply.Mode = v.DeniedReply.Mode
		i.DeniedReply.Text = v.DeniedReply.Text
		i.DeniedReply.ImageAttachmentIDs = v.DeniedReply.ImageAttachmentIDs
		if v.DeniedReply.Mode == "image" {
			i.DeniedReply.Mode = "images"
			i.DeniedReply.ImageAttachmentIDs = []string{v.DeniedReply.ImageAttachmentID}
		}
		for _, u := range v.AllowedUsers {
			i.AllowedUsers = append(i.AllowedUsers, decl.TeamBridgeAllowedUser(u))
		}
		items = append(items, i)
	}
	return items, nil
}

func (b *configBackend) VerifyTeamBridgeBot(in decl.TeamBridgeBotInput, botID string, users []decl.TeamBridgeAllowedUser) error {
	expected := make([]mattermost.AllowedUser, 0, len(users))
	for _, u := range users {
		expected = append(expected, mattermost.AllowedUser(u))
	}
	return b.h.MattermostInstall.VerifyAccounts(b.request.Context(), in.ServerURL, in.AccessToken, botID, expected)
}

func configBotBody(in decl.TeamBridgeBotInput) map[string]any {
	body := map[string]any{"context": in.Context, "access_mode": in.AccessMode, "denied_reply": in.DeniedReply}
	if in.AttachmentMode != nil {
		body["attachment_mode"] = *in.AttachmentMode
	}
	if in.AccessMode == "allowlist" {
		body["allowed_usernames"] = append([]string{}, in.AllowedUsernames...)
	}
	return body
}

func (b *configBackend) InstallTeamBridgeBot(agent string, in decl.TeamBridgeBotInput) (out decl.TeamBridgeInstallation, err error) {
	body := configBotBody(in)
	body["server_url"] = in.ServerURL
	body["access_token"] = in.AccessToken
	err = b.call(b.h.RegisterMattermostBot, "POST?agent_id="+url.QueryEscape(agent), b.ws, body, &out)
	return
}

func (b *configBackend) UpdateTeamBridgeBot(id string, in decl.TeamBridgeBotInput) error {
	return b.call(b.h.UpdateMattermostInstallation, "PATCH", b.ws, configBotBody(in), nil, "installationId", id)
}

func (b *configBackend) RevokeTeamBridgeBot(id string) error {
	return b.call(b.h.RevokeMattermostInstallation, "DELETE", b.ws, nil, nil, "installationId", id)
}

func (b *configBackend) ExportTeamBridgeToken(id string) (string, error) {
	var out struct {
		Token string `json:"access_token"`
	}
	err := b.call(b.h.ExportMattermostToken, "GET", b.ws, nil, &out, "installationId", id)
	return out.Token, err
}

func (b *configBackend) ImportTeamBridgeToken(id, token string) error {
	return b.call(b.h.ImportMattermostToken, "PUT", b.ws, map[string]string{"access_token": token}, nil, "installationId", id)
}

func (b *configBackend) DownloadTeamBridgeImage(id string) (decl.TeamBridgeImage, error) {
	req, err := b.subrequest("GET", "", "", nil, "id", id)
	if err != nil {
		return decl.TeamBridgeImage{}, err
	}
	att, ok := b.h.loadAttachmentForRequest(httptest.NewRecorder(), req)
	if !ok || b.h.Storage == nil {
		return decl.TeamBridgeImage{}, errors.New("TeamBridge image unavailable")
	}
	reader, err := b.h.Storage.GetReader(req.Context(), b.h.Storage.KeyFromURL(att.Url))
	if err != nil {
		return decl.TeamBridgeImage{}, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, decl.MaxTeamBridgeImageBytes+1))
	if err != nil || len(data) > decl.MaxTeamBridgeImageBytes {
		return decl.TeamBridgeImage{}, errors.New("invalid TeamBridge image")
	}
	return decl.TeamBridgeImage{Filename: att.Filename, ContentType: http.DetectContentType(data), Data: data}, nil
}

func (b *configBackend) UploadTeamBridgeImage(image decl.TeamBridgeImage) (string, error) {
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	file, err := writer.CreateFormFile("file", image.Filename)
	if err != nil {
		return "", err
	}
	if _, err = file.Write(image.Data); err != nil {
		return "", err
	}
	if err = writer.Close(); err != nil {
		return "", err
	}
	req, err := b.subrequest("POST", "", writer.FormDataContentType(), &data)
	if err != nil {
		return "", err
	}
	var out AttachmentResponse
	err = configResponse(b.h.UploadFile, req, &out)
	return out.ID, err
}
