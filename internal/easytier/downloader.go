package easytier

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/easytier/easytier-tui/internal/config"
)

const releasesURL = "https://api.github.com/repos/EasyTier/EasyTier/releases/latest"

type release struct {
	TagName string  `json:"tag_name"`
	Assets  []Asset `json:"assets"`
}

type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// Downloader retrieves and installs EasyTier release binaries.
type Downloader struct {
	Client *http.Client
	Store  *config.Store
}

func (d *Downloader) Latest() (string, Asset, error) {
	client := d.Client
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequest(http.MethodGet, releasesURL, nil)
	if err != nil {
		return "", Asset{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", Asset{}, fmt.Errorf("request latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", Asset{}, fmt.Errorf("latest release returned HTTP %s", resp.Status)
	}
	var item release
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return "", Asset{}, fmt.Errorf("decode latest release: %w", err)
	}
	selected, err := selectAsset(item.Assets, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", Asset{}, err
	}
	return item.TagName, selected, nil
}

func selectAsset(assets []Asset, goos, goarch string) (Asset, error) {
	osNames := map[string][]string{
		"linux": {"linux"}, "darwin": {"darwin", "macos", "mac"}, "windows": {"windows", "win"},
	}
	archNames := map[string][]string{
		"amd64": {"x86_64", "amd64"}, "arm64": {"aarch64", "arm64"}, "386": {"i686", "386", "x86"},
	}
	wantedOS := osNames[goos]
	wantedArch := archNames[goarch]
	for _, item := range assets {
		name := strings.ToLower(item.Name)
		if !hasAny(name, wantedOS) || !hasAny(name, wantedArch) || (!strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".zip")) {
			continue
		}
		if strings.Contains(name, "gui") || strings.Contains(name, "mobile") {
			continue
		}
		return item, nil
	}
	return Asset{}, fmt.Errorf("no EasyTier core asset for %s/%s", goos, goarch)
}

func hasAny(value string, options []string) bool {
	for _, option := range options {
		if strings.Contains(value, option) {
			return true
		}
	}
	return false
}

// Install downloads the release asset, extracts the core binary, and atomically replaces the installed binary.
func (d *Downloader) Install(tag string, item Asset) error {
	if d.Store == nil {
		return fmt.Errorf("downloader has no store")
	}
	if err := d.Store.EnsureDirs(); err != nil {
		return err
	}
	client := d.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Get(item.URL)
	if err != nil {
		return fmt.Errorf("download %s: %w", item.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned HTTP %s", resp.Status)
	}
	archiveFile, err := os.CreateTemp(d.Store.Root, "easytier-*.archive")
	if err != nil {
		return fmt.Errorf("create download file: %w", err)
	}
	archiveName := archiveFile.Name()
	defer os.Remove(archiveName)
	if _, err := io.Copy(archiveFile, resp.Body); err != nil {
		_ = archiveFile.Close()
		return fmt.Errorf("save download: %w", err)
	}
	if err := archiveFile.Close(); err != nil {
		return fmt.Errorf("close download: %w", err)
	}

	tmpBinary, err := os.CreateTemp(filepath.Dir(d.Store.BinaryPath), "easytier-core-*")
	if err != nil {
		return fmt.Errorf("create binary temp file: %w", err)
	}
	tmpPath := tmpBinary.Name()
	if err := tmpBinary.Close(); err != nil {
		return err
	}
	defer os.Remove(tmpPath)
	if strings.HasSuffix(strings.ToLower(item.Name), ".zip") {
		err = extractZip(archiveName, tmpPath)
	} else {
		err = extractTarGz(archiveName, tmpPath)
	}
	if err != nil {
		return fmt.Errorf("extract %s: %w", item.Name, err)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return fmt.Errorf("make binary executable: %w", err)
	}
	if err := os.Rename(tmpPath, d.Store.BinaryPath); err != nil {
		return fmt.Errorf("install EasyTier %s: %w", tag, err)
	}
	return os.WriteFile(filepath.Join(d.Store.Root, "version"), []byte(tag+"\n"), 0o644)
}

func extractTarGz(path, destination string) error {
	file, err := os.Open(path)
	if err != nil { return err }
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil { return err }
	defer gz.Close()
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF { break }
		if err != nil { return err }
		if header.Typeflag != tar.TypeReg || !isCoreBinary(header.Name) { continue }
		out, err := os.OpenFile(destination, os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil { return err }
		_, copyErr := io.Copy(out, reader)
		closeErr := out.Close()
		if copyErr != nil { return copyErr }
		return closeErr
	}
	return fmt.Errorf("archive does not contain easytier-core")
}

func extractZip(path, destination string) error {
	files, err := zip.OpenReader(path)
	if err != nil { return err }
	defer files.Close()
	for _, item := range files.File {
		if item.FileInfo().IsDir() || !isCoreBinary(item.Name) { continue }
		in, err := item.Open()
		if err != nil { return err }
		out, err := os.OpenFile(destination, os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil { _ = in.Close(); return err }
		_, copyErr := io.Copy(out, in)
		closeInErr := in.Close()
		closeOutErr := out.Close()
		if copyErr != nil { return copyErr }
		if closeInErr != nil { return closeInErr }
		return closeOutErr
	}
	return fmt.Errorf("archive does not contain easytier-core")
}

func isCoreBinary(name string) bool {
	name = strings.ToLower(filepath.Base(name))
	return name == "easytier-core" || name == "easytier-core.exe" || name == "easytier"
}
