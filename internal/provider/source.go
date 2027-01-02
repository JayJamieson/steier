// SPDX-License-Identifier: MIT

package provider

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// SourceKind is where a provider's folder comes from. The set is closed:
// ParseSource makes only these.
type SourceKind string

const (
	// Local is a folder of the project, named by a path starting with ./
	// or ../ from the file that names it.
	Local SourceKind = "local"
	// GitHub is a folder of a GitHub repository at a ref:
	// github.com/owner/repo/path@ref.
	GitHub SourceKind = "github"
	// Archive is a gzipped tar of a provider folder at an https URL.
	Archive SourceKind = "archive"
)

// Source is a parsed provider source. Only the fields of its Kind are set,
// so two Sources for the same folder are equal and a Source can key a map.
type Source struct {
	Kind SourceKind
	// Dir is a Local source's folder, slash-separated, from the project
	// directory. It starts with ../ when the folder is outside it.
	Dir string
	// Owner, Repo, Path and Ref name a GitHub source. Path is empty for
	// the repository's root and Ref for its default branch.
	Owner, Repo, Path, Ref string
	// URL is an Archive source's https URL.
	URL string
}

// Remote reports whether the source is fetched, and so pinned in
// steier.lock.
func (s Source) Remote() bool { return s.Kind == GitHub || s.Kind == Archive }

// String is the source as a program writes it, and its key in steier.lock.
// A Local source is written from the project directory, so every file that
// names one folder gives the same string.
func (s Source) String() string {
	switch s.Kind {
	case Local:
		if strings.HasPrefix(s.Dir, "../") || s.Dir == ".." {
			return s.Dir
		}
		if s.Dir == "." {
			return "./"
		}
		return "./" + s.Dir
	case GitHub:
		out := "github.com/" + s.Owner + "/" + s.Repo
		if s.Path != "" {
			out += "/" + s.Path
		}
		if s.Ref != "" {
			out += "@" + s.Ref
		}
		return out
	case Archive:
		return s.URL
	}
	return ""
}

var (
	githubOwner = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	githubRepo  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	githubRef   = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/+-]*$`)
)

const sourceForms = "a folder starting with ./ or ../, github.com/owner/repo/path@ref, or the https URL of a .tgz archive"

// ParseSource parses a provider source as a program writes it. file is the
// project-relative, slash-separated file that names it, which a Local path
// is read from. A source that is none of the forms is E_PROVIDER_SOURCE.
func ParseSource(raw, file string) (Source, error) {
	switch {
	case strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../"):
		if strings.ContainsAny(raw, "\\\x00") {
			return Source{}, Errorf("E_PROVIDER_SOURCE", "the provider path %q holds a backslash or NUL", raw)
		}
		return Source{Kind: Local, Dir: path.Join(path.Dir(file), raw)}, nil
	case strings.HasPrefix(raw, "github.com/"):
		return parseGitHub(raw)
	case strings.HasPrefix(raw, "https://"):
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
			return Source{}, Errorf("E_PROVIDER_SOURCE", "the provider source %q is not an https URL with a host", raw)
		}
		return Source{Kind: Archive, URL: raw}, nil
	case strings.HasPrefix(raw, "http://"):
		return Source{}, Errorf("E_PROVIDER_SOURCE", "the provider source %q must use https", raw)
	}
	return Source{}, Errorf("E_PROVIDER_SOURCE", "the provider source %q is none of the forms: %s. steier ships no provider, so a bare name names nothing", raw, sourceForms)
}

func parseGitHub(raw string) (Source, error) {
	bad := func(why string) (Source, error) {
		return Source{}, Errorf("E_PROVIDER_SOURCE", "the provider source %q: %s. Write github.com/owner/repo/path@ref, leaving out /path for the repository's root and @ref for its default branch", raw, why)
	}
	rest, ref, hasRef := strings.Cut(strings.TrimPrefix(raw, "github.com/"), "@")
	if hasRef && (!githubRef.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, "/")) {
		return bad("the ref is empty or holds a character a ref cannot")
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return bad("it names no repository")
	}
	if !githubOwner.MatchString(parts[0]) || !githubRepo.MatchString(parts[1]) || parts[1] == "." || parts[1] == ".." {
		return bad("the owner or repository is not a GitHub name")
	}
	for _, p := range parts[2:] {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\\\x00") {
			return bad("the path has an empty, . or .. part")
		}
	}
	return Source{Kind: GitHub, Owner: parts[0], Repo: parts[1], Path: strings.Join(parts[2:], "/"), Ref: ref}, nil
}

// Origin is where a loaded provider came from, as the state records it, so
// refresh and destroy reach it after the program stops naming it: a local
// folder by its path from the project, or a remote source with the commit
// and digest its pin held.
type Origin struct {
	Dir    string `json:"dir,omitempty"`
	Source string `json:"source,omitempty"`
	Commit string `json:"commit,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

// LocalOrigin is the origin of a provider loaded from the project folder
// dir, slash-separated from the project directory.
func LocalOrigin(dir string) Origin { return Origin{Dir: dir} }

// Key is what two loads of one version of a provider share: the folder, or
// the remote source with its pin.
func (o Origin) Key() string {
	if o.Source == "" {
		return Source{Kind: Local, Dir: o.Dir}.String()
	}
	return o.Source + " " + o.Commit + " " + o.SHA256
}

// String names the origin for people: the folder, or the source and what
// it is pinned to.
func (o Origin) String() string {
	if o.Source == "" {
		return Source{Kind: Local, Dir: o.Dir}.String()
	}
	if o.Commit != "" {
		return o.Source + " at " + short(o.Commit)
	}
	return o.Source + " sha256 " + short(o.SHA256)
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// UnmarshalJSON also reads the plain folder string the state recorded
// before providers could be remote.
func (o *Origin) UnmarshalJSON(b []byte) error {
	var dir string
	if json.Unmarshal(b, &dir) == nil {
		*o = Origin{Dir: dir}
		return nil
	}
	type plain Origin
	return json.Unmarshal(b, (*plain)(o))
}
