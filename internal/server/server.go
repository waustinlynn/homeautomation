package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"html/template"
	"log/slog"
	"net/http"
	"time"
)

//go:embed web/*
var webFS embed.FS

var indexTmpl = template.Must(template.ParseFS(webFS, "web/index.html"))
var musicTmpl = template.Must(template.ParseFS(webFS, "web/music.html"))
var systemTmpl = template.Must(template.ParseFS(webFS, "web/system.html"))

// BuildInfo describes the running server instance rendered on the UI and health endpoint.
type BuildInfo struct {
	Version   string
	Commit    string
	StartedAt time.Time
	Hostname  string
}

type indexData struct {
	Hostname  string
	Version   string
	Commit    string
	StartedAt string
}

type healthResponse struct {
	Status        string  `json:"status"`
	Version       string  `json:"version"`
	Commit        string  `json:"commit"`
	UptimeSeconds float64 `json:"uptime_seconds"`
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// NewHandler builds the HTTP handler with routes and lightweight request logging.
func NewHandler(info BuildInfo, sonosSvc SonosService, spotifySvc SpotifyService, btSvc BluetoothService, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", renderPage(indexTmpl, info, logger))
	mux.HandleFunc("GET /music", renderPage(musicTmpl, info, logger))
	mux.HandleFunc("GET /system", renderPage(systemTmpl, info, logger))
	mux.HandleFunc("GET /sound", func(w http.ResponseWriter, r *http.Request) {
		target := "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
	})
	mux.HandleFunc("GET /spotify", func(w http.ResponseWriter, r *http.Request) {
		target := "/music"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
	})
	mux.HandleFunc("GET /account", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/system", http.StatusFound)
	})

	mux.HandleFunc("GET /static/style.css", serveStaticFile("web/style.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /static/app.js", serveStaticFile("web/app.js", "application/javascript; charset=utf-8"))
	mux.HandleFunc("GET /static/bluetooth.js", serveStaticFile("web/bluetooth.js", "application/javascript; charset=utf-8"))
	mux.HandleFunc("GET /static/system.js", serveStaticFile("web/system.js", "application/javascript; charset=utf-8"))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		resp := healthResponse{
			Status:        "ok",
			Version:       info.Version,
			Commit:        info.Commit,
			UptimeSeconds: time.Since(info.StartedAt).Seconds(),
		}
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(resp); err != nil {
			logger.Error("encode health response", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = buf.WriteTo(w)
	})

	registerSonosRoutes(mux, sonosSvc, logger)
	registerSpotifyRoutes(mux, spotifySvc, sonosSvc, logger)
	registerBluetoothRoutes(mux, btSvc, logger)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		mux.ServeHTTP(rec, r)
		logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"remote", r.RemoteAddr,
		)
	})
}

func renderPage(tmpl *template.Template, info BuildInfo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		data := indexData{
			Hostname:  info.Hostname,
			Version:   info.Version,
			Commit:    info.Commit,
			StartedAt: info.StartedAt.UTC().Format(time.RFC3339),
		}
		if err := tmpl.Execute(&buf, data); err != nil {
			logger.Error("render page template", "template", tmpl.Name(), "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = buf.WriteTo(w)
	}
}

func serveStaticFile(fsPath, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := webFS.ReadFile(fsPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
	}
}

// NewServer constructs an *http.Server configured with defensive timeouts for LAN serving.
func NewServer(addr string, info BuildInfo, sonosSvc SonosService, spotifySvc SpotifyService, btSvc BluetoothService, logger *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           NewHandler(info, sonosSvc, spotifySvc, btSvc, logger),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
