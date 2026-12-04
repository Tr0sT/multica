// Package mattermostfile shares run-local download references between the
// Mattermost adapter, the daemon that receives its input, and the task CLI.
package mattermostfile

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const CatalogEnv = "MULTICA_MATTERMOST_FILE_CATALOG"
const RefPrefix = "mm-"

// Ref identifies the exact capability, including its expiry. Reusing an old
// handle in a resumed conversation cannot select a different grant.
func Ref(link string) string {
	sum := sha256.Sum256([]byte(link))
	return RefPrefix + base64.RawURLEncoding.EncodeToString(sum[:12])
}

type reference struct {
	DownloadURL string `json:"download_url"`
	DownloadRef string `json:"download_ref"`
}

// WriteCatalog indexes the adapter's JSON arrays in the sealed chat input.
// Historical text and filenames are JSON strings, never sources of references.
func WriteCatalog(dir, message string) (string, error) {
	links := make(map[string]string)
	lines := strings.Split(message, "\n")
	for i, line := range lines {
		if i+2 >= len(lines) {
			break
		}
		var refs []reference
		switch {
		case line == "<mattermost_attachments>" && lines[i+2] == "</mattermost_attachments>":
			if json.Unmarshal([]byte(lines[i+1]), &refs) != nil {
				continue
			}
		case line == "<mattermost_history>" && lines[i+2] == "</mattermost_history>":
			var entries []struct {
				Files []reference `json:"files"`
			}
			if json.Unmarshal([]byte(lines[i+1]), &entries) != nil {
				continue
			}
			for _, entry := range entries {
				refs = append(refs, entry.Files...)
			}
		default:
			continue
		}
		for _, ref := range refs {
			if ref.DownloadURL != "" && ref.DownloadRef == Ref(ref.DownloadURL) {
				links[ref.DownloadRef] = ref.DownloadURL
			}
		}
	}
	if len(links) == 0 {
		return "", nil
	}
	data, err := json.Marshal(links)
	if err != nil {
		return "", err
	}
	// The daemon owns this fresh, private temp directory until the run ends.
	path := filepath.Join(dir, "mattermost-files.json")
	return path, os.WriteFile(path, data, 0600)
}

func Resolve(path, ref string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		var links map[string]string
		if json.Unmarshal(data, &links) == nil {
			if link := links[ref]; link != "" && Ref(link) == ref {
				return link, nil
			}
		}
	}
	return "", errors.New("Mattermost download reference unavailable in this run")
}
