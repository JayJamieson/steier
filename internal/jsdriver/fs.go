// SPDX-License-Identifier: MIT

package jsdriver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/JayJamieson/ajar/host"

	"github.com/JayJamieson/steier/internal/provider"
)

type fileInfo struct {
	Exists bool  `json:"exists"`
	Size   int64 `json:"size"`
	IsDir  bool  `json:"isDir"`
}

// fsModule is steier:fs for one driver call: read-only questions about
// files and folders in the project directory. sha256 and list read through
// an os.Root of the project, so a symlink cannot lead them out of it.
func fsModule(env provider.Env) *host.Module {
	return host.NewModule("steier:fs").
		Func("sha256", host.Fn(func(ctx context.Context, path string) (string, error) {
			var sum string
			err := inProject(env, path, func(root *os.Root, rel string) (err error) {
				sum, err = provider.AssetHash(root, rel)
				return err
			})
			return sum, err
		})).
		Func("list", host.Fn(func(ctx context.Context, path string) ([]provider.AssetFile, error) {
			var files []provider.AssetFile
			err := inProject(env, path, func(root *os.Root, rel string) error {
				st, err := root.Stat(rel)
				if err != nil {
					return err
				}
				if !st.IsDir() {
					return fmt.Errorf("not a folder")
				}
				files, err = provider.AssetFiles(root, rel)
				return err
			})
			if files == nil {
				files = []provider.AssetFile{}
			}
			return files, err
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

// inProject runs fn on path, checked by env.Local, inside an os.Root of the
// project. An error fn returns is E_FS, naming the path.
func inProject(env provider.Env, path string, fn func(root *os.Root, rel string) error) error {
	if _, err := env.Local(path); err != nil {
		return err
	}
	root, err := os.OpenRoot(env.Dir)
	if err != nil {
		return provider.Errorf("E_FS", "%s: %v", path, err)
	}
	defer root.Close()
	if err := fn(root, filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))); err != nil {
		if provider.Code(err) != "" {
			return provider.Errorf("E_FS", "%v", err) // it names the path
		}
		if pe, ok := errors.AsType[*fs.PathError](err); ok {
			err = pe.Err
		}
		return provider.Errorf("E_FS", "%s: %v", path, err)
	}
	return nil
}
