package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func signedUpdateFixture(t *testing.T) (*updater, string, func(), *bool) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "update.pub")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: encoded}), 0600); err != nil {
		t.Fatal(err)
	}
	// Minimal 32-bit ARM executable header, enough to exercise format checks without cross-compiling a fixture.
	binaryFile := make([]byte, 52)
	copy(binaryFile, []byte{0x7f, 'E', 'L', 'F', 1, 1, 1})
	binary.LittleEndian.PutUint16(binaryFile[16:], 2)
	binary.LittleEndian.PutUint16(binaryFile[18:], 40)
	binary.LittleEndian.PutUint32(binaryFile[20:], 1)
	binary.LittleEndian.PutUint16(binaryFile[40:], 52)
	digest := sha256.Sum256(binaryFile)
	manifest, err := json.Marshal(map[string]any{"version": "v1.1.0", "linux-armv7": map[string]string{"sha256": hex.EncodeToString(digest[:])}, "linux-arm64": map[string]string{"sha256": strings.Repeat("0", 64)}})
	if err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(private, manifest)
	tamper := false
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			assets := []releaseAsset{}
			for _, item := range []struct {
				name string
				size int
			}{{"dashboardos-manifest.json", len(manifest)}, {"dashboardos-manifest.sig", len(signature)}, {"dashboardos-linux-armv7", len(binaryFile)}} {
				assets = append(assets, releaseAsset{Name: item.name, URL: server.URL + "/" + item.name, Size: int64(item.size)})
			}
			json.NewEncoder(w).Encode(releaseInfo{Tag: "v1.1.0", Assets: assets})
		case "/dashboardos-manifest.json":
			w.Write(manifest)
		case "/dashboardos-manifest.sig":
			w.Write(signature)
		case "/dashboardos-linux-armv7":
			if tamper {
				w.Write(bytes.Repeat([]byte{42}, len(binaryFile)))
			} else {
				w.Write(binaryFile)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	u := newUpdater(filepath.Join(dir, "layout.json"), keyPath)
	u.apiURL = server.URL + "/latest"
	return u, keyPath, server.Close, &tamper
}

func TestSignedUpdateStageAndRollback(t *testing.T) {
	old := buildVersion
	buildVersion = "v1.0.0"
	defer func() { buildVersion = old }()
	u, keyPath, closeServer, tamper := signedUpdateFixture(t)
	defer closeServer()
	status := u.status(context.Background(), "arm")
	if status["latest"] != "v1.1.0" || status["available"] != true || status["installable"] != false {
		t.Fatalf("unexpected update status: %v", status)
	}
	if _, err := u.stage(context.Background(), "arm"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(u.stageDir, "ready")); !os.IsNotExist(err) {
		t.Fatal("update became active before confirmation")
	}
	if err := u.activate("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(t.TempDir(), "opt")
	if err := os.MkdirAll(filepath.Join(install, "versions"), 0755); err != nil {
		t.Fatal(err)
	}
	previous := filepath.Join(install, "previous")
	if err := os.WriteFile(previous, []byte("previous version"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(previous, filepath.Join(install, "current")); err != nil {
		t.Fatal(err)
	}
	restarts := 0
	restart := func() error { restarts++; return nil }
	if err := applyStagedUpdate(u.stageDir, install, keyPath, "arm", restart, func(v string) bool { return v == "v1.1.0" }); err != nil {
		t.Fatal(err)
	}
	current, _ := os.Readlink(filepath.Join(install, "current"))
	if current == previous || restarts != 1 {
		t.Fatal("healthy update did not switch binary")
	}
	if _, err := os.Stat(current); err != nil {
		t.Fatalf("installed binary was removed: %v", err)
	}
	if err := u.activate("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	install2 := filepath.Join(t.TempDir(), "opt")
	if err := os.MkdirAll(filepath.Join(install2, "versions"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(previous, filepath.Join(install2, "current")); err != nil {
		t.Fatal(err)
	}
	restarts = 0
	if err := applyStagedUpdate(u.stageDir, install2, keyPath, "arm", restart, func(string) bool { return false }); err == nil {
		t.Fatal("unhealthy update was accepted")
	}
	current, _ = os.Readlink(filepath.Join(install2, "current"))
	if current != previous || restarts != 2 {
		t.Fatal("failed update did not restore previous binary")
	}
	if _, err := os.Stat(filepath.Join(install2, "versions", "v1.1.0")); !os.IsNotExist(err) {
		t.Fatalf("failed release was not removed: %v", err)
	}
	if err := u.activate("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := applyStagedUpdate(u.stageDir, install2, keyPath, "arm", restart, func(string) bool { return true }); err != nil {
		t.Fatalf("retry after rollback: %v", err)
	}
	*tamper = true
	if _, err := u.stage(context.Background(), "arm"); err == nil {
		t.Fatal("tampered binary passed checksum")
	}
}

func TestRejectUntrustedUpdate(t *testing.T) {
	u, keyPath, closeServer, _ := signedUpdateFixture(t)
	defer closeServer()
	if newerVersion("v1.1.0", "v1.10.0") || !newerVersion("v1.10.0", "v1.2.9") {
		t.Fatal("version order is wrong")
	}
	if releaseAssetURL(releaseInfo{Tag: "v1.1.0"}, releaseAsset{URL: "https://elsewhere.example/binary"}, releaseAPI) {
		t.Fatal("untrusted release host accepted")
	}
	if _, err := u.candidate(context.Background(), "arm64"); err == nil {
		t.Fatal("missing ARM64 asset accepted")
	}
	key, err := loadUpdateKey(keyPath)
	if err != nil || len(key) != ed25519.PublicKeySize {
		t.Fatal("update public key is not usable")
	}
	u.key[0] ^= 0xff
	if _, err := u.candidate(context.Background(), "arm"); err == nil {
		t.Fatal("invalid signature accepted")
	}
}
