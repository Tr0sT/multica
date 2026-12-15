package handler

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxConfigFiles = 4096
	maxConfigZip   = 32 << 20
	maxConfigBytes = 64 << 20
)

var errConfigSize = errors.New("workspace ZIP exceeds 32 MiB compressed, 64 MiB extracted or 4096 entries")

// Use the same limits in both directions so an export can always be uploaded.
func zipConfig(dir string) ([]byte, error) {
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	var size int64
	count := 0
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		count++
		if size > maxConfigBytes || count > maxConfigFiles {
			return errConfigSize
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Deflate
		dst, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		src, err := os.Open(file)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(dst, src)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err = writer.Close(); err != nil {
		return nil, err
	}
	if data.Len() > maxConfigZip {
		return nil, errConfigSize
	}
	return data.Bytes(), nil
}

// Accept a flat archive or a single enclosing folder, including ZIPs made
// with Finder. Reject ambiguous roots instead of guessing a workspace.
func unpackConfig(dir string, data []byte) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("invalid workspace ZIP")
	}
	if len(archive.File) > maxConfigFiles {
		return "", errConfigSize
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", errors.New("cannot open workspace staging directory")
	}
	defer root.Close()
	manifest := ""
	var children []string
	remaining := int64(maxConfigBytes)
	for _, f := range archive.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) ||
			strings.ContainsAny(name, "\\:") || !utf8.ValidString(name) ||
			strings.IndexFunc(name, unicode.IsControl) >= 0 || f.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("unsafe workspace ZIP entry")
		}
		if f.FileInfo().IsDir() || strings.HasPrefix(name, "__MACOSX/") || path.Base(name) == ".DS_Store" {
			continue
		}
		if !f.Mode().IsRegular() {
			return "", errors.New("unsupported workspace ZIP entry")
		}
		if name == "multica.yaml" {
			manifest = name
		} else if path.Base(name) == "multica.yaml" && strings.Count(name, "/") == 1 {
			children = append(children, name)
		}
		if f.UncompressedSize64 > uint64(remaining) {
			return "", errConfigSize
		}
		n, err := extractConfigFile(root, f, remaining)
		if err != nil || n > remaining {
			return "", fmt.Errorf("invalid or duplicate ZIP entry %q", name)
		}
		remaining -= n
	}
	if manifest == "" && len(children) == 1 {
		manifest = children[0]
	}
	if manifest == "" {
		return "", errors.New("missing multica.yaml at the ZIP root or in its enclosing folder")
	}
	return filepath.Join(dir, filepath.FromSlash(manifest)), nil
}

func extractConfigFile(root *os.Root, f *zip.File, remaining int64) (int64, error) {
	name := filepath.FromSlash(f.Name)
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return 0, err
	}
	dst, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	src, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	return io.Copy(dst, io.LimitReader(src, remaining+1))
}
