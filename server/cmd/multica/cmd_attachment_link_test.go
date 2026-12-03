package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/mattermostfile"
)

func TestAttachmentLinkStreamsPrivatelyToConfiguredServerWithoutOverwriting(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Path != "/api/mattermost/files/download" || r.URL.Query().Get("ticket") != "private-ticket" {
			t.Error("link download leaked credentials or used the wrong endpoint")
		}
		w.Header().Set("Content-Disposition", `attachment; filename="../clip.mp4"`)
		_, _ = io.WriteString(w, "video bytes")
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	cmd := newAttachmentDownloadTestCmd()
	cmd.SetContext(t.Context())
	dir := filepath.Join(t.TempDir(), "downloads")
	_ = cmd.Flags().Set("output-dir", dir)
	var out bytes.Buffer
	cmd.SetOut(&out)
	link := "https://public-multica.test/api/mattermost/files/download?ticket=private-ticket"
	if err := runAttachmentDownload(cmd, []string{link}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "clip.mp4"))
	if err != nil || string(data) != "video bytes" || strings.Contains(out.String(), "private-ticket") || !strings.Contains(out.String(), `"filename": "clip.mp4"`) {
		t.Fatalf("download failed: %s, %v", out.String(), err)
	}
	info, _ := os.Stat(filepath.Join(dir, "clip.mp4"))
	if info.Mode().Perm() != 0o600 {
		t.Fatal("download is readable by other users")
	}
	if err := runAttachmentDownload(cmd, []string{link}); err == nil {
		t.Fatal("existing file was overwritten")
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatal("temporary downloads were left behind")
	}
}

func TestAttachmentLinkRejectsRedirectsAndTruncatedDownloads(t *testing.T) {
	for _, status := range []int{http.StatusGone, http.StatusFound, http.StatusOK} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/mattermost/files/download" {
					t.Error("download followed a redirect")
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Location", "/redirect-target")
				w.Header().Set("Content-Disposition", `attachment; filename="video.mp4"`)
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, "short")
			}))
			defer srv.Close()
			cmd := newAttachmentDownloadTestCmd()
			cmd.SetContext(t.Context())
			dir := t.TempDir()
			_ = cmd.Flags().Set("output-dir", dir)
			client := &cli.APIClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
			err := downloadMattermostFileLink(cmd, client, srv.URL+"/api/mattermost/files/download?ticket=never-print-me")
			if err == nil || strings.Contains(err.Error(), "never-print-me") {
				t.Fatalf("failed download was accepted or leaked its link: %v", err)
			}
			files, _ := os.ReadDir(dir)
			if len(files) != 0 {
				t.Fatal("failed download left a partial file")
			}
		})
	}
}

func TestAttachmentDownloadSelectsExactRunLink(t *testing.T) {
	// Percent escaping makes a decode/re-encode observable on the wire.
	ticket := strings.Repeat("aB09_-", 96) + "-Z"
	rawQuery := "ticket=" + ticket[:576] + "%2dZ"
	base := "https://public-multica.test/api/mattermost/files/download?"
	chosen := base + rawQuery
	ref := mattermostfile.Ref(chosen)
	other := base + "ticket=another-file"
	entry := func(link string) map[string]string {
		return map[string]string{"download_url": link, "download_ref": mattermostfile.Ref(link)}
	}
	history, _ := json.Marshal([]any{map[string]any{"files": []any{entry(chosen)}}})
	// Even a second entry naming the chosen handle cannot substitute a different URL.
	current, _ := json.Marshal([]any{entry(other), map[string]string{"download_ref": ref, "download_url": other}})
	input := "<mattermost_history>\n" + string(history) + "\n</mattermost_history>\n\ninspect the screenshot\n<mattermost_attachments>\n" + string(current) + "\n</mattermost_attachments>"
	path, err := mattermostfile.WriteCatalog(t.TempDir(), input)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(mattermostfile.CatalogEnv, path)
	calls := 0
	want := []byte{0x89, 'P', 'N', 'G', 0x00, 0xff}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/mattermost/files/download" || r.URL.RawQuery != rawQuery || r.URL.Query().Get("ticket") != ticket || r.Header.Get("Authorization") != "" {
			t.Error("selected file request changed the ticket, endpoint or credentials")
		}
		if calls == 2 {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="screen.png"`)
		_, _ = w.Write(want)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	cmd := newAttachmentDownloadTestCmd()
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	dir := t.TempDir()
	_ = cmd.Flags().Set("output-dir", dir)
	if err := runAttachmentDownload(cmd, []string{ref}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "screen.png"))
	if err != nil || !bytes.Equal(got, want) || strings.Contains(out.String(), "ticket") {
		t.Fatal("selected download lost bytes or exposed a ticket")
	}
	dir = t.TempDir()
	_ = cmd.Flags().Set("output-dir", dir)
	if err := runAttachmentDownload(cmd, []string{ref}); err == nil || !strings.Contains(err.Error(), "HTTP 410") {
		t.Fatalf("revoked reference error = %v", err)
	}
	if err := runAttachmentDownload(cmd, []string{mattermostfile.Ref("absent")}); err == nil {
		t.Fatal("resolved a reference outside the run input")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 || calls != 2 {
		t.Fatal("failed selection fetched another file or wrote partial output")
	}
}
