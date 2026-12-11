// Package server is the local web app: a JSON API over the store plus the embedded browser files.
// It only answers on localhost and refuses cross-site requests.
package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// maxBody caps request bodies (CSV uploads are the largest).
const maxBody = 20 << 20

// Server serves the API and the browser app.
type Server struct {
	st    *store.Store
	files fs.FS
	csp   string
	now   func() time.Time
	// window: requests come straight from the desktop app's own webview, not over TCP, so the
	// checks against other sites (Host and Origin) don't apply. Everything else does.
	window bool
}

// New returns the web app's handler. files must contain static/ and dist/ (see package web).
func New(st *store.Store, files fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(files, "static/index.html")
	if err != nil {
		return nil, fmt.Errorf("read index.html: %w", err)
	}
	s := &Server{st: st, files: files, csp: contentSecurityPolicy(index), now: time.Now}
	return s.guard(s.routes()), nil
}

// NewForWindow is New for the desktop window, which serves the app in-process with no port open.
func NewForWindow(st *store.Store, files fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(files, "static/index.html")
	if err != nil {
		return nil, fmt.Errorf("read index.html: %w", err)
	}
	s := &Server{st: st, files: files, csp: contentSecurityPolicy(index), now: time.Now, window: true}
	return s.guard(s.routes()), nil
}

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.file("static/index.html", "text/html"))
	mux.HandleFunc("GET /app.css", s.file("static/app.css", "text/css"))
	mux.HandleFunc("GET /app.js", s.file("dist/app.js", "text/javascript"))
	mux.HandleFunc("GET /bricolage.woff2", s.file("static/bricolage.woff2", "font/woff2"))

	mux.HandleFunc("GET /api/contacts", s.api(s.listContacts))
	mux.HandleFunc("GET /api/contacts/{id}", s.api(s.getContact))
	mux.HandleFunc("POST /api/contacts", s.api(s.addContact))
	mux.HandleFunc("POST /api/contacts/{id}", s.api(s.updateContact))
	mux.HandleFunc("GET /api/contacts/{id}/history", s.api(s.history))
	mux.HandleFunc("POST /api/contacts/{id}/message", s.api(s.saveMessage))
	mux.HandleFunc("POST /api/contacts/{id}/draft", s.api(s.draft))
	mux.HandleFunc("POST /api/contacts/{id}/sent", s.api(s.markSent))
	mux.HandleFunc("POST /api/contacts/{id}/send", s.api(s.send))
	mux.HandleFunc("GET /api/version", s.api(s.version))
	mux.HandleFunc("POST /api/connect/{app}", s.api(s.connect))
	mux.HandleFunc("POST /api/ask-claude", s.api(s.ask))
	mux.HandleFunc("GET /api/updates", s.api(s.updates))
	mux.HandleFunc("POST /api/updates", s.api(s.saveUpdates))
	mux.HandleFunc("POST /api/tag", s.api(s.tag))
	mux.HandleFunc("POST /api/import", s.api(s.importCSV))
	mux.HandleFunc("GET /api/events", s.api(s.events))
	mux.HandleFunc("GET /api/campaigns", s.api(s.campaigns))
	mux.HandleFunc("POST /api/campaigns", s.api(s.saveCampaign))
	mux.HandleFunc("GET /api/settings", s.api(s.settings))
	mux.HandleFunc("POST /api/settings", s.api(s.saveSettings))
	mux.HandleFunc("POST /api/settings/test", s.api(s.testAgent))
	return mux
}

var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// contentSecurityPolicy allows only our own files, plus the inline theme bootstrap by hash (it must
// run before first paint), and enforces Trusted Types so no HTML string can reach the DOM.
func contentSecurityPolicy(index []byte) string {
	hashes := make([]string, 0, 1)
	for _, m := range inlineScript.FindAllSubmatch(index, -1) {
		sum := sha256.Sum256(m[1])
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return "default-src 'none'; script-src 'self' " + strings.Join(hashes, " ") + "; style-src 'self'; font-src 'self'; " +
		"connect-src 'self'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'; " +
		"require-trusted-types-for 'script'; trusted-types 'none'"
}

// guard runs before every handler: localhost only (blocks DNS rebinding), same-origin writes only
// (blocks cross-site requests), JSON bodies with a size cap, and hardening headers.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", s.csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")

		if !s.window && !localHost(r.Host) {
			writeJSON(w, http.StatusForbidden, errorBody{"forbidden"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if origin := r.Header.Get("Origin"); !s.window && origin != "http://"+r.Host {
				writeJSON(w, http.StatusForbidden, errorBody{"forbidden"})
				return
			}
			if r.Header.Get("Content-Type") != "application/json" {
				writeJSON(w, http.StatusUnsupportedMediaType, errorBody{"send application/json"})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) file(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		body, err := fs.ReadFile(s.files, name)
		if err != nil {
			http.Error(w, name+" is missing: run `make web` before building", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", contentType+"; charset=utf-8")
		_, _ = w.Write(body) // client went away; nothing to do
	}
}

type errorBody struct {
	Error string `json:"error"`
}

// api adapts a handler that returns a value or an error into JSON responses.
func (*Server) api(fn func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		if err != nil {
			code, msg := classify(err)
			if code == http.StatusInternalServerError {
				slog.Error("request failed", "path", r.URL.Path, "err", err)
			}
			writeJSON(w, code, errorBody{msg})
			return
		}
		writeJSON(w, http.StatusOK, v)
	}
}

func classify(err error) (code int, message string) {
	var invalid *store.ValidationError
	var tooBig *http.MaxBytesError
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &invalid):
		return http.StatusBadRequest, invalid.Error()
	case errors.As(err, &tooBig):
		return http.StatusRequestEntityTooLarge, "request too large"
	case errors.As(err, &syntax), errors.As(err, &typeErr), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return http.StatusBadRequest, "invalid JSON"
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, err.Error()
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("write response", "err", err) // client went away
	}
}

// localHost reports whether a Host header names this machine; anything else is DNS rebinding.
func localHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return host == "localhost" || host == "127.0.0.1"
}
