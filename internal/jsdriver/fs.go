// SPDX-License-Identifier: MIT

package jsdriver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/JayJamieson/ajar/host"

	"github.com/JayJamieson/steier/internal/provider"
)

type fileInfo struct {
	Exists bool  `json:"exists"`
	Size   int64 `json:"size"`
	IsDir  bool  `json:"isDir"`
}

// fsModule is steier:fs for one driver call: read-only questions about
// files in the project directory.
func fsModule(env provider.Env) *host.Module {
	return host.NewModule("steier:fs").
		Func("sha256", host.Fn(func(ctx context.Context, path string) (string, error) {
			local, err := env.Local(path)
			if err != nil {
				return "", err
			}
			f, err := os.Open(local)
			if err != nil {
				return "", provider.Errorf("E_FS", "%s: %v", path, errors.Unwrap(err))
			}
			defer f.Close()
			h := sha256.New()
			if _, err := io.Copy(h, f); err != nil {
				return "", provider.Errorf("E_FS", "%s: %v", path, err)
			}
			return hex.EncodeToString(h.Sum(nil)), nil
		})).
		Func("stat", host.Fn(func(ctx context.Context, path string) (fileInfo, error) {
			local, err := env.Local(path)
			if err != nil {
				return fileInfo{}, err
			}
			st, err := os.Stat(local)
			if errors.Is(err, fs.ErrNotExist) {
				return fileInfo{}, nil
			}
			if err != nil {
				return fileInfo{}, provider.Errorf("E_FS", "%s: %v", path, errors.Unwrap(err))
			}
			return fileInfo{Exists: true, Size: st.Size(), IsDir: st.IsDir()}, nil
		}))
}
