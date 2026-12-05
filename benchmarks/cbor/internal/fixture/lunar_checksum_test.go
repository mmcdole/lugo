//go:build !gopherlua_reference

package fixture

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkloadProvenanceMatchesSource(t *testing.T) {
	root := fixturePath(t)
	workload, err := os.ReadFile(filepath.Join(root, "workload.lua"))
	if err != nil {
		t.Fatal(err)
	}
	provenance, err := os.ReadFile(filepath.Join(root, "PROVENANCE.md"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(workload)
	digest := []byte(hex.EncodeToString(sum[:]))
	if !bytes.Contains(provenance, digest) {
		t.Fatalf("PROVENANCE.md does not record workload SHA-256 %s", digest)
	}
}

func TestSmallPresetHasPublishedLunarSummary(t *testing.T) {
	preset, ok := Lookup("small")
	if !ok {
		t.Fatal("small preset is missing")
	}
	path := filepath.Join(t.TempDir(), "small.cbor")
	summary, err := WriteCBOR(fixturePath(t), path, preset)
	if err != nil {
		t.Fatal(err)
	}
	if summary != preset.Expected() {
		t.Fatalf("small preset summary = %+v, want %+v", summary, preset.Expected())
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Map iteration order in lua-cbor follows pairs(), which varies across
	// processes under Lunar's per-process seeded string hash; byte length
	// remains fixed while structural digest is checked by cmd/workload.
	if len(encoded) != 8_011 {
		t.Fatalf("small preset length = %d, want 8011", len(encoded))
	}
}
