package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func applyStagedUpdate(stageDir, installDir, keyPath, arch string, restart func() error, healthy func(string) bool) error {
	ready, err := os.ReadFile(filepath.Join(stageDir, "ready"))
	if err != nil {
		return err
	}
	defer os.Remove(filepath.Join(stageDir, "ready"))
	version := strings.TrimSpace(string(ready))
	if _, err := versionParts(version); err != nil {
		return err
	}
	if !newerVersion(version, buildVersion) {
		return errors.New("release is not newer than the running version")
	}
	key, err := loadUpdateKey(keyPath)
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(stageDir, "manifest.json"))
	if err != nil || len(manifest) > 16*1024 {
		return errors.New("missing or oversized signed manifest")
	}
	signature, err := os.ReadFile(filepath.Join(stageDir, "manifest.sig"))
	if err != nil || !ed25519.Verify(key, manifest, signature) {
		return errors.New("invalid update signature")
	}
	var parsed signedManifest
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		return err
	}
	if parsed.Version != version {
		return errors.New("manifest version differs from staged release")
	}
	digest := parsed.ARMv7.SHA256
	if arch == "arm64" {
		digest = parsed.ARM64.SHA256
	}
	if _, err := assetName(arch); err != nil {
		return err
	}
	if len(digest) != 64 {
		return errors.New("missing signed checksum")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return err
	}

	current := filepath.Join(installDir, "current")
	previous, err := os.Readlink(current)
	if err != nil {
		return err
	}
	versionDir := filepath.Join(installDir, "versions", version)
	if err := os.Mkdir(versionDir, 0755); err != nil {
		return err
	}
	installed := filepath.Join(versionDir, "dashboardos")
	defer func() {
		if target, err := os.Readlink(current); err == nil && target == installed {
			return
		}
		os.RemoveAll(versionDir)
	}()
	staged, err := os.Open(filepath.Join(stageDir, "candidate"))
	if err != nil {
		return err
	}
	defer staged.Close()
	info, err := staged.Stat()
	if err != nil || info.Size() < 1 || info.Size() > 32<<20 {
		return errors.New("invalid staged binary size")
	}
	temp, err := os.CreateTemp(versionDir, ".dashboardos-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(staged, 32<<20+1))
	if err != nil || n != info.Size() {
		temp.Close()
		return errors.New("staged binary changed while copying")
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), digest) {
		return errors.New("staged binary does not match signed checksum")
	}
	if err := verifyELF(temp.Name(), arch); err != nil {
		return err
	}
	if err := os.Chmod(temp.Name(), 0755); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), installed); err != nil {
		return err
	}
	if err := syncDir(versionDir); err != nil {
		return err
	}
	if err := switchVersion(installDir, installed); err != nil {
		_ = switchVersion(installDir, previous)
		return err
	}
	if err := restart(); err == nil && healthy(version) {
		return nil
	}
	if err := switchVersion(installDir, previous); err != nil {
		return fmt.Errorf("update failed and rollback failed: %w", err)
	}
	if err := restart(); err != nil {
		return fmt.Errorf("update failed and old version could not restart: %w", err)
	}
	return errors.New("update did not become healthy; restored previous binary")
}

func switchVersion(installDir, target string) error {
	link := filepath.Join(installDir, ".current-next")
	os.Remove(link)
	if err := os.Symlink(target, link); err != nil {
		return err
	}
	if err := os.Rename(link, filepath.Join(installDir, "current")); err != nil {
		os.Remove(link)
		return err
	}
	return syncDir(installDir)
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func restartDashboard() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", "restart", "dashboardos.service").Run()
}

func dashboardHealthy(version string) bool {
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://127.0.0.1:8080/api/health")
		if err == nil {
			var data struct {
				Version string `json:"version"`
			}
			_ = json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&data)
			resp.Body.Close()
			if resp.StatusCode == 200 && data.Version == version {
				return true
			}
		}
		time.Sleep(time.Second)
	}
	return false
}
