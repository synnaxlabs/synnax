// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package console_test

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/console"
	. "github.com/synnaxlabs/x/testutil"
)

var testFS = fstest.MapFS{
	"index.html": &fstest.MapFile{
		Data: []byte(
			`<!doctype html><html><head><title>Synnax Console</title></head><body><div id="root"></div></body></html>`,
		),
	},
	"favicon.svg": &fstest.MapFile{
		Data: []byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><rect width="1" height="1"/></svg>`,
		),
	},
	"pluto/assets/editor.worker-abc123.js": &fstest.MapFile{
		Data: []byte(workerScript),
	},
	"assets/index-abc123.js":  &fstest.MapFile{Data: []byte(entryScript)},
	"assets/vendor-abc123.js": &fstest.MapFile{Data: []byte(vendorScript)},
	"assets/vendor-def456.js": &fstest.MapFile{Data: []byte(otherVendorScript)},
	"assets/logo-abc123.png":  &fstest.MapFile{Data: bytes.Repeat([]byte{0x89}, 4096)},
}

// vendorScript is large enough for the Console to gzip.
var (
	vendorScript      = strings.Repeat("export const v = () => {};\n", 200)
	otherVendorScript = strings.Repeat("export const w = () => {};\n", 200)
)

const (
	workerScript = `self.onmessage = () => {};`
	entryScript  = `export const main = () => {};`
)

var _ = Describe("Config", func() {
	Describe("Override", func() {
		It("Should override nil FS with a non-nil value", func() {
			base := console.Config{}
			overridden := base.Override(console.Config{FS: testFS})
			Expect(overridden.FS).To(Equal(testFS))
		})
		It("Should override non-nil FS with another non-nil value", func() {
			other := fstest.MapFS{}
			base := console.Config{FS: testFS}
			overridden := base.Override(console.Config{FS: other})
			Expect(overridden.FS).To(Equal(other))
		})
		It("Should not override non-nil FS with nil", func() {
			base := console.Config{FS: testFS}
			overridden := base.Override(console.Config{})
			Expect(overridden.FS).To(Equal(testFS))
		})
		It("Should do nothing when both are nil", func() {
			base := console.Config{}
			overridden := base.Override(console.Config{})
			Expect(overridden.FS).To(BeNil())
		})
		It("Should override UpdateFS and Insecure with non-nil values", func() {
			updateFS := fstest.MapFS{}
			base := console.Config{UpdateFS: testFS, Insecure: new(false)}
			overridden := base.Override(
				console.Config{UpdateFS: updateFS, Insecure: new(true)},
			)
			Expect(overridden.UpdateFS).To(Equal(updateFS))
			Expect(*overridden.Insecure).To(BeTrue())
		})
		It("Should not override UpdateFS and Insecure with nil", func() {
			base := console.Config{UpdateFS: testFS, Insecure: new(true)}
			overridden := base.Override(console.Config{})
			Expect(overridden.UpdateFS).To(Equal(testFS))
			Expect(*overridden.Insecure).To(BeTrue())
		})
	})

	Describe("Validate", func() {
		It("Should succeed when FS is nil", func() {
			cfg := console.Config{Insecure: new(false)}
			Expect(cfg.Validate()).To(Succeed())
		})
		It("Should succeed when FS is set", func() {
			cfg := console.Config{FS: testFS, Insecure: new(false)}
			Expect(cfg.Validate()).To(Succeed())
		})
		It("Should fail when Insecure is nil", func() {
			Expect(console.Config{}.Validate()).
				To(MatchError("insecure: must be non-nil"))
		})
	})
})

var _ = Describe("Console", func() {
	Describe("New", func() {
		It("Should use the build tag defaults when no file system is provided", func() {
			cons := MustSucceed(console.New(console.Config{Insecure: new(false)}))
			report := cons.Report()
			Expect(report["console"]).To(Or(Equal("enabled"), Equal("disabled")))
		})
		It("Should fail when Insecure is nil", func() {
			Expect(console.New()).Error().To(MatchError("insecure: must be non-nil"))
		})
	})

	Describe("Enabled", func() {
		var (
			cons *console.Console
			app  *http.ServeMux
		)
		BeforeEach(func() {
			cons = MustSucceed(
				console.New(console.Config{FS: testFS, Insecure: new(false)}),
			)
			app = http.NewServeMux()
			// The Core serves its API beside the Console.
			app.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				MustSucceed(w.Write([]byte("<p>api</p>")))
			})
			app.Handle("/", cons)
		})

		Describe("BindTo", func() {
			It("Should serve the Console from a Fiber app", func() {
				fiberApp := fiber.New()
				DeferCleanup(func() { Expect(fiberApp.Shutdown()).To(Succeed()) })
				cons.BindTo(fiberApp)
				// The default timeout of 1 s is too short for a race build on a loaded
				// runner.
				res := MustSucceed(fiberApp.Test(
					httptest.NewRequest(http.MethodGet, "/assets/index-abc123.js", nil),
					fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true},
				))
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(string(MustSucceed(io.ReadAll(res.Body)))).To(Equal(entryScript))
				Expect(res.Header.Get("X-Content-Type-Options")).To(Equal("nosniff"))
			})
		})

		Describe("ServeHTTP", func() {
			It("Should serve index.html at the root", func() {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Content-Type")).
					To(ContainSubstring("text/html"))
			})

			It("Should serve static assets", func() {
				req := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
			})

			// A module worker rejects a script served as HTML, so the SPA catch-all
			// answering this path is indistinguishable from the file being absent.
			It("Should serve a nested worker asset as JavaScript", func() {
				req := httptest.NewRequest(
					http.MethodGet,
					"/pluto/assets/editor.worker-abc123.js",
					nil,
				)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Content-Type")).
					To(ContainSubstring("javascript"))
				body := MustSucceed(io.ReadAll(res.Body))
				Expect(string(body)).To(Equal(workerScript))
			})

			It("Should serve index.html for SPA routes", func() {
				req := httptest.NewRequest(http.MethodGet, "/some/spa/route", nil)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Content-Type")).
					To(ContainSubstring("text/html"))
			})

			// A stored copy of index.html outlives the release it came from: it keeps
			// its name, so a browser that stored it would load an old shell after an
			// upgrade.
			DescribeTable("Should keep re-read files out of the browser cache",
				func(path string) {
					req := httptest.NewRequest(http.MethodGet, path, nil)
					res := serve(app, req)
					Expect(res.StatusCode).To(Equal(http.StatusOK))
					Expect(
						res.Header.Get("Cache-Control"),
					).To(Equal("no-store"))
				},
				Entry("index.html", "/"),
				Entry("an SPA route", "/some/spa/route"),
				Entry("an unhashed asset", "/favicon.svg"),
			)

			DescribeTable("Should let the browser keep hashed assets forever",
				func(path string) {
					req := httptest.NewRequest(http.MethodGet, path, nil)
					res := serve(app, req)
					Expect(res.StatusCode).To(Equal(http.StatusOK))
					Expect(res.Header.Get("Cache-Control")).
						To(Equal("public, max-age=31536000, immutable"))
				},
				Entry("a bundle asset", "/assets/index-abc123.js"),
				Entry("a nested worker asset", "/pluto/assets/editor.worker-abc123.js"),
			)

			// The app shell answers with status 200 and content type HTML, so a caller
			// expecting a file fails on the content instead of the status. A module
			// worker given HTML reports an error event carrying no message.
			DescribeTable("Should answer 404 for a file the build does not emit",
				func(path string) {
					req := httptest.NewRequest(http.MethodGet, path, nil)
					res := serve(app, req)
					Expect(res.StatusCode).To(Equal(http.StatusNotFound))
				},
				Entry("a stale bundle chunk", "/assets/index-stale.js"),
				Entry("a stale worker", "/pluto/assets/editor.worker-stale.js"),
				Entry("a missing stylesheet", "/index-stale.css"),
			)
		})

		Describe("Compression", func() {
			get := func(path, acceptEncoding string) *http.Response {
				GinkgoHelper()
				req := httptest.NewRequest(http.MethodGet, path, nil)
				if acceptEncoding != "" {
					req.Header.Set("Accept-Encoding", acceptEncoding)
				}
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				return res
			}

			It("Should send the same gzipped body to a second request", func() {
				first := get("/assets/vendor-abc123.js", "gzip")
				second := get("/assets/vendor-abc123.js", "gzip")
				Expect(second.Header.Get("Content-Encoding")).To(Equal("gzip"))
				Expect(MustSucceed(io.ReadAll(second.Body))).
					To(Equal(MustSucceed(io.ReadAll(first.Body))))
			})

			It("Should gzip the requested file when the request path changes", func() {
				// Fiber's adaptor gives the handler a path that shares memory with a
				// buffer that it reuses for the next request, which can start while
				// the handler still runs.
				buf := []byte("/assets/vendor-abc123.js")
				hooked := MustSucceed(console.New(console.Config{
					FS: openHookFS{MapFS: testFS, onOpen: func(string) {
						copy(buf, "/assets/vendor-def456.js")
					}},
					Insecure: new(false),
				}))
				req := httptest.NewRequest(http.MethodGet, string(buf), nil)
				req.URL.Path = unsafe.String(unsafe.SliceData(buf), len(buf))
				req.Header.Set("Accept-Encoding", "gzip")
				res := serve(hooked, req)
				Expect(res.Header.Get("Content-Encoding")).To(Equal("gzip"))
				gz := MustSucceed(gzip.NewReader(res.Body))
				Expect(string(MustSucceed(io.ReadAll(gz)))).To(Equal(vendorScript))
			})

			It("Should gzip a large script for a client that accepts gzip", func() {
				res := get("/assets/vendor-abc123.js", "gzip, deflate, br")
				Expect(res.Header.Get("Content-Encoding")).To(Equal("gzip"))
				Expect(res.Header.Get("Vary")).To(Equal("Accept-Encoding"))
				Expect(
					res.Header.Get("Content-Type"),
				).To(ContainSubstring("javascript"))
				gz := MustSucceed(gzip.NewReader(res.Body))
				Expect(string(MustSucceed(io.ReadAll(gz)))).To(Equal(vendorScript))
			})

			DescribeTable(
				"Should send the file as is",
				func(path, acceptEncoding string) {
					res := get(path, acceptEncoding)
					Expect(res.Header.Get("Content-Encoding")).To(BeEmpty())
				},
				Entry("to a client that does not accept gzip",
					"/assets/vendor-abc123.js", ""),
				Entry("to a client that refuses gzip",
					"/assets/vendor-abc123.js", "gzip;q=0"),
				Entry("when the file is small", "/assets/index-abc123.js", "gzip"),
				Entry(
					"when the file does not compress",
					"/assets/logo-abc123.png",
					"gzip",
				),
			)
		})

		Describe("Security headers", func() {
			DescribeTable("Should set a Content Security Policy on the app shell",
				func(path string) {
					req := httptest.NewRequest(http.MethodGet, path, nil)
					res := serve(app, req)
					Expect(res.StatusCode).To(Equal(http.StatusOK))
					csp := res.Header.Get("Content-Security-Policy")
					Expect(csp).To(ContainSubstring(
						"script-src 'self' 'unsafe-eval' 'wasm-unsafe-eval';",
					))
					Expect(csp).To(ContainSubstring("frame-ancestors 'none'"))
					Expect(res.Header.Get("X-Content-Type-Options")).
						To(Equal("nosniff"))
				},
				Entry("index.html", "/"),
				Entry("an SPA route", "/some/spa/route"),
			)

			It("Should set nosniff but no policy on a static asset", func() {
				req := httptest.NewRequest(
					http.MethodGet,
					"/assets/index-abc123.js",
					nil,
				)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("X-Content-Type-Options")).
					To(Equal("nosniff"))
				Expect(res.Header.Get("Content-Security-Policy")).To(BeEmpty())
			})

			It("Should not set security headers on an API route", func() {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				body := MustSucceed(io.ReadAll(res.Body))
				Expect(string(body)).To(Equal("<p>api</p>"))
				Expect(res.Header.Get("Content-Security-Policy")).To(BeEmpty())
				Expect(res.Header.Get("X-Content-Type-Options")).To(BeEmpty())
			})
		})

		Describe("Use", func() {
			It("Should not panic", func() {
				Expect(func() { cons.Use() }).ToNot(Panic())
			})
		})

		Describe("Report", func() {
			It("Should report as enabled", func() {
				Expect(cons.Report()["console"]).To(Equal("enabled"))
			})
		})
	})

	Describe("Disabled", func() {
		var (
			cons *console.Console
			app  http.Handler
		)
		BeforeEach(func() {
			cons = MustSucceed(console.New(console.Config{Insecure: new(false)}))
			app = cons
		})

		Describe("ServeHTTP", func() {
			It("Should serve the fallback page at the root", func() {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Content-Type")).
					To(ContainSubstring("text/html"))
				body := MustSucceed(io.ReadAll(res.Body))
				html := string(body)
				Expect(html).To(ContainSubstring("<title>Synnax Core</title>"))
				Expect(html).To(ContainSubstring("built without embedded Console"))
				Expect(html).To(ContainSubstring("<code>-tags=console</code>"))
				Expect(res.Header.Get("Content-Security-Policy")).
					To(ContainSubstring("default-src 'self'"))
			})

			It("Should answer 404 for the update manifest", func() {
				req := httptest.NewRequest(
					http.MethodGet,
					"/console/update/latest.json",
					nil,
				)
				res := serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusNotFound))
			})
		})

		Describe("Use", func() {
			It("Should not panic", func() {
				Expect(func() { cons.Use() }).ToNot(Panic())
			})
		})

		Describe("Report", func() {
			It("Should report as disabled", func() {
				Expect(cons.Report()["console"]).To(Equal("disabled"))
			})
		})
	})
})

// faultFS is a file system whose files fail in the ways that its fields name.
type faultFS struct {
	fstest.MapFS
	openFails     bool
	statFails     bool
	notSeekable   bool
	readFileFails bool
	closeFails    bool
}

func (f faultFS) Open(name string) (fs.File, error) {
	if f.openFails {
		return nil, fs.ErrPermission
	}
	file, err := f.MapFS.Open(name)
	if err != nil {
		return nil, err
	}
	if f.statFails {
		return statFailFile{file}, nil
	}
	if f.notSeekable {
		return plainFile{file}, nil
	}
	if seeker, ok := file.(io.Seeker); ok && f.closeFails {
		return closeFailFile{File: file, Seeker: seeker}, nil
	}
	return file, nil
}

func (f faultFS) ReadFile(name string) ([]byte, error) {
	if f.readFileFails {
		return nil, fs.ErrPermission
	}
	return f.MapFS.ReadFile(name)
}

// openHookFS calls onOpen each time a file opens.
type openHookFS struct {
	fstest.MapFS
	onOpen func(name string)
}

func (f openHookFS) Open(name string) (fs.File, error) {
	f.onOpen(name)
	return f.MapFS.Open(name)
}

// slowReadFS counts the files read whole and holds each read until release closes.
type slowReadFS struct {
	fstest.MapFS
	reads   *atomic.Int32
	release chan struct{}
}

func (f slowReadFS) ReadFile(name string) ([]byte, error) {
	f.reads.Add(1)
	<-f.release
	return f.MapFS.ReadFile(name)
}

// plainFile hides the Seek method of the file that it holds.
type plainFile struct{ fs.File }

type statFailFile struct{ fs.File }

func (statFailFile) Stat() (fs.FileInfo, error) { return nil, fs.ErrPermission }

type closeFailFile struct {
	fs.File
	io.Seeker
}

func (closeFailFile) Close() error { return fs.ErrClosed }

var _ = Describe("File faults", func() {
	get := func(fsys fs.FS, path string) *http.Response {
		GinkgoHelper()
		cons := MustSucceed(console.New(console.Config{FS: fsys, Insecure: new(false)}))
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		return serve(cons, req)
	}

	It("Should answer 404 when a file does not open", func() {
		res := get(faultFS{MapFS: testFS, openFails: true}, "/favicon.svg")
		Expect(res.StatusCode).To(Equal(http.StatusNotFound))
	})

	It("Should answer 500 when a file does not stat", func() {
		res := get(faultFS{MapFS: testFS, statFails: true}, "/favicon.svg")
		Expect(res.StatusCode).To(Equal(http.StatusInternalServerError))
	})

	It("Should answer 500 when a file does not seek", func() {
		res := get(faultFS{MapFS: testFS, notSeekable: true}, "/favicon.svg")
		Expect(res.StatusCode).To(Equal(http.StatusInternalServerError))
	})

	It("Should send a file that does not close", func() {
		res := get(faultFS{MapFS: testFS, closeFails: true}, "/favicon.svg")
		Expect(res.StatusCode).To(Equal(http.StatusOK))
	})

	It("Should gzip a file once for requests that arrive together", func() {
		fsys := slowReadFS{
			MapFS:   testFS,
			reads:   &atomic.Int32{},
			release: make(chan struct{}),
		}
		cons := MustSucceed(console.New(console.Config{FS: fsys, Insecure: new(false)}))
		var wg sync.WaitGroup
		responses := make([]*http.Response, 8)
		for i := range responses {
			wg.Go(func() {
				req := httptest.NewRequest(
					http.MethodGet,
					"/assets/vendor-abc123.js",
					nil,
				)
				req.Header.Set("Accept-Encoding", "gzip")
				responses[i] = serve(cons, req)
			})
		}
		Eventually(fsys.reads.Load).Should(BeEquivalentTo(1))
		Consistently(fsys.reads.Load, 100*time.Millisecond).Should(BeEquivalentTo(1))
		close(fsys.release)
		wg.Wait()
		for _, res := range responses {
			Expect(res.Header.Get("Content-Encoding")).To(Equal("gzip"))
		}
	})

	It("Should send a file as is when it does not gzip", func() {
		res := get(
			faultFS{MapFS: testFS, readFileFails: true},
			"/assets/vendor-abc123.js",
		)
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		Expect(res.Header.Get("Content-Encoding")).To(BeEmpty())
		Expect(string(MustSucceed(io.ReadAll(res.Body)))).To(Equal(vendorScript))
	})
})
