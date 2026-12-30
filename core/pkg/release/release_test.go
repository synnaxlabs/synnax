// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package release_test

import (
	"bytes"
	"context"
	"crypto/mldsa"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing/iotest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/release/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var file = release.File{
	Product:  release.Core,
	Version:  "0.61.0",
	Platform: release.Linux,
}

var _ = DescribeTable(
	"File.Name",
	func(f release.File, name string) { Expect(f.Name()).To(Equal(name)) },
	Entry("Core on Linux", file, "synnax-v0.61.0-linux"),
	Entry(
		"Core on macOS",
		release.File{Product: release.Core, Version: "0.61.0", Platform: release.MacOS},
		"synnax-v0.61.0-macos",
	),
	Entry(
		"Core on Windows",
		release.File{
			Product:  release.Core,
			Version:  "0.61.0",
			Platform: release.Windows,
		},
		"synnax-v0.61.0-windows.exe",
	),
	Entry(
		"Driver on NI Linux Real-Time",
		release.File{
			Product:  release.Driver,
			Version:  "0.61.0",
			Platform: release.NILinuxRT,
		},
		"synnax-driver-v0.61.0-nilinuxrt",
	),
	Entry(
		"Driver on Windows",
		release.File{
			Product:  release.Driver,
			Version:  "0.61.0",
			Platform: release.Windows,
		},
		"synnax-driver-v0.61.0-windows.exe",
	),
)

var _ = Describe("ParseName", func() {
	DescribeTable(
		"Should return the File of a name",
		func(name string, product release.Product, v string, p release.Platform) {
			Expect(release.ParseName(name)).To(Equal(
				release.File{Product: product, Version: v, Platform: p},
			))
		},
		Entry(nil, "synnax-v0.64.0-linux", release.Core, "0.64.0", release.Linux),
		Entry(
			nil,
			"synnax-v0.64.0-windows.exe",
			release.Core,
			"0.64.0",
			release.Windows,
		),
		Entry(
			nil,
			"synnax-driver-v0.64.0-macos",
			release.Driver,
			"0.64.0",
			release.MacOS,
		),
		Entry(
			nil,
			"synnax-driver-v0.64.0-nilinuxrt",
			release.Driver,
			"0.64.0",
			release.NILinuxRT,
		),
		Entry(
			nil,
			"synnax-driver-v0.64.0-rc.2-linux",
			release.Driver,
			"0.64.0-rc.2",
			release.Linux,
		),
	)

	DescribeTable("Should return ErrName for another name", func(name string) {
		Expect(release.ParseName(name)).Error().To(SatisfyAll(
			MatchError(release.ErrName),
			MatchError(validate.ErrValidation),
		))
	},
		Entry("empty", ""),
		Entry("another product", "synnax-console-v0.64.0-linux"),
		Entry("another platform", "synnax-driver-v0.64.0-solaris"),
		Entry("no version", "synnax-driver-v-linux"),
		Entry("a version that is not one", "synnax-driver-v0.64-linux"),
		Entry("a folder above", "synnax-driver-v../0.64.0-linux"),
		Entry("a signature", "synnax-driver-v0.64.0-linux.ed25519"),
		Entry("Windows without its extension", "synnax-driver-v0.64.0-windows"),
	)
})

var _ = Describe("Config", func() {
	It("Should accept the default config", func() {
		Expect(release.DefaultConfig.Validate()).To(Succeed())
	})

	It("Should trust only the current release signing keys", func() {
		Expect(release.DefaultConfig.Ed25519Keys).To(Equal(map[string]string{
			"1": "wgkDiRGa4D0nkhcFBL81lK7EPCUzXLSZBrn7dwtSbpU=",
		}))
		Expect(release.DefaultConfig.MLDSAKeys).To(HaveKey("1"))
		Expect(release.DefaultConfig.MLDSAKeys).To(HaveLen(1))
	})

	DescribeTable(
		"Should reject an invalid config",
		func(change func(*release.Config), field string) {
			cfg := release.DefaultConfig
			change(&cfg)
			Expect(cfg.Validate()).To(MatchError(ContainSubstring(field)))
		},
		Entry("no URL", func(c *release.Config) { c.URL = "" }, "url"),
		Entry(
			"no Ed25519 keys",
			func(c *release.Config) { c.Ed25519Keys = nil },
			"ed25519_keys",
		),
		Entry(
			"Ed25519 key that is not base64",
			func(c *release.Config) {
				c.Ed25519Keys = map[string]string{"1": "not a key"}
			},
			"ed25519_keys.1",
		),
		Entry(
			"Ed25519 key of the wrong size",
			func(c *release.Config) {
				c.Ed25519Keys = map[string]string{
					"1": base64.StdEncoding.EncodeToString(make([]byte, 31)),
				}
			},
			"ed25519_keys.1",
		),
		Entry(
			"no ML-DSA keys",
			func(c *release.Config) { c.MLDSAKeys = nil },
			"mldsa_keys",
		),
		Entry(
			"ML-DSA key that is not base64",
			func(c *release.Config) {
				c.MLDSAKeys = map[string]string{"1": "not a key"}
			},
			"mldsa_keys.1",
		),
		Entry(
			"ML-DSA key of another parameter set",
			func(c *release.Config) {
				key := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA44()))
				c.MLDSAKeys = map[string]string{
					"1": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()),
				}
			},
			"mldsa_keys.1",
		),
		Entry(
			"zero stall timeout",
			func(c *release.Config) { c.StallTimeout = 0 },
			"stall_timeout",
		),
		Entry("no clock", func(c *release.Config) { c.Clock = nil }, "clock"),
	)
})

// sign is a signing method of a testutil.Signer.
type sign func(s testutil.Signer, kid, name, version string, data []byte) []byte

// signature is one of the two signatures of a release file.
type signature struct {
	// kind names the signature in errors.
	kind string
	ext  string
	sign sign
}

var (
	ed25519Signature = signature{
		kind: "Ed25519",
		ext:  ".ed25519",
		sign: testutil.Signer.SignEd25519,
	}
	mldsaSignature = signature{
		kind: "ML-DSA",
		ext:  ".mldsa",
		sign: testutil.Signer.SignMLDSA,
	}
)

var _ = Describe("Download", func() {
	var (
		files, dst  string
		signer, old testutil.Signer
		cfg         release.Config
	)
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		files = filepath.Join(dir, "files")
		dst = filepath.Join(dir, "dst")
		signer, old = testutil.NewSigner(), testutil.NewSigner()
		server := httptest.NewServer(http.FileServer(http.Dir(files)))
		DeferCleanup(server.Close)
		cfg = release.DefaultConfig
		cfg.URL = server.URL
		cfg.Ed25519Keys = map[string]string{
			"1": signer.Ed25519Key,
			"2": old.Ed25519Key,
		}
		cfg.MLDSAKeys = map[string]string{"1": signer.MLDSAKey, "2": old.MLDSAKey}
	})

	write := func(name string, data []byte) {
		GinkgoHelper()
		path := filepath.Join(files, "core", "v0.61.0", name)
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.WriteFile(path, data, 0o644)).To(Succeed())
	}

	name := file.Name()

	// publish writes data as the file, with both of its signatures by signer.
	publish := func(data []byte) {
		GinkgoHelper()
		write(name, data)
		for _, sig := range []signature{ed25519Signature, mldsaSignature} {
			write(name+sig.ext, sig.sign(signer, "1", name, "0.61.0", data))
		}
	}

	download := func(ctx context.Context) error {
		return release.Download(ctx, cfg, file, dst)
	}

	It("Should download a file that matches its signatures", func(ctx SpecContext) {
		publish([]byte("core"))
		Expect(download(ctx)).To(Succeed())
		Expect(os.ReadFile(filepath.Clean(dst))).To(Equal([]byte("core")))
		mode := os.FileMode(0o600)
		// Windows has no Unix permission bits, so Go reports a writable file as 0666.
		if runtime.GOOS == "windows" {
			mode = 0o666
		}
		Expect(MustSucceed(os.Stat(dst)).Mode().Perm()).To(Equal(mode))
	})

	It("Should download a file signed with any of its keys", func(ctx SpecContext) {
		write(name, []byte("core"))
		write(name+".ed25519", old.SignEd25519("2", name, "0.61.0", []byte("core")))
		write(name+".mldsa", old.SignMLDSA("2", name, "0.61.0", []byte("core")))
		Expect(download(ctx)).To(Succeed())
		Expect(os.ReadFile(filepath.Clean(dst))).To(Equal([]byte("core")))
	})

	It("Should not read the minisign signature", func(ctx SpecContext) {
		publish([]byte("core"))
		write(name+".sig", []byte("not a signature"))
		Expect(download(ctx)).To(Succeed())
	})

	It(
		"Should return ErrNotFound when the release has no file of the name",
		func(ctx SpecContext) {
			publish([]byte("core"))
			Expect(os.Remove(filepath.Join(files, "core", "v0.61.0", name))).
				To(Succeed())
			Expect(download(ctx)).To(SatisfyAll(
				MatchError(release.ErrNotFound),
				MatchError(query.ErrNotFound),
			))
			Expect(dst).ToNot(BeAnExistingFile())
		},
	)

	It(
		"Should return ErrNotFound for a release that does not exist",
		func(ctx SpecContext) {
			Expect(download(ctx)).To(SatisfyAll(
				MatchError(release.ErrNotFound),
				Not(MatchError(release.ErrSignature)),
			))
			Expect(dst).ToNot(BeAnExistingFile())
		},
	)

	for _, sig := range []signature{ed25519Signature, mldsaSignature} {
		Describe(sig.kind+" signature", func() {
			BeforeEach(func() { publish([]byte("core")) })

			It(
				"Should name a release file with no "+sig.kind+" signature",
				func(ctx SpecContext) {
					Expect(os.Remove(
						filepath.Join(files, "core", "v0.61.0", name+sig.ext),
					)).To(Succeed())
					Expect(download(ctx)).To(SatisfyAll(
						MatchError(release.ErrSignature),
						Not(MatchError(release.ErrNotFound)),
						MatchError(ContainSubstring(
							"has no "+sig.kind+" signature",
						)),
					))
					Expect(dst).ToNot(BeAnExistingFile())
				},
			)

			DescribeTable(
				"Should reject a file whose "+sig.kind+" signature fails",
				func(ctx SpecContext, statement func() []byte) {
					write(name+sig.ext, statement())
					Expect(download(ctx)).To(MatchError(release.ErrSignature))
					Expect(dst).ToNot(BeAnExistingFile())
				},
				Entry("signed with another key", func() []byte {
					return sig.sign(
						testutil.NewSigner(),
						"1",
						name,
						"0.61.0",
						[]byte("core"),
					)
				}),
				Entry("of changed data", func() []byte {
					return sig.sign(signer, "1", name, "0.61.0", []byte("changed"))
				}),
				Entry("of another file", func() []byte {
					return sig.sign(
						signer,
						"1",
						"synnax-driver-v0.61.0-linux",
						"0.61.0",
						[]byte("core"),
					)
				}),
				Entry("of another version", func() []byte {
					return sig.sign(signer, "1", name, "0.61.1", []byte("core"))
				}),
				Entry("under a key ID it does not trust", func() []byte {
					return sig.sign(signer, "3", name, "0.61.0", []byte("core"))
				}),
				Entry("of the other algorithm", func() []byte {
					other := ed25519Signature
					if sig.ext == other.ext {
						other = mldsaSignature
					}
					return other.sign(signer, "1", name, "0.61.0", []byte("core"))
				}),
				Entry("empty", func() []byte { return nil }),
			)

			It(
				"Should reject a "+sig.kind+" signature file over 32 kB",
				func(ctx SpecContext) {
					statement := sig.sign(signer, "1", name, "0.61.0", []byte("core"))
					write(name+sig.ext, append(
						statement,
						bytes.Repeat([]byte("\n"), 32<<10)...,
					))
					Expect(download(ctx)).To(SatisfyAll(
						MatchError(release.ErrSignature),
						MatchError(ContainSubstring("larger than 32768 bytes")),
					))
					Expect(dst).ToNot(BeAnExistingFile())
				},
			)

			It(
				"Should accept a "+sig.kind+" signature file of exactly 32 kB",
				func(ctx SpecContext) {
					statement := sig.sign(signer, "1", name, "0.61.0", []byte("core"))
					write(name+sig.ext, append(
						statement,
						bytes.Repeat([]byte("\n"), 32<<10-len(statement))...,
					))
					Expect(download(ctx)).To(Succeed())
				},
			)
		})
	}

	It("Should return the error of an invalid config", func(ctx SpecContext) {
		cfg.Ed25519Keys = map[string]string{"1": "not a key"}
		Expect(download(ctx)).To(MatchError(ContainSubstring("ed25519_keys")))
	})

	Describe("DownloadSigned", func() {
		It("Should write the file and its signatures", func(ctx SpecContext) {
			publish([]byte("core"))
			Expect(release.DownloadSigned(ctx, cfg, file, dst)).To(Succeed())
			for _, ext := range []string{"", release.Ed25519Ext, release.MLDSAExt} {
				source := filepath.Join(files, "core", "v0.61.0", name+ext)
				Expect(os.ReadFile(filepath.Clean(dst + ext))).
					To(Equal(MustSucceed(os.ReadFile(filepath.Clean(source)))))
			}
		})

		It("Should leave no file when a signature fails", func(ctx SpecContext) {
			publish([]byte("core"))
			write(name, []byte("changed"))
			Expect(release.DownloadSigned(ctx, cfg, file, dst)).
				To(MatchError(release.ErrSignature))
			for _, ext := range []string{"", release.Ed25519Ext, release.MLDSAExt} {
				Expect(dst + ext).ToNot(BeAnExistingFile())
			}
		})

		It("Should leave no file when it cannot write a signature",
			func(ctx SpecContext) {
				publish([]byte("core"))
				Expect(os.MkdirAll(dst+release.MLDSAExt, 0o755)).To(Succeed())
				Expect(release.DownloadSigned(ctx, cfg, file, dst)).
					To(MatchError(ContainSubstring(release.MLDSAExt)))
				Expect(dst).ToNot(BeAnExistingFile())
				Expect(dst + release.Ed25519Ext).ToNot(BeAnExistingFile())
			})
	})

	Describe("Write", func() {
		var binary, ed25519Sig, mldsaSig []byte
		BeforeEach(func() {
			binary = []byte("core")
			ed25519Sig = signer.SignEd25519("1", name, "0.61.0", binary)
			mldsaSig = signer.SignMLDSA("1", name, "0.61.0", binary)
		})

		writeTo := func(dst string) error {
			return release.Write(cfg, file, release.Files{
				Binary:  bytes.NewReader(binary),
				Ed25519: bytes.NewReader(ed25519Sig),
				MLDSA:   bytes.NewReader(mldsaSig),
			}, dst)
		}
		expectNoFiles := func() {
			GinkgoHelper()
			for _, ext := range []string{"", release.Ed25519Ext, release.MLDSAExt} {
				Expect(dst + ext).ToNot(BeAnExistingFile())
			}
		}

		It("Should write files that match", func() {
			Expect(writeTo(dst)).To(Succeed())
			Expect(os.ReadFile(filepath.Clean(dst))).To(Equal(binary))
			Expect(os.ReadFile(filepath.Clean(dst + release.Ed25519Ext))).
				To(Equal(ed25519Sig))
			Expect(os.ReadFile(filepath.Clean(dst + release.MLDSAExt))).
				To(Equal(mldsaSig))
		})

		DescribeTable("Should leave no file of a set that does not match",
			func(change func(), message string) {
				change()
				Expect(writeTo(dst)).To(SatisfyAll(
					MatchError(release.ErrSignature),
					MatchError(ContainSubstring(name+message)),
				))
				expectNoFiles()
			},
			Entry("a changed binary", func() { binary = []byte("changed") }, ""),
			Entry("an empty Ed25519 signature", func() { ed25519Sig = nil }, ""),
			Entry("an empty ML-DSA signature", func() { mldsaSig = nil }, ""),
			Entry("an Ed25519 signature that is too large", func() {
				ed25519Sig = make([]byte, 64<<10)
			}, ".ed25519 is larger than"),
			Entry("an ML-DSA signature that is too large", func() {
				mldsaSig = make([]byte, 64<<10)
			}, ".mldsa is larger than"),
		)

		It("Should leave no file when it cannot read the binary", func() {
			failed := errors.New("disk failed")
			Expect(release.Write(cfg, file, release.Files{
				Binary: io.MultiReader(
					bytes.NewReader(binary), iotest.ErrReader(failed),
				),
				Ed25519: bytes.NewReader(ed25519Sig),
				MLDSA:   bytes.NewReader(mldsaSig),
			}, dst)).To(MatchError(failed))
			expectNoFiles()
		})

		It("Should return the error of a folder that does not exist", func() {
			Expect(writeTo(filepath.Join(dst, "file"))).
				To(MatchError(os.ErrNotExist))
		})
	})

	Describe("Stall", func() {
		const stall = time.Minute
		data := []byte("0123456789ab")

		var (
			clock *timetestutil.Clock
			// statementDelay is how long the server takes to send each statement.
			statementDelay time.Duration
		)
		BeforeEach(func() {
			clock = timetestutil.NewClock(time.Unix(0, 0))
			statementDelay = 0
		})

		// serve points cfg at a server that sends the signatures of data and runs file
		// for the file.
		serve := func(file http.HandlerFunc) {
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					defer GinkgoRecover()
					if strings.HasSuffix(r.URL.Path, name) {
						file(w, r)
						return
					}
					// Only the request for this statement can stall.
					Expect(clock.Pending()).To(Equal(1))
					clock.Advance(statementDelay)
					sign := signer.SignEd25519
					if strings.HasSuffix(r.URL.Path, ".mldsa") {
						sign = signer.SignMLDSA
					}
					MustSucceed(w.Write(sign("1", name, "0.61.0", data)))
				},
			))
			DeferCleanup(server.Close)
			cfg.URL = server.URL
			cfg.StallTimeout = stall
			cfg.Clock = clock
		}

		// send sends b to the client now.
		send := func(w http.ResponseWriter, b []byte) {
			GinkgoHelper()
			MustSucceed(w.Write(b))
			Expect(http.NewResponseController(w).Flush()).To(Succeed())
		}

		It(
			"Should not count the wait for the statements against the file",
			func(ctx SpecContext) {
				statementDelay = stall - time.Second
				serve(func(w http.ResponseWriter, _ *http.Request) {
					MustSucceed(w.Write(data))
				})
				Expect(download(ctx)).To(Succeed())
				Expect(os.ReadFile(filepath.Clean(dst))).To(Equal(data))
			},
		)

		It(
			"Should keep a download that receives data slowly",
			func(ctx SpecContext) {
				serve(func(w http.ResponseWriter, r *http.Request) {
					for _, b := range data {
						send(w, []byte{b})
						// The client waits the full timeout again after each byte.
						Eventually(r.Context(), clock.Deadlines).
							Should(HaveExactElements(clock.Now().Add(stall)))
						clock.Advance(stall - time.Second)
					}
				})
				Expect(download(ctx)).To(Succeed())
				Expect(os.ReadFile(filepath.Clean(dst))).To(Equal(data))
			},
			SpecTimeout(time.Minute),
		)

		It("Should fail when the file sends no response", func(ctx SpecContext) {
			serve(func(_ http.ResponseWriter, r *http.Request) {
				clock.Advance(stall)
				<-r.Context().Done()
			})
			Expect(download(ctx)).To(MatchError(ContainSubstring("no data for 1m0s")))
		}, SpecTimeout(time.Minute))

		It(
			"Should fail and remove the file when its data stops",
			func(ctx SpecContext) {
				serve(func(w http.ResponseWriter, r *http.Request) {
					send(w, data[:1])
					Eventually(r.Context(), os.ReadFile).
						WithArguments(filepath.Clean(dst)).
						Should(Equal(data[:1]))
					Eventually(r.Context(), clock.Pending).Should(Equal(1))
					clock.Advance(stall)
					<-r.Context().Done()
				})
				Expect(
					download(ctx),
				).To(MatchError(ContainSubstring("no data for 1m0s")))
				Expect(dst).ToNot(BeAnExistingFile())
			},
			SpecTimeout(time.Minute),
		)
	})
})
