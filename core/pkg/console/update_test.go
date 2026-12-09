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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing/fstest"
	"time"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/console"
	. "github.com/synnaxlabs/x/testutil"
)

type platform struct {
	Signature      string `json:"signature"`
	MLDSASignature string `json:"ml_dsa_signature,omitempty"`
	URL            string `json:"url"`
}

type manifest struct {
	Version   string              `json:"version"`
	Notes     string              `json:"notes"`
	PubDate   string              `json:"pub_date"`
	Platforms map[string]platform `json:"platforms"`
}

const (
	releaseURL = "https://github.com/synnaxlabs/synnax/releases/download/" +
		"console/v0.60.1/"
	appFile        = "Synnax.app.tar.gz"
	nsisFile       = "Synnax_0.60.1_x64-setup.exe"
	msiFile        = "Synnax_0.60.1_x64_en-US.msi"
	intelFile      = "Synnax_0.60.1_x64.app.tar.gz"
	linuxSignature = "not_supported_and_tauri_requires_an_entry"
)

// release has the shape of the latest.json of a Console release, plus an Intel macOS
// entry whose file the Core does not embed.
var release = manifest{
	Version: "v0.60.1",
	Notes:   "Synnax Update",
	PubDate: "2026-10-28T22:40:43Z",
	Platforms: map[string]platform{
		"darwin-aarch64": {
			Signature:      "app-signature",
			MLDSASignature: "app-ml-dsa-signature",
			URL:            releaseURL + appFile,
		},
		"darwin-x86_64": {
			Signature:      "intel-signature",
			MLDSASignature: "intel-ml-dsa-signature",
			URL:            releaseURL + intelFile,
		},
		"linux-x86_64": {Signature: linuxSignature, URL: releaseURL + appFile},
		"windows-x86_64": {
			Signature:      "nsis-signature",
			MLDSASignature: "nsis-ml-dsa-signature",
			URL:            releaseURL + nsisFile,
		},
		"windows-x86_64-nsis": {
			Signature:      "nsis-signature",
			MLDSASignature: "nsis-ml-dsa-signature",
			URL:            releaseURL + nsisFile,
		},
		"windows-x86_64-msi": {
			Signature:      "msi-signature",
			MLDSASignature: "msi-ml-dsa-signature",
			URL:            releaseURL + msiFile,
		},
	},
}

// withoutMLDSA returns m with no ML-DSA signatures, as in the manifest of an old
// release.
func withoutMLDSA(m manifest) manifest {
	platforms := make(map[string]platform, len(m.Platforms))
	for target, p := range m.Platforms {
		p.MLDSASignature = ""
		platforms[target] = p
	}
	m.Platforms = platforms
	return m
}

var _ = Describe("Update", func() {
	var updateFS fstest.MapFS
	BeforeEach(func() {
		updateFS = fstest.MapFS{
			"latest.json":    {Data: MustSucceed(json.Marshal(release))},
			appFile:          {Data: []byte("app bundle")},
			nsisFile:         {Data: []byte("nsis installer")},
			msiFile:          {Data: []byte("msi installer")},
			appFile + ".sig": {Data: []byte("app-signature")},
			".gitkeep":       {},
		}
	})

	// open also binds the web assets, so every spec checks that the update routes win
	// over the app shell.
	open := func(fsys fstest.MapFS, insecure bool) http.Handler {
		GinkgoHelper()
		cons := MustSucceed(console.New(console.Config{
			FS:       testFS,
			UpdateFS: fsys,
			Insecure: new(insecure),
		}))
		return cons
	}

	get := func(app http.Handler, host, path string) *http.Response {
		GinkgoHelper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = host
		return serve(app, req)
	}

	It("Should finish a manifest request when the client is gone", func() {
		w := &failingWriter{header: http.Header{}}
		req := httptest.NewRequest(http.MethodGet, "/console/update/latest.json", nil)
		open(updateFS, false).ServeHTTP(w, req)
		Expect(w.status).To(Equal(http.StatusOK))
	})

	It("Should stream an update file from a Fiber app", func() {
		cons := MustSucceed(console.New(console.Config{
			FS:       testFS,
			UpdateFS: updateFS,
			Insecure: new(false),
		}))
		fiberApp := fiber.New()
		DeferCleanup(func() { Expect(fiberApp.Shutdown()).To(Succeed()) })
		cons.BindTo(fiberApp)
		// The default timeout of 1 s is too short for a race build on a loaded runner.
		cfg := fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true}
		res := MustSucceed(fiberApp.Test(
			httptest.NewRequest(http.MethodGet, "/console/update/"+nsisFile, nil),
			cfg,
		))
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		Expect(string(MustSucceed(io.ReadAll(res.Body)))).To(Equal("nsis installer"))
		Expect(res.Header.Get("Cache-Control")).To(Equal("no-store"))
		missing := MustSucceed(fiberApp.Test(
			httptest.NewRequest(http.MethodGet, "/console/update/.gitkeep", nil),
			cfg,
		))
		Expect(missing.StatusCode).To(Equal(http.StatusNotFound))
		manifest := MustSucceed(fiberApp.Test(
			httptest.NewRequest(http.MethodGet, "/console/update/latest.json", nil),
			cfg,
		))
		Expect(manifest.StatusCode).To(Equal(http.StatusOK))
	})

	getManifestJSON := func(app http.Handler, host, forwardedProto string) []byte {
		GinkgoHelper()
		req := httptest.NewRequest(http.MethodGet, "/console/update/latest.json", nil)
		req.Host = host
		if forwardedProto != "" {
			req.Header.Set("X-Forwarded-Proto", forwardedProto)
		}
		res := serve(app, req)
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		return MustSucceed(io.ReadAll(res.Body))
	}

	getManifest := func(app http.Handler, host, forwardedProto string) manifest {
		GinkgoHelper()
		var served manifest
		Expect(json.Unmarshal(
			getManifestJSON(app, host, forwardedProto),
			&served,
		)).To(Succeed())
		return served
	}

	// getPlatformFields returns the field names that the served manifest has for each
	// platform.
	getPlatformFields := func(app http.Handler) map[string][]string {
		GinkgoHelper()
		var served struct {
			Platforms map[string]map[string]json.RawMessage `json:"platforms"`
		}
		Expect(json.Unmarshal(
			getManifestJSON(app, "synnax.example.com", ""),
			&served,
		)).To(Succeed())
		fields := make(map[string][]string, len(served.Platforms))
		for target, p := range served.Platforms {
			for name := range p {
				fields[target] = append(fields[target], name)
			}
		}
		return fields
	}

	Describe("Manifest", func() {
		DescribeTable("Should point each platform at the Core that the request names",
			func(insecure bool, host, forwardedProto, base string) {
				served := getManifest(open(updateFS, insecure), host, forwardedProto)
				urls := make(map[string]string, len(served.Platforms))
				for target, p := range served.Platforms {
					urls[target] = p.URL
				}
				Expect(urls).To(Equal(map[string]string{
					"darwin-aarch64":      base + appFile,
					"linux-x86_64":        base + appFile,
					"windows-x86_64":      base + nsisFile,
					"windows-x86_64-nsis": base + nsisFile,
					"windows-x86_64-msi":  base + msiFile,
				}))
			},
			Entry(
				"over HTTP",
				true,
				"192.168.1.20:9090",
				"",
				"http://192.168.1.20:9090/console/update/",
			),
			Entry(
				"over HTTPS",
				false,
				"synnax.example.com",
				"",
				"https://synnax.example.com/console/update/",
			),
			Entry(
				"behind a proxy that ends TLS",
				true,
				"synnax.example.com",
				"https",
				"https://synnax.example.com/console/update/",
			),
			Entry(
				"with an unknown forwarded scheme",
				true,
				"synnax.example.com",
				"ftp",
				"http://synnax.example.com/console/update/",
			),
		)

		It("Should keep the version, notes, publish date, and signatures", func() {
			served := getManifest(open(updateFS, false), "synnax.example.com", "")
			Expect(served.Version).To(Equal(release.Version))
			Expect(served.Notes).To(Equal(release.Notes))
			Expect(served.PubDate).To(Equal(release.PubDate))
			signatures := make(map[string]string, len(served.Platforms))
			for target, p := range served.Platforms {
				signatures[target] = p.Signature
			}
			Expect(signatures).To(Equal(map[string]string{
				"darwin-aarch64":      "app-signature",
				"linux-x86_64":        linuxSignature,
				"windows-x86_64":      "nsis-signature",
				"windows-x86_64-nsis": "nsis-signature",
				"windows-x86_64-msi":  "msi-signature",
			}))
		})

		It("Should keep the ML-DSA signatures", func() {
			served := getManifest(open(updateFS, false), "synnax.example.com", "")
			signatures := make(map[string]string, len(served.Platforms))
			for target, p := range served.Platforms {
				signatures[target] = p.MLDSASignature
			}
			Expect(signatures).To(Equal(map[string]string{
				"darwin-aarch64":      "app-ml-dsa-signature",
				"linux-x86_64":        "",
				"windows-x86_64":      "nsis-ml-dsa-signature",
				"windows-x86_64-nsis": "nsis-ml-dsa-signature",
				"windows-x86_64-msi":  "msi-ml-dsa-signature",
			}))
		})

		It("Should leave out the ML-DSA signature of a platform that has none", func() {
			fields := getPlatformFields(open(updateFS, false))
			Expect(fields["linux-x86_64"]).
				To(ConsistOf("signature", "url"))
			Expect(fields["darwin-aarch64"]).
				To(ConsistOf("signature", "ml_dsa_signature", "url"))
		})

		It("Should serve a manifest that has no ML-DSA signatures", func() {
			updateFS["latest.json"] = &fstest.MapFile{
				Data: MustSucceed(json.Marshal(withoutMLDSA(release))),
			}
			app := open(updateFS, false)
			fields := getPlatformFields(app)
			Expect(fields).To(HaveLen(len(release.Platforms) - 1))
			for _, names := range fields {
				Expect(names).To(ConsistOf("signature", "url"))
			}
			served := getManifest(app, "synnax.example.com", "")
			Expect(served.Platforms["darwin-aarch64"].Signature).
				To(Equal("app-signature"))
		})

		It("Should drop a platform whose file the Core does not embed", func() {
			served := getManifest(open(updateFS, false), "synnax.example.com", "")
			Expect(served.Platforms).ToNot(HaveKey("darwin-x86_64"))
			Expect(served.Platforms).To(HaveLen(len(release.Platforms) - 1))
		})

		It("Should keep the manifest out of the browser cache", func() {
			res := get(
				open(updateFS, false),
				"synnax.example.com",
				"/console/update/latest.json",
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(res.Header.Get("Content-Type")).
				To(ContainSubstring("application/json"))
			Expect(res.Header.Get("Cache-Control")).To(Equal("no-store"))
		})
	})

	Describe("Files", func() {
		DescribeTable("Should serve each file that the manifest names",
			func(name string) {
				res := get(
					open(updateFS, false),
					"synnax.example.com",
					"/console/update/"+name,
				)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Cache-Control")).To(Equal("no-store"))
				body := MustSucceed(io.ReadAll(res.Body))
				Expect(body).To(Equal(updateFS[name].Data))
			},
			Entry("the macOS bundle", appFile),
			Entry("the NSIS installer", nsisFile),
			Entry("the MSI installer", msiFile),
		)

		DescribeTable("Should answer 404 for a file that the manifest does not name",
			func(name string) {
				res := get(
					open(updateFS, false),
					"synnax.example.com",
					"/console/update/"+name,
				)
				Expect(res.StatusCode).To(Equal(http.StatusNotFound))
			},
			Entry("an embedded signature", appFile+".sig"),
			Entry("the directory placeholder", ".gitkeep"),
			Entry("the file of a dropped platform", intelFile),
		)
	})

	DescribeTable("Should answer 404 when the Core embeds no update",
		func(names ...string) {
			fsys := fstest.MapFS{}
			for _, name := range names {
				fsys[name] = updateFS[name]
			}
			app := open(fsys, false)
			manifestRes := get(app, "synnax.example.com", "/console/update/latest.json")
			Expect(manifestRes.StatusCode).To(Equal(http.StatusNotFound))
			fileRes := get(app, "synnax.example.com", "/console/update/"+appFile)
			Expect(fileRes.StatusCode).To(Equal(http.StatusNotFound))
		},
		Entry("with no files"),
		Entry("with only the directory placeholder", ".gitkeep"),
		Entry("with a manifest but none of its files", "latest.json", ".gitkeep"),
	)

	DescribeTable("Should fail to open a manifest that cannot be parsed",
		func(data, msg string) {
			Expect(console.New(console.Config{
				UpdateFS: fstest.MapFS{"latest.json": {Data: []byte(data)}},
				Insecure: new(false),
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry(
			"with malformed JSON",
			"{",
			"failed to parse the Console update manifest",
		),
		Entry(
			"with a malformed URL",
			`{"platforms": {"darwin-aarch64": {"url": "%zz"}}}`,
			"failed to parse the URL of darwin-aarch64",
		),
	)
})

// failingWriter is a response writer whose client has gone away.
type failingWriter struct {
	header http.Header
	status int
}

func (w *failingWriter) Header() http.Header { return w.header }

func (w *failingWriter) WriteHeader(status int) { w.status = status }

func (*failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
