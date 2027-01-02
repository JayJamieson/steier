// SPDX-License-Identifier: MIT

package pin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/JayJamieson/steier/internal/provider"
)

const schemaFile = "schema.json"

// The environment a Fetcher reads in FromEnv.
const (
	// CacheEnv names the cache folder. Without it the cache is steier in
	// the user's cache folder, os.UserCacheDir.
	CacheEnv = "STEIER_CACHE_DIR"
	// GitHubAPIEnv is the GitHub REST API's base URL, for GitHub
	// Enterprise or a test. It defaults to https://api.github.com.
	GitHubAPIEnv = "STEIER_GITHUB_API"
	// TokenEnv is a token for the GitHub API, which a private repository
	// needs.
	TokenEnv = "GITHUB_TOKEN"
)

// DefaultGitHubAPI is the GitHub REST API.
const DefaultGitHubAPI = "https://api.github.com"

// Fetcher fetches remote provider sources and keeps each provider folder
// it fetched in Cache, at providers/<digest>.
type Fetcher struct {
	Cache     string
	GitHubAPI string
	Token     string
	Client    *http.Client
	Limits    Limits
}

// FromEnv returns a Fetcher set up from the environment.
func FromEnv() *Fetcher {
	cache := os.Getenv(CacheEnv)
	if cache == "" {
		if d, err := os.UserCacheDir(); err == nil {
			cache = filepath.Join(d, "steier")
		}
	}
	api := os.Getenv(GitHubAPIEnv)
	if api == "" {
		api = DefaultGitHubAPI
	}
	return &Fetcher{Cache: cache, GitHubAPI: api, Token: os.Getenv(TokenEnv), Client: NewClient(), Limits: DefaultLimits}
}

// NewClient is an HTTP client that gives up on a fetch after ten minutes,
// and refuses a redirect from https to anything else.
func NewClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Minute, CheckRedirect: noDowngrade}
}

func noDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refused a redirect from https to %s", req.URL.Redacted())
	}
	return nil
}

// Resolve fetches src as it is now, a GitHub ref at its current commit or
// what an archive URL serves, and returns its pin and cached folder. It is
// how steier lock pins a source.
func (f *Fetcher) Resolve(ctx context.Context, src provider.Source) (Entry, string, error) {
	var commit string
	if src.Kind == provider.GitHub {
		var err error
		if commit, err = f.commit(ctx, src); err != nil {
			return Entry{}, "", err
		}
	}
	dir, sum, err := f.fetch(ctx, src, commit, "")
	if err != nil {
		return Entry{}, "", err
	}
	b, err := os.ReadFile(filepath.Join(dir, schemaFile))
	if err != nil {
		return Entry{}, "", err
	}
	s, err := provider.ParseSchema(b)
	if err != nil {
		return Entry{}, "", provider.Errorf("E_PROVIDER_LOAD", "%s: %s: %v", src, schemaFile, err)
	}
	return Entry{Name: s.Name, Commit: commit, SHA256: sum}, dir, nil
}

// Folder returns the folder of src at its pin: the cached copy when it
// still has the pinned digest, or a fresh fetch of the pinned commit or
// URL, which must have it. A cached copy or a fetch with another digest is
// E_LOCK_MISMATCH. It resolves no ref.
func (f *Fetcher) Folder(ctx context.Context, src provider.Source, pin Entry) (string, error) {
	dir := f.cached(pin.SHA256)
	if st, err := os.Lstat(dir); err == nil && st.IsDir() {
		if sum, err := Digest(dir); err != nil || sum != pin.SHA256 {
			return "", provider.Errorf("E_LOCK_MISMATCH", "the cached copy of %s in %s no longer has the pinned digest %s: delete that folder, and the next command fetches it again", src, dir, pin.SHA256)
		}
		return dir, nil
	}
	dir, _, err := f.fetch(ctx, src, pin.Commit, pin.SHA256)
	return dir, err
}

func (f *Fetcher) cached(sum string) string {
	return filepath.Join(f.Cache, "providers", sum)
}

// fetch downloads src, a GitHub source at commit or an archive, unpacks
// its provider folder and moves it into the cache under its digest. want,
// when set, is the digest the folder must have.
func (f *Fetcher) fetch(ctx context.Context, src provider.Source, commit, want string) (dir, sum string, err error) {
	if f.Cache == "" {
		return "", "", fmt.Errorf("steier has no cache folder for fetched providers: set %s", CacheEnv)
	}
	if want != "" && !digestRE.MatchString(want) {
		return "", "", fmt.Errorf("%s: the pinned digest %q is not a SHA-256", src, want)
	}
	base := filepath.Join(f.Cache, "providers")
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", "", err
	}
	tmp, err := os.MkdirTemp(base, ".fetch-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)

	var addr string
	keep := func(name string) (string, bool) { return name, true }
	switch src.Kind {
	case provider.GitHub:
		if !commitRE.MatchString(commit) {
			return "", "", fmt.Errorf("%s: the commit %q is not a full SHA", src, commit)
		}
		addr = f.repoAPI(src) + "/tarball/" + commit
		keep = repoKeep(src.Path)
	case provider.Archive:
		addr = src.URL
	default:
		return "", "", fmt.Errorf("%s is not a remote source", src)
	}
	body, err := f.get(ctx, addr, src.Kind == provider.GitHub, "")
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", src, err)
	}
	defer body.Close()
	unpacked := filepath.Join(tmp, "folder")
	if err := os.Mkdir(unpacked, 0o755); err != nil {
		return "", "", err
	}
	if err := extract(&capped{r: body, limit: f.Limits.Download, what: "download"}, unpacked, keep, f.Limits); err != nil {
		return "", "", fmt.Errorf("%s: %w", src, err)
	}
	folder := unpacked
	if src.Kind == provider.Archive {
		if folder, err = providerRoot(unpacked); err != nil {
			return "", "", fmt.Errorf("%s: %w", src, err)
		}
	} else if _, err := os.Lstat(filepath.Join(folder, schemaFile)); err != nil {
		return "", "", provider.Errorf("E_PROVIDER_LOAD", "%s: the repository at %s has no %s in %s", src, commit[:12], schemaFile, "/"+src.Path)
	}
	if err := checkLinks(folder); err != nil {
		return "", "", fmt.Errorf("%s: %w", src, err)
	}
	if sum, err = Digest(folder); err != nil {
		return "", "", err
	}
	if want != "" && sum != want {
		return "", "", provider.Errorf("E_LOCK_MISMATCH", "%s no longer holds what steier.lock pinned: its digest is %s, and the pin %s. steier lock --update pins what it holds now", src, sum, want)
	}
	final := f.cached(sum)
	if err := os.Rename(folder, final); err != nil {
		// Another run cached it first, or a copy is there already: it
		// must hold the same files.
		if have, derr := Digest(final); derr != nil || have != sum {
			return "", "", provider.Errorf("E_LOCK_MISMATCH", "the cached copy of %s in %s does not have its digest %s: delete that folder and run the command again", src, final, sum)
		}
	}
	return final, sum, nil
}

// repoKeep keeps the entries of a GitHub archive under sub, past the one
// folder that wraps the repository.
func repoKeep(sub string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		_, rest, ok := strings.Cut(name, "/")
		if !ok {
			return "", false
		}
		if sub == "" {
			return rest, true
		}
		return strings.CutPrefix(rest, sub+"/")
	}
}

var (
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
	digestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// commit resolves a GitHub source's ref, or its default branch, to the
// commit it is at now.
func (f *Fetcher) commit(ctx context.Context, src provider.Source) (string, error) {
	ref := src.Ref
	if ref == "" {
		ref = "HEAD"
	}
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	body, err := f.get(ctx, f.repoAPI(src)+"/commits/"+strings.Join(parts, "/"), true, "application/vnd.github.sha")
	if err != nil {
		return "", fmt.Errorf("%s: resolving %s: %w", src, ref, err)
	}
	defer body.Close()
	b, _ := io.ReadAll(io.LimitReader(body, 1024))
	sha := strings.TrimSpace(string(b))
	if !commitRE.MatchString(sha) {
		return "", fetchError("%s: GitHub answered %q for the commit of %s, which is not a commit SHA", src, truncate(sha), ref)
	}
	return sha, nil
}

func (f *Fetcher) repoAPI(src provider.Source) string {
	return strings.TrimRight(f.GitHubAPI, "/") + "/repos/" + url.PathEscape(src.Owner) + "/" + url.PathEscape(src.Repo)
}

// get sends a GET and returns the body of a 200. A call to the GitHub API
// carries its headers and the token.
func (f *Fetcher) get(ctx context.Context, addr string, github bool, accept string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, fetchError("%v", err)
	}
	req.Header.Set("User-Agent", "steier")
	if github {
		if accept == "" {
			accept = "application/vnd.github+json"
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if f.Token != "" {
			req.Header.Set("Authorization", "Bearer "+f.Token)
		}
	}
	client := f.Client
	if client == nil {
		client = NewClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fetchError("%v", err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fetchError("GET %s: %s %s", req.URL.Redacted(), resp.Status, truncate(strings.TrimSpace(string(b))))
	}
	return resp.Body, nil
}

func truncate(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
