package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const releaseAPI = "https://api.github.com/repos/christianwell/t-dash/releases/latest"

var buildVersion = "dev"

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type releaseInfo struct {
	Tag    string         `json:"tag_name"`
	URL    string         `json:"html_url"`
	Assets []releaseAsset `json:"assets"`
}

type signedManifest struct {
	Version string `json:"version"`
	ARMv7   struct {
		SHA256 string `json:"sha256"`
	} `json:"linux-armv7"`
	ARM64 struct {
		SHA256 string `json:"sha256"`
	} `json:"linux-arm64"`
}

type updateCandidate struct {
	release   releaseInfo
	manifest  []byte
	signature []byte
	asset     releaseAsset
	digest    string
}

type updater struct {
	client   *http.Client
	apiURL   string
	key      ed25519.PublicKey
	stageDir string
	managed  bool
	mu       sync.Mutex
}

func loadUpdateKey(path string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, rest := pem.Decode(data)
	if block == nil || len(rest) != 0 || block.Type != "PUBLIC KEY" {
		return nil, errors.New("invalid update public key")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("update key must be Ed25519")
	}
	return key, nil
}

func newUpdater(configPath, keyPath string) *updater {
	u := &updater{client: &http.Client{Timeout: 20 * time.Second}, apiURL: releaseAPI, stageDir: filepath.Join(filepath.Dir(configPath), ".update")}
	if keyPath != "" {
		u.key, _ = loadUpdateKey(keyPath)
	}
	return u
}

func versionParts(tag string) ([3]uint64, error) {
	var parts [3]uint64
	if !strings.HasPrefix(tag, "v") {
		return parts, errors.New("invalid release version")
	}
	fields := strings.Split(tag[1:], ".")
	if len(fields) != 3 {
		return parts, errors.New("invalid release version")
	}
	for i, field := range fields {
		if field == "" || len(field) > 10 || len(field) > 1 && field[0] == '0' {
			return parts, errors.New("invalid release version")
		}
		for _, c := range field {
			if c < '0' || c > '9' {
				return parts, errors.New("invalid release version")
			}
		}
		value, err := strconv.ParseUint(field, 10, 32)
		if err != nil {
			return parts, err
		}
		parts[i] = value
	}
	return parts, nil
}

func newerVersion(latest, current string) bool {
	a, errA := versionParts(latest)
	b, errB := versionParts(current)
	if errA != nil || errB != nil {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func assetName(arch string) (string, error) {
	switch arch {
	case "arm":
		return "dashboardos-linux-armv7", nil
	case "arm64":
		return "dashboardos-linux-arm64", nil
	default:
		return "", errors.New("updates are only supported on an ARM Pi")
	}
}

func (u *updater) fetch(ctx context.Context, target string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release server returned %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("release response too large or unreadable")
	}
	return data, nil
}

func releaseAssetURL(release releaseInfo, asset releaseAsset, apiURL string) bool {
	u, err := url.Parse(asset.URL)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if apiURL != releaseAPI {
		fixture, err := url.Parse(apiURL)
		return err == nil && u.Scheme == fixture.Scheme && u.Host == fixture.Host
	}
	if u.Scheme != "https" || u.Host != "github.com" {
		return false
	}
	return strings.HasPrefix(u.EscapedPath(), "/christianwell/t-dash/releases/download/"+url.PathEscape(release.Tag)+"/")
}

func (u *updater) candidate(ctx context.Context, arch string) (*updateCandidate, error) {
	if len(u.key) != ed25519.PublicKeySize {
		return nil, errors.New("installer mangler en offentlig signeringsnøgle")
	}
	name, err := assetName(arch)
	if err != nil {
		return nil, err
	}
	data, err := u.fetch(ctx, u.apiURL, 128*1024)
	if err != nil {
		return nil, err
	}
	var release releaseInfo
	if err := json.Unmarshal(data, &release); err != nil {
		return nil, err
	}
	if _, err := versionParts(release.Tag); err != nil {
		return nil, err
	}
	assets := map[string]releaseAsset{}
	for _, asset := range release.Assets {
		if _, seen := assets[asset.Name]; seen {
			return nil, errors.New("duplicate release asset")
		}
		assets[asset.Name] = asset
	}
	for _, file := range []string{"dashboardos-manifest.json", "dashboardos-manifest.sig", name} {
		asset := assets[file]
		if asset.Name != file || asset.Size < 1 || !releaseAssetURL(release, asset, u.apiURL) {
			return nil, fmt.Errorf("missing or invalid release asset %s", file)
		}
	}
	manifest, err := u.fetch(ctx, assets["dashboardos-manifest.json"].URL, 16*1024)
	if err != nil {
		return nil, err
	}
	signature, err := u.fetch(ctx, assets["dashboardos-manifest.sig"].URL, 128)
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(u.key, manifest, signature) {
		return nil, errors.New("release signature is invalid")
	}
	var parsed signedManifest
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		return nil, err
	}
	if parsed.Version != release.Tag {
		return nil, errors.New("signed version does not match release")
	}
	digest := parsed.ARMv7.SHA256
	if arch == "arm64" {
		digest = parsed.ARM64.SHA256
	}
	if len(digest) != 64 {
		return nil, errors.New("missing signed checksum")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, err
	}
	asset := assets[name]
	if asset.Size > 32<<20 {
		return nil, errors.New("update is too large")
	}
	return &updateCandidate{release, manifest, signature, asset, digest}, nil
}

func (u *updater) status(ctx context.Context, arch string) map[string]any {
	status := map[string]any{"current": buildVersion, "supported": arch == "arm" || arch == "arm64", "configured": len(u.key) == ed25519.PublicKeySize}
	if !status["supported"].(bool) || !status["configured"].(bool) {
		return status
	}
	candidate, err := u.candidate(ctx, arch)
	if err != nil {
		if strings.Contains(err.Error(), "returned 404") {
			status["message"] = "Ingen udgivelser endnu."
		} else {
			status["message"] = "Kunne ikke kontrollere den signerede udgivelse."
		}
		return status
	}
	status["latest"] = candidate.release.Tag
	status["url"] = "https://github.com/christianwell/t-dash/releases/tag/" + candidate.release.Tag
	available := newerVersion(candidate.release.Tag, buildVersion)
	status["available"] = available
	status["installable"] = available && buildVersion != "dev" && u.managed
	return status
}

func verifyELF(path, arch string) error {
	f, err := elf.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	machine := elf.EM_ARM
	if arch == "arm64" {
		machine = elf.EM_AARCH64
	}
	if f.Machine != machine || f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN {
		return errors.New("wrong CPU architecture or executable format")
	}
	return nil
}

func (u *updater) stage(ctx context.Context, arch string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if buildVersion == "dev" {
		return "", errors.New("development builds cannot install updates")
	}
	candidate, err := u.candidate(ctx, arch)
	if err != nil {
		return "", err
	}
	if !newerVersion(candidate.release.Tag, buildVersion) {
		return "", errors.New("no newer version")
	}
	if err := u.download(ctx, candidate.asset.URL, candidate.asset.Size, candidate.digest); err != nil {
		return "", err
	}
	if err := verifyELF(filepath.Join(u.stageDir, "candidate"), arch); err != nil {
		return "", err
	}
	if err := atomicFile(filepath.Join(u.stageDir, "manifest.json"), candidate.manifest); err != nil {
		return "", err
	}
	if err := atomicFile(filepath.Join(u.stageDir, "manifest.sig"), candidate.signature); err != nil {
		return "", err
	}
	return candidate.release.Tag, nil
}

func (u *updater) activate(tag string) error {
	return atomicFile(filepath.Join(u.stageDir, "ready"), []byte(tag+"\n"))
}

func (u *updater) download(ctx context.Context, target string, size int64, digest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release asset returned %d", resp.StatusCode)
	}
	if err := os.MkdirAll(u.stageDir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(u.stageDir, ".candidate-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(0600); err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(resp.Body, 32<<20+1))
	if err != nil {
		return err
	}
	if n != size || n > 32<<20 || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), digest) {
		return errors.New("download size or checksum mismatch")
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), filepath.Join(u.stageDir, "candidate"))
}
