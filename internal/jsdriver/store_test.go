// SPDX-License-Identifier: MIT

package jsdriver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayJamieson/steier/internal/leakcheck"
	"github.com/JayJamieson/steier/internal/provider"
	"github.com/JayJamieson/steier/internal/state"
	"github.com/JayJamieson/steier/internal/storetest"
)

func TestStoreOverHTTP(t *testing.T) {
	leakcheck.Check(t)
	journals := t.TempDir()
	t.Setenv(JournalEnv, journals)
	srv := storetest.New("hunter2")
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)

	project := t.TempDir()
	dir := filepath.Join(project, "stores", "http")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "docs", "example-store", "http"))); err != nil {
		t.Fatal(err)
	}
	env := provider.Env{Project: "p", Stage: "dev", Dir: project, Secrets: provider.StaticSecrets{"tok": "hunter2"}}
	config := json.RawMessage(`{"url":"` + hs.URL + `","token":{"$secret":"secret:tok"}}`)
	s, err := LoadStore(dir, config, env)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if b, v, err := s.Read(ctx); b != nil || v != "" || err != nil {
		t.Fatalf("an empty store read %q, %q, %v", b, v, err)
	}
	v1, err := s.Write(ctx, []byte(`{"rows":{}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if doc, _ := srv.Doc("/p/dev"); doc != `{"rows":{}}` {
		t.Errorf("the server holds %q", doc)
	}
	if b, v, err := s.Read(ctx); string(b) != `{"rows":{}}` || v != v1 || err != nil {
		t.Errorf("read %q, %q, %v, want the write back at %q", b, v, err, v1)
	}
	if _, err := s.Write(ctx, []byte(`{}`), ""); !errors.Is(err, state.ErrConflict) {
		t.Errorf("a create over existing state = %v", err)
	}
	v2, err := s.Write(ctx, []byte(`{"rows":{"a":{}}}`), v1)
	if err != nil || v2 == v1 {
		t.Fatalf("write = %q, %v", v2, err)
	}
	_, err = s.Write(ctx, []byte(`{}`), v1)
	if !errors.Is(err, state.ErrConflict) || provider.Code(err) != "E_STATE_CONFLICT" || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("a write at a stale version = %v", err)
	}

	bad, _ := LoadStore(dir, json.RawMessage(`{"url":"`+hs.URL+`","token":"wrong"}`), env)
	if _, _, err := bad.Read(ctx); err == nil || !strings.Contains(err.Error(), ": 401 unauthorized") {
		t.Errorf("a read with the wrong token = %v", err)
	}
	if _, err := LoadStore(project, config, env); err == nil || !strings.Contains(err.Error(), StoreFile) {
		t.Errorf("a folder with no store.js = %v", err)
	}

	files, _ := filepath.Glob(filepath.Join(journals, "*.jsonl"))
	if len(files) < 6 {
		t.Errorf("%d journals, want one per call", len(files))
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "hunter2") {
			t.Errorf("%s holds the token's value", filepath.Base(f))
		}
	}
}
