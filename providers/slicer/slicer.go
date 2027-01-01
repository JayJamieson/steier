// SPDX-License-Identifier: MIT

// Package slicer is steier's SlicerVM provider: microVMs, files on them,
// commands run on them, and files copied back.
//
// It is a JavaScript provider. schema.json declares the types and
// driver.js implements them against app:slicer, a host module that reaches
// Slicer through a Backend. The environment picks the backend:
//
//	SLICER_URL=<url or socket> with SLICER_TOKEN or SLICER_TOKEN_FILE
//	    the Slicer daemon, through github.com/slicervm/sdk
//	SLICER_URL=fake
//	    an in-process fake that keeps its VMs in .steier/slicer-fake.json
//	    under the project, for trying steier and for tests
package slicer

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/JayJamieson/ajar/sandbox"
	slicer "github.com/slicervm/sdk"

	"github.com/JayJamieson/steier/internal/jsdriver"
	"github.com/JayJamieson/steier/internal/provider"
)

//go:embed schema.json driver.js
var files embed.FS

// FakeFile is where the fake backend keeps its VMs, under the project
// directory.
const FakeFile = ".steier/slicer-fake.json"

// New returns the Slicer provider. It opens a backend on first use.
func New() provider.Provider {
	return newProvider(&opener{backends: map[string]Backend{}})
}

// NewWithBackend returns the Slicer provider over b, for tests and for
// programs that build their own backend.
func NewWithBackend(b Backend) provider.Provider {
	return newProvider(fixed{b})
}

type backendSource interface {
	open(env provider.Env) (Backend, error)
}

type fixed struct{ b Backend }

func (f fixed) open(provider.Env) (Backend, error) { return f.b, nil }

func newProvider(src backendSource) provider.Provider {
	schema, _ := files.ReadFile("schema.json")
	p, err := jsdriver.New(jsdriver.Config{
		Name:   "slicer",
		Schema: schema,
		Source: files,
		Modules: func(ctx context.Context, env provider.Env) ([]sandbox.Installer, error) {
			b, err := src.open(env)
			if err != nil {
				return nil, err
			}
			return []sandbox.Installer{module(b, env)}, nil
		},
	})
	if err != nil {
		panic(err) // the embedded schema and driver are checked by the tests
	}
	return p
}

type opener struct {
	mu       sync.Mutex
	backends map[string]Backend
}

func (o *opener) open(env provider.Env) (Backend, error) {
	url := strings.TrimSpace(os.Getenv("SLICER_URL"))
	if url == "" {
		return nil, errors.New("the slicer provider needs SLICER_URL and SLICER_TOKEN or SLICER_TOKEN_FILE, or SLICER_URL=fake for the in-process fake")
	}
	key := url
	if url == "fake" {
		key = "fake:" + filepath.Join(env.Dir, FakeFile)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if b := o.backends[key]; b != nil {
		return b, nil
	}
	var b Backend
	if url == "fake" {
		f, err := loadFake(filepath.Join(env.Dir, FakeFile))
		if err != nil {
			return nil, err
		}
		b = f
	} else {
		c, err := slicer.NewClientFromEnv(url, "steier", nil)
		if err != nil {
			return nil, fmt.Errorf("slicer: %w", err)
		}
		b = &sdkBackend{c: c}
	}
	o.backends[key] = b
	return b, nil
}
