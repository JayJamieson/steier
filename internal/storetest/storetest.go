// SPDX-License-Identifier: MIT

// Package storetest is a fake HTTP state server for tests of JavaScript
// state stores. It holds one document per path. GET returns it with its
// version in ETag, or 404. PUT stores the body if If-Match equals the held
// version, or with If-None-Match: * if nothing is held, and answers 412
// otherwise. Every request needs the bearer token.
package storetest

import (
	"io"
	"net/http"
	"strconv"
	"sync"
)

// Server is the fake. Use it as an http.Handler.
type Server struct {
	token string
	mu    sync.Mutex
	next  int
	docs  map[string]doc
}

type doc struct {
	body string
	etag string
}

// New returns a server that accepts Authorization: Bearer token.
func New(token string) *Server { return &Server{token: token, docs: map[string]doc{}} }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	held, ok := s.docs[r.URL.Path]
	switch r.Method {
	case http.MethodGet:
		if !ok {
			http.Error(w, "no state", http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", held.etag)
		io.WriteString(w, held.body)
	case http.MethodPut:
		match := (ok && r.Header.Get("If-Match") == held.etag) || (!ok && r.Header.Get("If-None-Match") == "*")
		if !match {
			http.Error(w, "version mismatch", http.StatusPreconditionFailed)
			return
		}
		body, _ := io.ReadAll(r.Body)
		s.next++
		d := doc{string(body), strconv.Quote(strconv.Itoa(s.next))}
		s.docs[r.URL.Path] = d
		w.Header().Set("ETag", d.etag)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// Doc returns the document held at path.
func (s *Server) Doc(path string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[path]
	return d.body, ok
}

// Set stores body at path as if another client wrote it.
func (s *Server) Set(path, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.docs[path] = doc{body, strconv.Quote(strconv.Itoa(s.next))}
}
