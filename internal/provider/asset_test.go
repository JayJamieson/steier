// SPDX-License-Identifier: MIT

package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func hashOf(t *testing.T, dir, rel string) (string, error) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	return AssetHash(root, rel)
}

func hexSum(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

func TestAssetHashOfAFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"a.txt": "hello\n"})
	if got, err := hashOf(t, dir, "./a.txt"); err != nil || got != hexSum("hello\n") {
		t.Errorf("hash = %s, %v", got, err)
	}
}

func TestAssetHashOfAFolder(t *testing.T) {
	dir := t.TempDir()
	// a.txt sorts before a/b by its bytes, though a walk meets a/ first.
	write(t, dir, map[string]string{"fn/a/b": "B", "fn/a.txt": "A", "fn/index.js": "I"})
	_ = os.MkdirAll(filepath.Join(dir, "fn", "empty"), 0o755)
	want := hexSum(fmt.Sprintf("a.txt\x00%s\na/b\x00%s\nindex.js\x00%s\n", hexSum("A"), hexSum("B"), hexSum("I")))
	got, err := hashOf(t, dir, "./fn")
	if err != nil || got != want {
		t.Fatalf("hash = %s, %v, want %s", got, err, want)
	}
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	files, err := AssetFiles(root, "fn/")
	if err != nil || fmt.Sprint(files) != "[{a.txt 1} {a/b 1} {index.js 1}]" {
		t.Errorf("files = %v, %v", files, err)
	}

	// A link to a file in the project counts as that file.
	write(t, dir, map[string]string{"shared/I": "I"})
	_ = os.Remove(filepath.Join(dir, "fn", "index.js"))
	if err := os.Symlink(filepath.Join("..", "shared", "I"), filepath.Join(dir, "fn", "index.js")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if got, err := hashOf(t, dir, "fn"); err != nil || got != want {
		t.Errorf("with index.js a link, hash = %s, %v, want %s", got, err, want)
	}
	// One edit changes the hash.
	write(t, dir, map[string]string{"shared/I": "I2"})
	if got, _ := hashOf(t, dir, "fn"); got == want {
		t.Error("the hash did not follow an edit through the link")
	}
}

func TestAssetHashRefuses(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, map[string]string{"secret": "x"})
	for name, c := range map[string]struct {
		link, code string
	}{
		"out":    {filepath.Join(outside, "secret"), "E_ASSET"},
		"folder": {".", "E_ASSET"},
		"none":   {"nothing", "E_ASSET"},
	} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"fn/index.js": "I"})
		if err := os.Symlink(c.link, filepath.Join(dir, "fn", "l")); err != nil {
			t.Skip("no symlinks here:", err)
		}
		if _, err := hashOf(t, dir, "fn"); Code(err) != c.code {
			t.Errorf("a link %s: err = %v, want %s", name, err, c.code)
		}
	}
	dir := t.TempDir()
	for _, rel := range []string{"missing", "../x", "/etc/passwd"} {
		if _, err := hashOf(t, dir, rel); Code(err) != "E_ASSET_MISSING" {
			t.Errorf("%s: err = %v, want E_ASSET_MISSING", rel, err)
		}
	}
}
