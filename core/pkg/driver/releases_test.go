// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/release"
	releasetest "github.com/synnaxlabs/synnax/pkg/release/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("Releases", func() {
	const (
		current = "0.63.1"
		name    = "synnax-driver-v0.63.1-linux"
	)
	var (
		signer    releasetest.Signer
		published map[string][]byte
		fetches   atomic.Int64
		// hold makes the source wait before it answers for a binary.
		hold func()
		cfg  driver.ReleasesConfig
	)
	publish := func(signedAs string, data []byte) {
		published[name] = data
		published[name+release.Ed25519Ext] = signer.SignEd25519(
			"1",
			signedAs,
			current,
			data,
		)
		published[name+release.MLDSAExt] = signer.SignMLDSA(
			"1",
			signedAs,
			current,
			data,
		)
	}
	get := func(h http.Handler, file string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, httptest.NewRequest(
			http.MethodGet, "/driver/update/"+file, nil,
		))
		return res
	}
	BeforeEach(func() {
		signer = releasetest.NewSigner()
		published = make(map[string][]byte)
		fetches.Store(0)
		hold = func() {}
		source := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				file := filepath.Base(r.URL.Path)
				if file == name {
					fetches.Add(1)
					hold()
				}
				data, ok := published[file]
				if !ok {
					http.NotFound(w, r)
					return
				}
				defer GinkgoRecover()
				Expect(w.Write(data)).To(Equal(len(data)))
			},
		))
		DeferCleanup(source.Close)
		cfg = driver.ReleasesConfig{
			Version: current,
			Dirname: filepath.Join(GinkgoT().TempDir(), "drivers"),
			Source: release.Config{
				URL:          source.URL,
				Ed25519Keys:  map[string]string{"1": signer.Ed25519Key},
				MLDSAKeys:    map[string]string{"1": signer.MLDSAKey},
				StallTimeout: time.Second,
				Clock:        xtime.Real,
			},
		}
	})

	It("Should download a file of its version once and serve it", func() {
		publish(name, []byte("binary"))
		r := MustOpen(driver.OpenReleases(cfg))
		for range 2 {
			res := get(r, name)
			Expect(res.Code).To(Equal(http.StatusOK))
			Expect(res.Body.String()).To(Equal("binary"))
		}
		Expect(fetches.Load()).To(BeEquivalentTo(1))
	})

	It("Should serve both signatures of a file", func() {
		publish(name, []byte("binary"))
		r := MustOpen(driver.OpenReleases(cfg))
		for _, ext := range []string{release.Ed25519Ext, release.MLDSAExt} {
			Expect(get(r, name+ext).Body.Bytes()).To(Equal(published[name+ext]))
		}
	})

	It("Should serve and keep nothing when a signature names another file", func() {
		publish("synnax-driver-v0.63.1-macos", []byte("binary"))
		r := MustOpen(driver.OpenReleases(cfg))
		res := get(r, name)
		Expect(res.Code).To(Equal(http.StatusBadGateway))
		Expect(res.Body.String()).ToNot(ContainSubstring("signature"))
		Expect(MustSucceed(os.ReadDir(cfg.Dirname))).To(BeEmpty())
	})

	It("Should serve a file of another version from its folder", func() {
		next := "synnax-driver-v0.64.0-linux"
		set := filepath.Join(cfg.Dirname, "0.64.0", next)
		Expect(os.MkdirAll(set, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(set, next), []byte("next"), 0o600)).
			To(Succeed())
		r := MustOpen(driver.OpenReleases(cfg))
		Expect(get(r, next).Body.String()).To(Equal("next"))
	})

	It("Should share a failed download between the requests that wait", func() {
		const requests = 20
		var started, done sync.WaitGroup
		started.Add(requests)
		hold = started.Wait
		r := MustOpen(driver.OpenReleases(cfg))
		for range requests {
			done.Go(func() {
				defer GinkgoRecover()
				started.Done()
				Expect(get(r, name).Code).To(Equal(http.StatusNotFound))
			})
		}
		done.Wait()
		Expect(fetches.Load()).To(BeNumerically("<", requests))
	})

	It("Should end a download when it closes", func() {
		publish(name, []byte("binary"))
		started, answer := make(chan struct{}), make(chan struct{})
		defer close(answer)
		hold = func() {
			close(started)
			<-answer
		}
		// The source sends nothing, so only Close can end the download in time.
		cfg.Source.StallTimeout = time.Minute
		r := MustOpen(driver.OpenReleases(cfg))
		code := make(chan int, 1)
		go func() {
			defer GinkgoRecover()
			code <- get(r, name).Code
		}()
		Eventually(started).Should(BeClosed())
		Expect(r.Close()).To(Succeed())
		Eventually(code).Should(Receive(Equal(http.StatusBadGateway)))
	})

	DescribeTable(
		"Should answer 404 without a download",
		func(file string, change driver.ReleasesConfig) {
			publish(name, []byte("binary"))
			r := MustOpen(driver.OpenReleases(cfg, change))
			Expect(get(r, file).Code).To(Equal(http.StatusNotFound))
			Expect(fetches.Load()).To(BeZero())
		},
		Entry(
			"another version",
			"synnax-driver-v0.64.0-linux",
			driver.ReleasesConfig{},
		),
		Entry(
			"an unknown platform",
			"synnax-driver-v0.63.1-bsd",
			driver.ReleasesConfig{},
		),
		Entry(
			"a path out of the folder",
			"synnax-driver-v/../../x",
			driver.ReleasesConfig{},
		),
		Entry(
			"downloads off",
			name,
			driver.ReleasesConfig{DownloadDisabled: new(true)},
		),
		Entry("a dev build", name, driver.ReleasesConfig{Version: "0.0.0"}),
	)

	It("Should refuse a config with no folder", func() {
		cfg.Dirname = ""
		Expect(driver.OpenReleases(cfg)).Error().
			To(MatchError(ContainSubstring("dirname")))
	})

	Describe("sets of files", func() {
		// writeFiles writes the published files of file to a new folder, and returns
		// the path of the binary.
		writeFiles := func(file string) string {
			GinkgoHelper()
			path := filepath.Join(GinkgoT().TempDir(), file)
			for _, ext := range []string{"", release.Ed25519Ext, release.MLDSAExt} {
				Expect(os.WriteFile(path+ext, published[file+ext], 0o600)).To(Succeed())
			}
			return path
		}
		add := func(path string) error {
			GinkgoHelper()
			files := make([]*os.File, 3)
			for i, ext := range []string{"", release.Ed25519Ext, release.MLDSAExt} {
				files[i] = MustSucceed(os.Open(filepath.Clean(path + ext)))
			}
			defer func() {
				for _, f := range files {
					Expect(f.Close()).To(Succeed())
				}
			}()
			src := release.Files{
				Binary: files[0], Ed25519: files[1], MLDSA: files[2],
			}
			file := MustSucceed(release.ParseName(filepath.Base(path)))
			return driver.AddRelease(cfg.Source, cfg.Dirname, file, src)
		}
		readSet := func(dir string) []string {
			GinkgoHelper()
			entries, err := os.ReadDir(dir)
			// Windows opens no folder while a rename puts it in place.
			if errors.Is(err, os.ErrNotExist) || fs.IsInUse(err) {
				return nil
			}
			Expect(err).ToNot(HaveOccurred())
			return lo.Map(
				entries,
				func(e os.DirEntry, _ int) string { return e.Name() },
			)
		}

		It("Should end with one whole set after adds beside downloads", func() {
			publish(name, []byte("binary"))
			src := writeFiles(name)
			r := MustOpen(driver.OpenReleases(cfg))
			set := filepath.Join(cfg.Dirname, current, name)
			done := make(chan struct{})
			var readers, writers sync.WaitGroup
			readers.Go(func() {
				defer GinkgoRecover()
				for {
					Expect(readSet(set)).To(Or(BeEmpty(), HaveLen(3)))
					select {
					case <-done:
						return
					default:
					}
				}
			})
			for range 20 {
				writers.Go(func() {
					defer GinkgoRecover()
					Expect(add(src)).To(Succeed())
				})
				writers.Go(func() {
					defer GinkgoRecover()
					Expect(get(r, name).Body.String()).To(Equal("binary"))
				})
			}
			writers.Wait()
			close(done)
			readers.Wait()
			Expect(readSet(cfg.Dirname)).To(ConsistOf(current))
			for _, ext := range []string{"", release.Ed25519Ext, release.MLDSAExt} {
				Expect(os.ReadFile(filepath.Clean(filepath.Join(set, name+ext)))).
					To(Equal(published[name+ext]))
			}
		})

		It("Should remove only temporary folders older than a day", func() {
			fresh := filepath.Join(cfg.Dirname, ".download-fresh")
			stale := filepath.Join(cfg.Dirname, ".download-stale")
			Expect(os.MkdirAll(fresh, 0o700)).To(Succeed())
			Expect(os.MkdirAll(stale, 0o700)).To(Succeed())
			old := time.Now().Add(-25 * time.Hour)
			Expect(os.Chtimes(stale, old, old)).To(Succeed())
			MustOpen(driver.OpenReleases(cfg))
			Expect(readSet(cfg.Dirname)).To(ConsistOf(".download-fresh"))
		})

		It("Should keep newer versions and the three newest older ones", func() {
			for _, v := range []string{
				"0.59.0", "0.60.0", "0.61.0", "0.62.4", "0.63.1", "0.64.0",
			} {
				Expect(os.MkdirAll(filepath.Join(cfg.Dirname, v), 0o700)).To(Succeed())
			}
			MustOpen(driver.OpenReleases(cfg))
			Expect(readSet(cfg.Dirname)).To(
				ConsistOf("0.60.0", "0.61.0", "0.62.4", "0.63.1", "0.64.0"),
			)
		})

		It("Should serve an added file with downloads off", func() {
			publish(name, []byte("binary"))
			Expect(add(writeFiles(name))).To(Succeed())
			r := MustOpen(driver.OpenReleases(
				cfg, driver.ReleasesConfig{DownloadDisabled: new(true)},
			))
			Expect(get(r, name).Body.String()).To(Equal("binary"))
			Expect(fetches.Load()).To(BeZero())
		})

		It("Should keep nothing of a file that does not match its signature", func() {
			publish(name, []byte("binary"))
			path := writeFiles(name)
			Expect(os.WriteFile(path, []byte("changed"), 0o600)).To(Succeed())
			Expect(add(path)).To(MatchError(release.ErrSignature))
			Expect(readSet(cfg.Dirname)).To(BeEmpty())
		})
	})
})
