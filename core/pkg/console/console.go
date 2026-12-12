// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package console serves the web Console UI from the Core. It also serves the update
// manifest of the desktop Console.
package console

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

//go:embed fallback.html
var fallbackFS embed.FS

// Config is the configuration for creating a Console.
type Config struct {
	// FS is the filesystem containing the Console assets. When nil, the Console serves
	// a fallback page indicating that it is not available.
	FS fs.FS
	// UpdateFS is the file system containing the desktop Console update: the Tauri
	// updater manifest latest.json and the files that it names.
	UpdateFS fs.FS
	// Insecure is true when the Core serves HTTP without TLS. It sets the scheme of the
	// download URLs in the update manifest when a request has no X-Forwarded-Proto.
	Insecure *bool
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.FS = override.Nil(c.FS, other.FS)
	c.UpdateFS = override.Nil(c.UpdateFS, other.UpdateFS)
	c.Insecure = override.Nil(c.Insecure, other.Insecure)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New("console")
	v.NotNil("insecure", c.Insecure)
	return v.Error()
}

// Console serves the web-based console UI. When an FS is provided, it serves the
// embedded Console assets. Otherwise, it serves a fallback page indicating that the
// Console is not available.
type Console struct {
	fs     fs.FS
	update update
	scheme string
	mux    *http.ServeMux
	// gzipped holds the gzipped body of each compressible file, by name, once a client
	// that accepts gzip asks for it. The files never change, so neither do the bodies.
	gzipped   map[string]*gzippedFile
	gzippedMu sync.Mutex
}

var _ http.Handler = (*Console)(nil)

// New creates a new Console. A file system that the config leaves nil comes from the
// build: with -tags=console, the embedded Console assets and update files. Otherwise,
// the Console serves a fallback page and no update. New returns an error if Insecure is
// nil or the update manifest cannot be parsed.
func New(cfgs ...Config) (*Console, error) {
	cfg, err := config.New(Config{FS: defaultFS, UpdateFS: defaultUpdateFS}, cfgs...)
	if err != nil {
		return nil, err
	}
	upd, err := openUpdate(cfg.UpdateFS)
	if err != nil {
		return nil, err
	}
	c := &Console{
		fs:      cfg.FS,
		update:  upd,
		scheme:  lo.Ternary(*cfg.Insecure, "http", "https"),
		gzipped: make(map[string]*gzippedFile),
	}
	c.mux = c.newMux()
	return c, nil
}

// Cache policies for the two kinds of file the Console build emits. A hashed asset name
// changes with its content, so a browser may keep it forever. Every other name survives
// a release, so a browser must not store it.
const (
	immutableCacheControl = "public, max-age=31536000, immutable"
	noStoreCacheControl   = "no-store"
)

// Directory Vite emits content-hashed files into, at the bundle root and under pluto/.
const hashedAssetDir = "assets"

// ServeHTTP implements http.Handler. It serves the Console, the desktop Console update
// manifest at /console/update/latest.json, and each file that the manifest names at
// /console/update/<name>. The update routes answer 404 when the Core embeds no update.
func (c *Console) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Fiber's adaptor can reuse the memory of the path while the handler still runs,
	// and the gzip cache keeps names past the request.
	u := *r.URL
	u.Path = strings.Clone(u.Path)
	r = r.WithContext(r.Context())
	r.URL = &u
	c.mux.ServeHTTP(&securityHeaderWriter{ResponseWriter: w}, r)
}

// BindTo serves the Console from app, for the Core while it still runs Fiber.
func (c *Console) BindTo(app *fiber.App) {
	h := adaptor.HTTPHandler(c)
	app.Get(updatePath+manifestName, h)
	// The adaptor holds a whole response in memory, so the large update files stream
	// from Fiber instead.
	app.Get(updatePath+":name", c.streamUpdateFile)
	app.Get("/", h)
	app.Get("/*", h)
}

// Use implements freighter.Transport.
func (*Console) Use(...freighter.Middleware) {}

func (c *Console) newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+updatePath+manifestName, c.sendUpdateManifest)
	mux.HandleFunc("GET "+updatePath+"{name}", c.sendUpdateFile)
	if !c.enabled() {
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			c.sendFile(w, r, c.fs, "fallback.html", noStoreCacheControl)
		})
		return mux
	}
	mux.HandleFunc("GET /", c.sendAsset)
	return mux
}

// sendAsset sends the file at the request path, or the app shell for a path that names
// no file.
func (c *Console) sendAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name != "" && isFile(c.fs, name) {
		c.sendFile(w, r, c.fs, name, cacheControl(r.URL.Path))
		return
	}
	// A file the build no longer emits must answer 404. Handing it the app shell fails
	// the caller in whatever way its content type happens to break: a module worker
	// given HTML reports an error event with no message at all.
	if path.Ext(r.URL.Path) != "" {
		http.NotFound(w, r)
		return
	}
	c.sendFile(w, r, c.fs, "index.html", noStoreCacheControl)
}

func isFile(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}

// minCompressedSize is the smallest file that the Console gzips. A smaller file gains
// less from compression than the encoding header costs.
const minCompressedSize = 1024

// sendFile sends the named file of fsys. It sends a compressible file gzipped to a
// client that accepts gzip.
func (c *Console) sendFile(
	w http.ResponseWriter,
	r *http.Request,
	fsys fs.FS,
	name string,
	cache string,
) {
	f, err := fsys.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() {
		if err := f.Close(); err != nil {
			zap.S().Debugw("failed to close console file", "error", err)
		}
	}()
	info, err := f.Stat()
	if err != nil {
		zap.S().Warnw("failed to stat console file", "error", err)
		http.Error(w, "unreadable file", http.StatusInternalServerError)
		return
	}
	content, seekable := f.(io.ReadSeeker)
	if !seekable {
		http.Error(w, "unreadable file", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", cache)
	contentType := mime.TypeByExtension(path.Ext(name))
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	if compressible(contentType) && info.Size() >= minCompressedSize {
		h.Add("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			body, err := c.gzip(fsys, name)
			if err != nil {
				zap.S().Warnw(
					"failed to gzip console file",
					"name", info.Name(),
					"error", err,
				)
			} else {
				h.Set("Content-Encoding", "gzip")
				content = bytes.NewReader(body)
			}
		}
	}
	http.ServeContent(w, r, name, time.Time{}, content)
}

// gzippedFile is the gzipped body of one file. Requests that arrive while the body
// compresses wait for it, so each file compresses once.
type gzippedFile struct {
	once sync.Once
	body []byte
	err  error
}

// gzip returns the gzipped body of the named file of fsys.
func (c *Console) gzip(fsys fs.FS, name string) ([]byte, error) {
	c.gzippedMu.Lock()
	f, ok := c.gzipped[name]
	if !ok {
		f = &gzippedFile{}
		c.gzipped[name] = f
	}
	c.gzippedMu.Unlock()
	f.once.Do(func() { f.body, f.err = compress(fsys, name) })
	return f.body, f.err
}

func compress(fsys fs.FS, name string) ([]byte, error) {
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	_, err = gz.Write(raw)
	if err = errors.Join(err, gz.Close()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// compressible reports whether a body of contentType shrinks when gzipped.
func compressible(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	return strings.HasPrefix(mediaType, "text/") ||
		slices.Contains([]string{
			"application/javascript",
			"application/json",
			"application/wasm",
			"image/svg+xml",
		}, mediaType)
}

func acceptsGzip(r *http.Request) bool {
	header := r.Header.Values("Accept-Encoding")
	return len(header) > 0 &&
		xhttp.Negotiate(header, []string{"gzip"}, xhttp.AcceptsCoding) == "gzip"
}

// contentSecurityPolicy allows connections to any host so the Console can reach a Core
// at any address.
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-eval' 'wasm-unsafe-eval'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; " +
	"font-src 'self' data:; " +
	"connect-src 'self' data: http: https: ws: wss:; " +
	"worker-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'none'; " +
	"frame-src 'none'; " +
	"frame-ancestors 'none'"

// securityHeaderWriter sets nosniff on each response, and the Content Security Policy
// on an HTML one, when the handler writes its status.
type securityHeaderWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

// WriteHeader implements http.ResponseWriter.
func (w *securityHeaderWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(h.Get("Content-Type"), "text/html") {
			h.Set("Content-Security-Policy", contentSecurityPolicy)
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

// Write implements http.ResponseWriter.
func (w *securityHeaderWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

// cacheControl returns the cache policy for the file served at the given request path.
func cacheControl(reqPath string) string {
	if slices.Contains(strings.Split(reqPath, "/"), hashedAssetDir) {
		return immutableCacheControl
	}
	return noStoreCacheControl
}

// Report implements alamos.ReportProvider.
func (c *Console) Report() alamos.Report {
	value := "disabled"
	if c.enabled() {
		value = "enabled"
	}
	return alamos.Report{"console": value}
}

func (c *Console) enabled() bool { return c.fs != fallbackFS }
