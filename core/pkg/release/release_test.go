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
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/release/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

// tauriPublicKey checks the signature that the Tauri signer wrote in testdata.
const tauriPublicKey = "RWRRsY/BPpfX8HpNVFnDOkch4FDlN5KF049Ajgsjg6NbCfFUaOgiGuxK"

// testdataFile returns the file that the Tauri signer signed in testdata.
func testdataFile() []byte {
	GinkgoHelper()
	return MustSucceed(fs.ReadFile(os.DirFS("testdata"), "synnax-v0.61.0-linux"))
}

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

var _ = Describe("Config", func() {
	It("Should accept the default config", func() {
		Expect(release.DefaultConfig.Validate()).To(Succeed())
	})

	It("Should trust only the current updater key", func() {
		Expect(release.DefaultConfig.PublicKeys).To(Equal([]string{
			"RWQV5XnypGZee6srtdT2W0j01RTgCv5QJtt1kpgMiwLJFuyO4f4ptFyf",
		}))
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
			"no public keys",
			func(c *release.Config) { c.PublicKeys = nil },
			"public_keys",
		),
		Entry(
			"invalid public key",
			func(c *release.Config) {
				c.PublicKeys = []string{c.PublicKeys[0], "not a key"}
			},
			"public_keys.1",
		),
		Entry(
			"public key of another algorithm",
			func(c *release.Config) {
				key := MustSucceed(base64.StdEncoding.DecodeString(c.PublicKeys[0]))
				key[1] = 'D'
				c.PublicKeys = []string{base64.StdEncoding.EncodeToString(key)}
			},
			"public_keys.0",
		),
		Entry(
			"public key with a leading space",
			func(c *release.Config) { c.PublicKeys = []string{" " + c.PublicKeys[0]} },
			"public_keys.0",
		),
		Entry(
			"public key after a line that is not an untrusted comment",
			func(c *release.Config) {
				c.PublicKeys = []string{"comment: key\n" + c.PublicKeys[0]}
			},
			"public_keys.0",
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
	)
})

var _ = Describe("Download", func() {
	var (
		files, dst string
		signer     testutil.Signer
		old        testutil.Signer
		cfg        release.Config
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
		cfg.PublicKeys = []string{signer.PublicKey, old.PublicKey}
		cfg.MLDSAKeys = map[string]string{"1": signer.MLDSAKey, "2": old.MLDSAKey}
	})

	write := func(name string, data []byte) {
		GinkgoHelper()
		path := filepath.Join(files, "core", "v0.61.0", name)
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.WriteFile(path, data, 0o644)).To(Succeed())
	}

	name := file.Name()

	// signMLDSA writes the ML-DSA signature of data in the file, signed by signer.
	signMLDSA := func(data []byte) {
		GinkgoHelper()
		write(name+".mldsa", signer.SignMLDSA("1", name, "0.61.0", data))
	}

	download := func(ctx context.Context) error {
		return release.Download(ctx, cfg, file, dst)
	}

	It("Should download a file that matches its signature", func(ctx SpecContext) {
		write(name, []byte("core"))
		write(name+".sig", signer.Sign(name, []byte("core")))
		signMLDSA([]byte("core"))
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
		write(name+".sig", old.Sign(name, []byte("core")))
		write(name+".mldsa", old.SignMLDSA("2", name, "0.61.0", []byte("core")))
		Expect(download(ctx)).To(Succeed())
		Expect(os.ReadFile(filepath.Clean(dst))).To(Equal([]byte("core")))
	})

	DescribeTable(
		"Should check a signature that the Tauri signer wrote",
		func(ctx SpecContext, key string) {
			write(name, testdataFile())
			write(
				name+".sig",
				MustSucceed(fs.ReadFile(os.DirFS("testdata"), name+".sig")),
			)
			signMLDSA(testdataFile())
			cfg.PublicKeys = []string{key}
			Expect(download(ctx)).To(Succeed())
		},
		Entry("with a bare public key", tauriPublicKey),
		Entry(
			"with a public key after its untrusted comment",
			"untrusted comment: minisign public key: 7B5E66A4F279E515\n"+tauriPublicKey,
		),
		Entry("with a public key that ends in CRLF", tauriPublicKey+"\r\n"),
	)

	// tauri returns the signature that the Tauri signer wrote in testdata, with its
	// decoded lines changed by change.
	tauri := func(change func(lines []string)) []byte {
		GinkgoHelper()
		encoded := MustSucceed(fs.ReadFile(os.DirFS("testdata"), name+".sig"))
		text := MustSucceed(base64.StdEncoding.DecodeString(string(encoded)))
		lines := strings.Split(string(text), "\n")
		change(lines)
		return []byte(
			base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\n"))),
		)
	}

	// changeBase64 changes the decoded bytes of a base64 line.
	changeBase64 := func(line *string, change func(b []byte)) {
		GinkgoHelper()
		b := MustSucceed(base64.StdEncoding.DecodeString(*line))
		change(b)
		*line = base64.StdEncoding.EncodeToString(b)
	}

	DescribeTable(
		"Should reject a changed Tauri signature",
		func(ctx SpecContext, data func() []byte, change func(lines []string)) {
			write(name, data())
			write(name+".sig", tauri(change))
			signMLDSA(data())
			cfg.PublicKeys = []string{tauriPublicKey}
			Expect(download(ctx)).To(MatchError(release.ErrSignature))
			Expect(dst).ToNot(BeAnExistingFile())
		},
		Entry(
			"for a changed file",
			func() []byte { return []byte("changed core") },
			func([]string) {},
		),
		Entry(
			"with a changed trusted comment",
			testdataFile,
			func(lines []string) {
				lines[2] = strings.Replace(lines[2], "1794192853", "1794192854", 1)
			},
		),
		Entry(
			"with a changed file signature",
			testdataFile,
			func(lines []string) {
				changeBase64(&lines[1], func(b []byte) { b[len(b)-1] ^= 1 })
			},
		),
		Entry(
			"with a changed global signature",
			testdataFile,
			func(lines []string) {
				changeBase64(&lines[3], func(b []byte) { b[0] ^= 1 })
			},
		),
		Entry(
			"with the legacy algorithm, which signs the file and not its hash",
			testdataFile,
			func(lines []string) {
				changeBase64(&lines[1], func(b []byte) { b[1] = 'd' })
			},
		),
		Entry(
			"with a space before the file signature",
			testdataFile,
			func(lines []string) { lines[1] = " " + lines[1] },
		),
		Entry(
			"with a tab after the global signature",
			testdataFile,
			func(lines []string) { lines[3] += "\t" },
		),
		Entry(
			"with no untrusted comment",
			testdataFile,
			func(lines []string) { lines[0] = "comment: signature" },
		),
	)

	DescribeTable(
		"Should reject a Tauri signature checked with another key",
		func(ctx SpecContext, key func() string) {
			write(name, testdataFile())
			write(
				name+".sig",
				MustSucceed(fs.ReadFile(os.DirFS("testdata"), name+".sig")),
			)
			signMLDSA(testdataFile())
			cfg.PublicKeys = []string{key()}
			Expect(download(ctx)).To(MatchError(release.ErrSignature))
		},
		Entry("with another key ID", func() string { return signer.PublicKey }),
		Entry("with the same key ID", func() string {
			key := MustSucceed(base64.StdEncoding.DecodeString(tauriPublicKey))
			key[len(key)-1] ^= 1
			return base64.StdEncoding.EncodeToString(key)
		}),
	)

	DescribeTable(
		"Should reject a file that its signature does not check",
		func(ctx SpecContext, data, signature func() []byte) {
			write(name, data())
			write(name+".sig", signature())
			signMLDSA(data())
			Expect(download(ctx)).To(MatchError(release.ErrSignature))
			Expect(dst).ToNot(BeAnExistingFile())
		},
		Entry(
			"signed under another name",
			func() []byte { return []byte("core") },
			func() []byte {
				return signer.Sign("synnax-driver-v0.61.0-linux", []byte("core"))
			},
		),
		Entry(
			"changed after signing",
			func() []byte { return []byte("changed core") },
			func() []byte { return signer.Sign(name, []byte("core")) },
		),
		Entry(
			"signed with another key",
			func() []byte { return []byte("core") },
			func() []byte {
				return testutil.NewSigner().Sign(name, []byte("core"))
			},
		),
		Entry(
			"signature not base64",
			func() []byte { return []byte("core") },
			func() []byte { return []byte("not a signature") },
		),
	)

	It(
		"Should return ErrNotFound when the release has no file of the name",
		func(ctx SpecContext) {
			write(name+".sig", signer.Sign(name, []byte("core")))
			signMLDSA([]byte("core"))
			Expect(download(ctx)).To(SatisfyAll(
				MatchError(release.ErrNotFound),
				MatchError(query.ErrNotFound),
			))
			Expect(dst).ToNot(BeAnExistingFile())
		},
	)

	It(
		"Should return ErrNotFound when the file has no signature",
		func(ctx SpecContext) {
			write(name, []byte("core"))
			Expect(download(ctx)).To(MatchError(release.ErrNotFound))
			Expect(dst).ToNot(BeAnExistingFile())
		},
	)

	Describe("ML-DSA signature", func() {
		BeforeEach(func() {
			write(name, []byte("core"))
			write(name+".sig", signer.Sign(name, []byte("core")))
		})

		It(
			"Should download a file that matches both signatures",
			func(ctx SpecContext) {
				signMLDSA([]byte("core"))
				Expect(download(ctx)).To(Succeed())
				Expect(os.ReadFile(filepath.Clean(dst))).To(Equal([]byte("core")))
			},
		)

		It(
			"Should reject a file whose minisign signature fails",
			func(ctx SpecContext) {
				write(name+".sig", testutil.NewSigner().Sign(name, []byte("core")))
				signMLDSA([]byte("core"))
				Expect(download(ctx)).To(MatchError(release.ErrSignature))
				Expect(dst).ToNot(BeAnExistingFile())
			},
		)

		DescribeTable(
			"Should reject a file whose ML-DSA signature fails",
			func(ctx SpecContext, statement func() []byte) {
				write(name+".mldsa", statement())
				Expect(download(ctx)).To(MatchError(release.ErrSignature))
				Expect(dst).ToNot(BeAnExistingFile())
			},
			Entry("signed with another key", func() []byte {
				return testutil.NewSigner().
					SignMLDSA("1", name, "0.61.0", []byte("core"))
			}),
			Entry("of changed data", func() []byte {
				return signer.SignMLDSA("1", name, "0.61.0", []byte("changed core"))
			}),
			Entry("of another file", func() []byte {
				return signer.SignMLDSA(
					"1",
					"synnax-driver-v0.61.0-linux",
					"0.61.0",
					[]byte("core"),
				)
			}),
			Entry("of another version", func() []byte {
				return signer.SignMLDSA("1", name, "0.61.1", []byte("core"))
			}),
			Entry("under a key ID it does not trust", func() []byte {
				return signer.SignMLDSA("3", name, "0.61.0", []byte("core"))
			}),
			Entry("empty", func() []byte { return nil }),
		)

		It(
			"Should name a release file with no ML-DSA signature",
			func(ctx SpecContext) {
				Expect(download(ctx)).To(SatisfyAll(
					MatchError(release.ErrSignature),
					Not(MatchError(release.ErrNotFound)),
					MatchError(ContainSubstring("has no ML-DSA signature")),
				))
				Expect(dst).ToNot(BeAnExistingFile())
			},
		)

		It(
			"Should reject an ML-DSA signature file over 32 kB",
			func(ctx SpecContext) {
				statement := signer.SignMLDSA("1", name, "0.61.0", []byte("core"))
				write(name+".mldsa", append(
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
			"Should accept an ML-DSA signature file of exactly 32 kB",
			func(ctx SpecContext) {
				statement := signer.SignMLDSA("1", name, "0.61.0", []byte("core"))
				write(name+".mldsa", append(
					statement,
					bytes.Repeat([]byte("\n"), 32<<10-len(statement))...,
				))
				Expect(download(ctx)).To(Succeed())
			},
		)
	})

	It("Should return the error of an invalid config", func(ctx SpecContext) {
		cfg.PublicKeys = []string{"not a key"}
		Expect(download(ctx)).To(MatchError(ContainSubstring("public_keys")))
	})

	Describe("Stall", func() {
		data := []byte("0123456789ab")

		// serve points cfg at a server that sends the signature of data and runs file
		// for the file.
		serve := func(file http.HandlerFunc) {
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					defer GinkgoRecover()
					if strings.HasSuffix(r.URL.Path, ".sig") {
						MustSucceed(w.Write(signer.Sign(name, data)))
						return
					}
					if strings.HasSuffix(r.URL.Path, ".mldsa") {
						MustSucceed(
							w.Write(signer.SignMLDSA("1", name, "0.61.0", data)),
						)
						return
					}
					file(w, r)
				},
			))
			DeferCleanup(server.Close)
			cfg.URL = server.URL
			cfg.StallTimeout = 500 * time.Millisecond
		}

		It("Should keep a download that receives data slowly", func(ctx SpecContext) {
			serve(func(w http.ResponseWriter, _ *http.Request) {
				for _, b := range data {
					MustSucceed(w.Write([]byte{b}))
					flusher, ok := w.(http.Flusher)
					Expect(ok).To(BeTrue())
					flusher.Flush()
					time.Sleep(50 * time.Millisecond)
				}
			})
			Expect(download(ctx)).To(Succeed())
			Expect(os.ReadFile(filepath.Clean(dst))).To(Equal(data))
		})

		It("Should fail when the file sends no response", func(ctx SpecContext) {
			serve(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
			Expect(download(ctx)).To(MatchError(ContainSubstring("no data for 500ms")))
		})

		It(
			"Should fail and remove the file when its data stops",
			func(ctx SpecContext) {
				serve(func(w http.ResponseWriter, r *http.Request) {
					MustSucceed(w.Write(data[:1]))
					flusher, ok := w.(http.Flusher)
					Expect(ok).To(BeTrue())
					flusher.Flush()
					<-r.Context().Done()
				})
				Expect(
					download(ctx),
				).To(MatchError(ContainSubstring("no data for 500ms")))
				Expect(dst).ToNot(BeAnExistingFile())
			},
		)
	})
})
