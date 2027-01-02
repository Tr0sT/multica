package handler

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestBuilderChatAttachmentDelivery(t *testing.T) {
	_, runtimeID, daemonID := createRuntimeGuardAgent(t, context.Background())
	session := newBuilderSession(t)
	if w := switchBuilderRuntime(t, session.SessionID, runtimeID); w.Code != http.StatusOK {
		t.Fatalf("switch builder runtime: %d %s", w.Code, w.Body.String())
	}
	previous := testHandler.Storage
	testHandler.Storage = &mockStorageNoCdn{}
	t.Cleanup(func() { testHandler.Storage = previous })

	image := makeLargeTestPNG(t, 32, 16)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "workflow.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(image); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("chat_session_id", session.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
	upload.Header.Set("Content-Type", writer.FormDataContentType())
	upload.Header.Set("X-User-ID", testUserID)
	upload.Header.Set("X-Workspace-ID", testWorkspaceID)
	var file AttachmentResponse
	testutil.Call(t, testHandler.UploadFile, upload).Want(http.StatusOK).JSON(&file)

	content := "MULTICA_AGENT_BUILDER_INPUT\n" + `{"user_request":"Use ![workflow](` + file.MarkdownURL + `)","current_draft":{"name":"Reviewer"}}`
	send := newRequest(http.MethodPost, "/api/chat/sessions/"+session.SessionID+"/messages", map[string]any{
		"content": content, "attachment_ids": []string{file.ID},
	})
	send = withChatTestWorkspaceCtx(t, withURLParam(send, "sessionId", session.SessionID))
	var sent SendChatMessageResponse
	testutil.Call(t, testHandler.SendChatMessage, send).Want(http.StatusCreated).JSON(&sent)
	if len(sent.AttachmentIDs) != 1 || sent.AttachmentIDs[0] != file.ID {
		t.Fatalf("bound ids = %v, want %s", sent.AttachmentIDs, file.ID)
	}
	history := fetchChatMessagesPageForTest(t, session.SessionID, nil).Messages
	if len(history) != 1 || history[0].Content != content || len(history[0].Attachments) != 1 || history[0].Attachments[0].ID != file.ID {
		t.Fatalf("unexpected builder history: %+v", history)
	}
	// The Builder owner can read all transcript projections, but workspace
	// admin inspection cannot expose another member's hidden system chat.
	admin := dbfx.User(t, "Builder inspection admin", "builder-inspection-admin@test.invalid")
	dbfx.Member(t, testWorkspaceID, admin, "admin")
	for _, read := range []http.HandlerFunc{testHandler.GetChatSession, testHandler.ListChatMessages, testHandler.ListChatMessagesPage, testHandler.GetPendingChatTask} {
		for _, viewer := range []string{testUserID, admin} {
			req := chatPendingCtxAs(t, newRequestAs(viewer, http.MethodGet, "/api/chat/sessions/"+session.SessionID, nil), viewer)
			want := http.StatusOK
			if viewer == admin {
				want = http.StatusNotFound
			}
			testutil.Call(t, read, testutil.WithURLParams(req, "sessionId", session.SessionID)).Want(want)
		}
	}
	var claim claimAttachmentsResponse
	claimForRuntimeExpecting(t, testHandler, runtimeID, daemonID, http.StatusOK).JSON(&claim)
	if claim.Task == nil || claim.Task.ChatMessage != content || len(claim.Task.ChatMessageAttachments) != 1 ||
		claim.Task.ChatMessageAttachments[0].ID != file.ID || claim.Task.ChatMessageAttachments[0].Filename != file.Filename {
		t.Fatalf("unexpected builder claim: %+v", claim.Task)
	}
}
