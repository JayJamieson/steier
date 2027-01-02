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
// files and folders in the project directory. Each reads through an
// os.Root of the project, so a symlink cannot lead it out, and what it
// returns, an error included, passes through SecretResolver.Redact.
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
			for i := range files {
				files[i].Path = env.Secrets.Redact(files[i].Path)
			}
			return files, err
		})).
		Func("stat", host.Fn(func(ctx context.Context, path string) (fileInfo, error) {
			var info fileInfo
			err := inProject(env, path, func(root *os.Root, rel string) error {
				st, err := root.Stat(rel)
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				if err != nil {
					return err
				}
				info = fileInfo{Exists: true, Size: st.Size(), IsDir: st.IsDir()}
				return nil
			})
			return info, err
		}))
}

// inProject runs fn on path, checked by env.Local, inside an os.Root of the
// project. An error fn returns is E_FS, naming the path, and redacted.
func inProject(env provider.Env, path string, fn func(root *os.Root, rel string) error) error {
	root, rel, err := projectRoot(env, path)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := fn(root, rel); err != nil {
		if provider.Code(err) != "" {
			return provider.Errorf("E_FS", "%s", env.Secrets.Redact(err.Error())) // it names the path
		}
		if pe, ok := errors.AsType[*fs.PathError](err); ok {
			err = pe.Err
		}
		return provider.Errorf("E_FS", "%s", env.Secrets.Redact(fmt.Sprintf("%s: %v", path, err)))
	}
	return nil
}

// projectRoot opens an os.Root of the project and gives path inside it,
// after env.Local has checked that path stays in the project. Anything
// opened through the root stays in the project, a symlink included, and
// stays open after the root closes.
func projectRoot(env provider.Env, path string) (*os.Root, string, error) {
	if _, err := env.Local(path); err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(env.Dir)
	if err != nil {
		return nil, "", provider.Errorf("E_FS", "%s", env.Secrets.Redact(fmt.Sprintf("%s: %v", path, err)))
	}
	return root, filepath.Clean(filepath.FromSlash(path)), nil
}
