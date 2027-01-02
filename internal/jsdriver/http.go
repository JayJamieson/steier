// SPDX-License-Identifier: MIT

package jsdriver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/JayJamieson/ajar/host"

	"github.com/JayJamieson/steier/internal/provider"
)

// DefaultHTTPTimeout bounds a request that sets no timeout.
const DefaultHTTPTimeout = 10 * time.Minute

// httpRequest is the argument of steier:http request. Every string a
// secret could sit in is a provider.Text.
type httpRequest struct {
	Method   string                   `json:"method"`
	URL      provider.Text            `json:"url"`
	Socket   string                   `json:"socket"`
	Query    map[string]texts         `json:"query"`
	Headers  map[string]provider.Text `json:"headers"`
	Body     json.RawMessage          `json:"body"`
	Response json.RawMessage          `json:"response"`
	Timeout  float64                  `json:"timeout"` // milliseconds
}

// texts is one query value or a list of them.
type texts []provider.Text

func (t *texts) UnmarshalJSON(b []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("[")) {
		return json.Unmarshal(b, (*[]provider.Text)(t))
	}
	var one provider.Text
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	*t = texts{one}
	return nil
}

type httpResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
}

// httpModule is steier:http for one driver call.
func httpModule(env provider.Env) *host.Module {
	return host.NewModule("steier:http").
		Func("request", host.Fn(func(ctx context.Context, r httpRequest) (httpResponse, error) {
			res, err := doRequest(ctx, env, r)
			if err != nil {
				return httpResponse{}, provider.Errorf("E_HTTP", "%s", env.Secrets.Redact(err.Error()))
			}
			return res, nil
		}))
}

func doRequest(ctx context.Context, env provider.Env, r httpRequest) (httpResponse, error) {
	rawURL, err := r.URL.Resolve(env.Secrets)
	if err != nil {
		return httpResponse{}, err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return httpResponse{}, err
	}
	if len(r.Query) > 0 {
		q := u.Query()
		for k, vs := range r.Query {
			q.Del(k)
			for _, v := range vs {
				s, err := v.Resolve(env.Secrets)
				if err != nil {
					return httpResponse{}, err
				}
				q.Add(k, s)
			}
		}
		u.RawQuery = q.Encode()
	}
	body, contentType, closeBody, err := requestBody(env, r.Body)
	if err != nil {
		return httpResponse{}, err
	}
	defer closeBody()
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	timeout := DefaultHTTPTimeout
	if r.Timeout > 0 {
		timeout = time.Duration(r.Timeout * float64(time.Millisecond))
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return httpResponse{}, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range r.Headers {
		s, err := v.Resolve(env.Secrets)
		if err != nil {
			return httpResponse{}, err
		}
		req.Header.Set(k, s)
	}
	// One transport per request, without keep-alives, so nothing outlives
	// the driver call.
	tr := &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyFromEnvironment}
	if r.Socket != "" {
		sock := r.Socket
		if !filepath.IsAbs(sock) {
			sock = filepath.Join(env.Dir, sock)
		}
		tr.Proxy = nil
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}
	}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return httpResponse{}, err
	}
	defer resp.Body.Close()
	out := httpResponse{Status: resp.StatusCode, Headers: map[string]string{}}
	for k, v := range resp.Header {
		out.Headers[strings.ToLower(k)] = env.Secrets.Redact(strings.Join(v, ", "))
	}
	out.Body, err = responseBody(env, resp, r.Response)
	return out, err
}

// requestBody decodes the body forms: a string or secret handle is text, a
// lone {file} or {base64} is bytes, {tar} (with gzip) is a project folder
// as a tar stream, and anything else is JSON whose string leaves may be
// secret handles.
func requestBody(env provider.Env, raw json.RawMessage) (io.Reader, string, func(), error) {
	none := func() {}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, "", none, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, "", none, err
	}
	if m, ok := v.(map[string]any); ok {
		if p, ok := m["tar"].(string); ok && (len(m) == 1 || len(m) == 2 && m["gzip"] != nil) {
			zip, ok := m["gzip"].(bool)
			if !ok && m["gzip"] != nil {
				return nil, "", none, fmt.Errorf("body.gzip must be true or false")
			}
			return tarBody(env, p, zip)
		}
	}
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		if p, ok := m["file"].(string); ok {
			root, rel, err := projectRoot(env, p)
			if err != nil {
				return nil, "", none, err
			}
			f, err := root.Open(rel)
			root.Close()
			if err != nil {
				return nil, "", none, err
			}
			return f, "application/octet-stream", func() { f.Close() }, nil
		}
		if s, ok := m["base64"].(string); ok {
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return nil, "", none, fmt.Errorf("body.base64: %w", err)
			}
			return bytes.NewReader(b), "application/octet-stream", none, nil
		}
	}
	if isText(v) {
		var t provider.Text
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, "", none, err
		}
		s, err := t.Resolve(env.Secrets)
		if err != nil {
			return nil, "", none, err
		}
		return strings.NewReader(s), "text/plain; charset=utf-8", none, nil
	}
	resolved, err := resolveLeaves(env, v)
	if err != nil {
		return nil, "", none, err
	}
	b, err := json.Marshal(resolved)
	if err != nil {
		return nil, "", none, err
	}
	return bytes.NewReader(b), "application/json", none, nil
}

// isText reports whether v is a string or a secret handle or join.
func isText(v any) bool {
	switch t := v.(type) {
	case string:
		return true
	case map[string]any:
		if len(t) != 1 {
			return false
		}
		_, s := t["$secret"]
		_, j := t["$join"]
		return s || j
	}
	return false
}

func resolveLeaves(env provider.Env, v any) (any, error) {
	switch t := v.(type) {
	case map[string]any:
		if isText(t) {
			b, _ := json.Marshal(t)
			var x provider.Text
			if err := json.Unmarshal(b, &x); err != nil {
				return nil, err
			}
			return x.Resolve(env.Secrets)
		}
		out := make(map[string]any, len(t))
		for k, e := range t {
			r, err := resolveLeaves(env, e)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			r, err := resolveLeaves(env, e)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	}
	return v, nil
}

// responseBody reads the body as the request asked: "json", "text",
// "bytes" (base64 in JavaScript) or {file}, which writes a 2xx body to a
// project file. Without a choice, a JSON content type means json.
// Everything but a written file has every secret value replaced with ***.
func responseBody(env provider.Env, resp *http.Response, want json.RawMessage) (json.RawMessage, error) {
	var kind string
	var file struct {
		File string `json:"file"`
	}
	switch {
	case len(want) == 0 || string(want) == "null":
		kind = "text"
		if strings.Contains(resp.Header.Get("Content-Type"), "json") {
			kind = "json"
		}
	case json.Unmarshal(want, &kind) == nil:
	case json.Unmarshal(want, &file) == nil && file.File != "":
		kind = "file"
	default:
		return nil, fmt.Errorf("response must be \"json\", \"text\", \"bytes\" or {file}, not %s", want)
	}
	if kind == "file" && resp.StatusCode/100 == 2 {
		root, rel, err := projectRoot(env, file.File)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return nil, err
		}
		f, err := root.Create(rel)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(f, h), resp.Body)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"file": file.File, "bytes": n, "sha256": hex.EncodeToString(h.Sum(nil))})
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	switch kind {
	case "json":
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err == nil {
			return json.Marshal(redactLeaves(env, v))
		}
		return json.Marshal(env.Secrets.Redact(string(b)))
	case "bytes":
		return json.Marshal([]byte(env.Secrets.Redact(string(b))))
	case "text", "file":
		return json.Marshal(env.Secrets.Redact(string(b)))
	}
	return nil, fmt.Errorf("response must be \"json\", \"text\", \"bytes\" or {file}, not %q", kind)
}

func redactLeaves(env provider.Env, v any) any {
	switch t := v.(type) {
	case string:
		return env.Secrets.Redact(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[env.Secrets.Redact(k)] = redactLeaves(env, e)
		}
		return out
	case []any:
		for i, e := range t {
			t[i] = redactLeaves(env, e)
		}
		return t
	}
	return v
}
