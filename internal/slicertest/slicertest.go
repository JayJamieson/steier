// SPDX-License-Identifier: MIT

// Package slicertest is a fake Slicer daemon for tests: the REST endpoints
// the Slicer provider's driver calls, served on a unix socket, with VMs and
// their files held in memory. Commands are not run. A few shapes get fake
// answers, as documented on Exec.
package slicertest

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
)

// VM is one fake VM.
type VM struct {
	Hostname string            `json:"hostname"`
	IP       string            `json:"ip"`
	Group    string            `json:"hostgroup"`
	Tags     []string          `json:"tags"`
	Files    map[string]string `json:"-"`
	Ran      []string          `json:"-"`
	Env      [][]string        `json:"-"`
}

// Server is the fake daemon.
type Server struct {
	// Socket is the unix socket path to put in the provider's config.url.
	Socket string
	// Token is the bearer token every request must carry.
	Token string

	mu    sync.Mutex
	next  int
	vms   map[string]*VM
	calls []string
	hs    *httptest.Server
}

// Start serves a fake daemon on a socket in a temporary directory until the
// test ends. The directory is short, because socket paths have a length
// limit that t.TempDir can exceed.
func Start(t testing.TB, token string) *Server {
	t.Helper()
	dir, err := os.MkdirTemp("", "slicertest")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := &Server{Socket: filepath.Join(dir, "slicer.sock"), Token: token, vms: map[string]*VM{}}
	ln, err := net.Listen("unix", s.Socket)
	if err != nil {
		t.Fatal(err)
	}
	s.hs = httptest.NewUnstartedServer(s.handler())
	s.hs.Listener = ln
	s.hs.Start()
	t.Cleanup(s.hs.Close)
	return s
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hostgroup", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, []map[string]any{{"name": "vm", "cpus": 2, "ram_bytes": int64(4) << 30, "count": len(s.vms)}})
	})
	mux.HandleFunc("GET /nodes", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		tag := r.URL.Query().Get("tag")
		out := []*VM{}
		for _, v := range s.sorted() {
			if tag == "" || slices.Contains(v.Tags, tag) {
				out = append(out, v)
			}
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("POST /hostgroup/{group}/nodes", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tags []string `json:"tags"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if wait := r.URL.Query().Get("wait"); wait != "agent" && wait != "userdata" {
			http.Error(w, "wait must be agent or userdata", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.next++
		g := r.PathValue("group")
		v := &VM{Hostname: fmt.Sprintf("%s-%d", g, s.next), IP: fmt.Sprintf("192.168.137.%d/24", s.next+1), Group: g, Tags: req.Tags, Files: map[string]string{}}
		s.vms[v.Hostname] = v
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]string{"hostname": v.Hostname, "ip": v.IP, "created_at": "2027-01-01T00:00:00Z"})
	})
	mux.HandleFunc("DELETE /hostgroup/{group}/nodes/{host}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.vms[r.PathValue("host")] == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		delete(s.vms, r.PathValue("host"))
		writeJSON(w, map[string]string{"message": "deleted"})
	})
	mux.HandleFunc("POST /vm/{host}/exec", s.vmHandler(func(w http.ResponseWriter, r *http.Request, v *VM) {
		q := r.URL.Query()
		if q.Get("buffered") != "true" || q.Get("stdio") != "text" {
			http.Error(w, "the fake serves buffered text exec only", http.StatusBadRequest)
			return
		}
		cmd := q.Get("cmd")
		v.Ran = append(v.Ran, cmd)
		v.Env = append(v.Env, q["env"])
		writeJSON(w, exec(v, cmd))
	}))
	mux.HandleFunc("POST /vm/{host}/cp", s.vmHandler(func(w http.ResponseWriter, r *http.Request, v *VM) {
		q := r.URL.Query()
		if q.Get("mode") == "tar" {
			// Tar mode unpacks a stream of files under path, as slicer
			// cp -r sends one.
			if r.Header.Get("Content-Type") != "application/x-tar" {
				http.Error(w, "tar mode takes application/x-tar", http.StatusBadRequest)
				return
			}
			tr := tar.NewReader(r.Body)
			for {
				h, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				if h.Typeflag == tar.TypeReg {
					b, _ := io.ReadAll(tr)
					v.Files[path.Join(q.Get("path"), h.Name)] = string(b)
				}
			}
			return
		}
		b, _ := io.ReadAll(r.Body)
		v.Files[q.Get("path")] = string(b)
	}))
	mux.HandleFunc("GET /vm/{host}/cp", s.vmHandler(func(w http.ResponseWriter, r *http.Request, v *VM) {
		data, ok := v.Files[r.URL.Query().Get("path")]
		if !ok {
			http.Error(w, "no such file", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		io.WriteString(w, data)
	}))
	mux.HandleFunc("GET /vm/{host}/fs/stat", s.vmHandler(func(w http.ResponseWriter, r *http.Request, v *VM) {
		p := r.URL.Query().Get("path")
		if _, ok := v.Files[p]; !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"name": filepath.Base(p), "type": "file", "size": len(v.Files[p])})
	}))
	mux.HandleFunc("DELETE /vm/{host}/fs/remove", s.vmHandler(func(w http.ResponseWriter, r *http.Request, v *VM) {
		delete(v.Files, r.URL.Query().Get("path"))
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.calls = append(s.calls, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		if s.Token != "" && r.Header.Get("Authorization") != "Bearer "+s.Token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) vmHandler(f func(http.ResponseWriter, *http.Request, *VM)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		v := s.vms[r.PathValue("host")]
		if v == nil {
			http.Error(w, "no such VM", http.StatusNotFound)
			return
		}
		f(w, r, v)
	}
}

// exec fakes a command: "cat <path>" prints a file, "sha256sum <path> ..."
// hashes one, "<cmd> | tee <path>" writes a fake output to a file and prints
// it, "exit <n>" fails, and anything else prints "fake: ran <command>".
func exec(v *VM, cmd string) map[string]any {
	out := func(stdout string) map[string]any { return map[string]any{"stdout": stdout, "exit_code": 0} }
	if p, ok := strings.CutPrefix(cmd, "cat "); ok {
		return out(v.Files[p])
	}
	if m := folderHash.FindStringSubmatch(cmd); m != nil {
		// The Slicer driver's hash of a folder's files, as steier.asset
		// makes it; a missing file hashes as empty.
		dir, names := unquote(m[1])[0], unquote(m[2])
		lines := sha256.New()
		for _, n := range names {
			sum := sha256.Sum256([]byte(v.Files[path.Join(dir, n)]))
			if _, ok := v.Files[path.Join(dir, n)]; !ok {
				sum = sha256.Sum256(nil)
			}
			fmt.Fprintf(lines, "%s\x00%s\n", n, hex.EncodeToString(sum[:]))
		}
		return out(hex.EncodeToString(lines.Sum(nil)) + "\n")
	}
	if rest, ok := strings.CutPrefix(cmd, "sha256sum "); ok {
		data, ok := v.Files[strings.Trim(strings.Fields(rest)[0], `"`)]
		if !ok {
			return map[string]any{"stderr": "no such file", "exit_code": 1}
		}
		sum := sha256.Sum256([]byte(data))
		return out(hex.EncodeToString(sum[:]) + "\n")
	}
	if i := strings.Index(cmd, "| tee "); i >= 0 {
		o := "fake output of: " + strings.TrimSpace(cmd[:i]) + "\n"
		v.Files[strings.Fields(cmd[i+len("| tee "):])[0]] = o
		return out(o)
	}
	if strings.HasPrefix(cmd, "exit ") {
		return map[string]any{"stderr": "fake failure", "exit_code": 1}
	}
	return out("fake: ran " + cmd + "\n")
}

// folderHash matches the command the Slicer driver runs to hash a folder's
// files on a VM.
var folderHash = regexp.MustCompile(`^cd ('(?:[^']|'\\'')*') && for f in ((?:'(?:[^']|'\\'')*' ?)*); do printf`)

// unquote splits words that sh quotes, as the Slicer driver writes them.
func unquote(s string) []string {
	var words []string
	for _, w := range regexp.MustCompile(`'((?:[^']|'\\'')*)'`).FindAllStringSubmatch(s, -1) {
		words = append(words, strings.ReplaceAll(w[1], `'\''`, "'"))
	}
	return words
}

func (s *Server) sorted() []*VM {
	names := make([]string, 0, len(s.vms))
	for n := range s.vms {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]*VM, len(names))
	for i, n := range names {
		out[i] = s.vms[n]
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// VMs returns a copy of every VM, by hostname.
func (s *Server) VMs() map[string]VM {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]VM{}
	for n, v := range s.vms {
		c := *v
		c.Files = map[string]string{}
		for k, f := range v.Files {
			c.Files[k] = f
		}
		c.Tags = slices.Clone(v.Tags)
		c.Ran = slices.Clone(v.Ran)
		c.Env = slices.Clone(v.Env)
		out[n] = c
	}
	return out
}

// SetFile changes a file on a VM behind steier's back.
func (s *Server) SetFile(hostname, path, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vms[hostname].Files[path] = content
}

// AddVM makes a VM in group with tags, as something steier did not create,
// and returns its hostname.
func (s *Server) AddVM(group string, tags ...string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	v := &VM{Hostname: fmt.Sprintf("%s-%d", group, s.next), IP: fmt.Sprintf("192.168.137.%d/24", s.next+1), Group: group, Tags: tags, Files: map[string]string{}}
	s.vms[v.Hostname] = v
	return v.Hostname
}

// SetTags replaces a VM's tags, as when Slicer gives a deleted VM's
// hostname to a new one.
func (s *Server) SetTags(hostname string, tags ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vms[hostname].Tags = tags
}

// RemoveVM deletes a VM behind steier's back.
func (s *Server) RemoveVM(hostname string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.vms, hostname)
}

// Calls returns every request as "METHOD /path", in order.
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}
