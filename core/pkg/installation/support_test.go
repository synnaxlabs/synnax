// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.yaml.in/yaml/v3"
)

var _ = Describe("SupportFile", func() {
	const secret = "hunter2-secret-value"
	var (
		dir string
		cfg installation.SupportFileConfig
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		cfg = installation.SupportFileConfig{
			ConfigPath: filepath.Join(dir, "config.yaml"),
			ReadLog:    func(int) ([]byte, error) { return []byte("one\n"), nil },
			Clock:      timetestutil.NewClock(time.Unix(1766500000, 0)),
		}
		Expect(os.WriteFile(cfg.ConfigPath, []byte("insecure: true\n"), 0o600)).
			To(Succeed())
	})
	configure := func(text string) {
		GinkgoHelper()
		Expect(os.WriteFile(cfg.ConfigPath, []byte(text), 0o600)).To(Succeed())
	}
	build := func() zip.Files {
		GinkgoHelper()
		return MustSucceed(installation.SupportFile(cfg))
	}
	config := func(files zip.Files) map[string]any {
		GinkgoHelper()
		var c map[string]any
		Expect(yaml.Unmarshal(files["config.yaml"], &c)).To(Succeed())
		return c
	}
	summary := func(files zip.Files) map[string]any {
		GinkgoHelper()
		var s map[string]any
		Expect(json.Unmarshal(files["summary.json"], &s)).To(Succeed())
		return s
	}
	text := func(files zip.Files) string {
		var b strings.Builder
		for name, data := range files {
			b.WriteString(name)
			b.Write(data)
		}
		return b.String()
	}

	Describe("Parts", func() {
		It("Should tell the version, the system, and the time", func() {
			s := summary(build())
			Expect(s).To(HaveKeyWithValue("version", version.Full()))
			Expect(s).To(HaveKeyWithValue("created", "2025-12-23T14:26:40Z"))
			Expect(s).To(HaveKeyWithValue("system", SatisfyAll(
				MatchRegexp(`\d`),
				HaveSuffix(" "+runtime.GOARCH),
			)))
			Expect(s).To(HaveKeyWithValue("problems", BeEmpty()))
		})

		It("Should ask for the last 10 MB of the log", func() {
			var limit int
			cfg.ReadLog = func(l int) ([]byte, error) {
				limit = l
				return []byte("one\n"), nil
			}
			Expect(build()).To(HaveKeyWithValue("logs/synnax.log", []byte("one\n")))
			Expect(limit).To(Equal(10 << 20))
		})

		It("Should hold the crash log", func() {
			cfg.CrashLogPath = filepath.Join(dir, "crash.log")
			Expect(
				os.WriteFile(cfg.CrashLogPath, []byte("panic\n"), 0o600),
			).To(Succeed())
			Expect(build()).To(HaveKeyWithValue("logs/crash.log", []byte("panic\n")))
		})

		It("Should hold no crash log for a Core that did not crash", func() {
			cfg.CrashLogPath = filepath.Join(dir, "crash.log")
			files := build()
			Expect(files).ToNot(HaveKey("logs/crash.log"))
			Expect(summary(files)).To(HaveKeyWithValue("problems", BeEmpty()))
		})

		It("Should hold the state of the service", func() {
			cfg.Describe = func() (string, error) { return "running", nil }
			Expect(build()).To(HaveKeyWithValue("service.txt", []byte("running")))
		})

		It("Should hold each file of the state folder", func() {
			cfg.StateDir = filepath.Join(dir, "state")
			r := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
				Dir: cfg.StateDir, Version: "0.63.0",
			}))
			r.Close(nil)
			Expect(installation.WriteHold(cfg.StateDir, installation.Hold{
				StartType: installation.StartTypeAutomatic,
			})).To(Succeed())
			Expect(build()).To(And(
				HaveKeyWithValue(
					"state/core.json",
					MustSucceed(os.ReadFile(filepath.Join(cfg.StateDir, "core.json"))),
				),
				HaveKey("state/hold.json"),
			))
		})

		It("Should tell the free disk space and the backups", func() {
			cfg.Data = dir
			s := summary(build())
			Expect(s).To(HaveKeyWithValue("free_space", BeNumerically(">", 0)))
			Expect(s).To(HaveKeyWithValue("backups", BeEmpty()))
			Expect(s).To(HaveKeyWithValue("problems", BeEmpty()))
		})
	})

	Describe("Problems", func() {
		It("Should hold no config file for a Core that has none", func() {
			cfg.ConfigPath = ""
			files := build()
			Expect(files).ToNot(HaveKey("config.yaml"))
			Expect(summary(files)).To(HaveKeyWithValue("problems", BeEmpty()))
		})

		It("Should name each part that it cannot read, and hold the others", func() {
			cfg.ConfigPath = filepath.Join(dir, "none.yaml")
			cfg.ReadLog = func(int) ([]byte, error) { return nil, errors.New("no log") }
			cfg.Describe = func() (string, error) { return "", errors.New("no service") }
			cfg.Data = filepath.Join(dir, "none")
			files := build()
			Expect(files).To(HaveLen(1))
			Expect(summary(files)).To(HaveKeyWithValue("problems", ContainElements(
				HavePrefix("config.yaml: "),
				"logs/synnax.log: no log",
				"service.txt: no service",
				HavePrefix("free space: "),
			)))
		})

		DescribeTable("Should refuse a config with no",
			func(change func(), field string) {
				change()
				Expect(installation.SupportFile(cfg)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("log", func() { cfg.ReadLog = nil }, "read_log"),
		)
	})

	Describe("Secrets", func() {
		It("Should keep the values that hold no secret", func() {
			configure(`
data: /var/lib/synnax
Listen: 0.0.0.0:9090
task-worker-count: 4
enable-integrations: [ni, opc]
auto-cert: false
license-key: ""
`)
			Expect(config(build())).To(Equal(map[string]any{
				"data":                "/var/lib/synnax",
				"Listen":              "0.0.0.0:9090",
				"task-worker-count":   4,
				"enable-integrations": []any{"ni", "opc"},
				"auto-cert":           false,
				"license-key":         "",
			}))
		})

		It("Should keep the public keys of a list of objects", func() {
			configure(`
listen:
  - address: 0.0.0.0:9090
    cert: {source: file, cert: a.crt, key: a.key}
    loopback: true
    networks: [192.168.1.0/24]
    plain-loopback: true
    token: ` + secret + `
oidc-providers:
  - name: main
    issuer: https://login.example.com
    client-secret: ` + secret + `
`)
			files := build()
			Expect(config(files)).To(Equal(map[string]any{
				"listen": []any{map[string]any{
					"address": "0.0.0.0:9090",
					"cert": map[string]any{
						"source": "file", "cert": "a.crt", "key": "a.key",
					},
					"loopback":       true,
					"networks":       []any{"192.168.1.0/24"},
					"plain-loopback": true,
					"token":          "<removed>",
				}},
				"oidc-providers": []any{map[string]any{
					"name":          "main",
					"issuer":        "https://login.example.com",
					"client-secret": "<removed>",
				}},
			}))
			Expect(text(files)).ToNot(ContainSubstring(secret))
		})

		DescribeTable(
			"Should remove",
			func(text1 string) {
				configure(text1)
				cfg.ReadLog = func(int) ([]byte, error) {
					return []byte(`{"msg":"got ` + secret + `"}` + "\n"), nil
				}
				cfg.Describe = func() (string, error) { return "with " + secret, nil }
				files := build()
				Expect(files).To(HaveKey("config.yaml"))
				Expect(files).To(HaveKeyWithValue(
					"logs/synnax.log", []byte(`{"msg":"got <removed>"}`+"\n"),
				))
				Expect(
					files,
				).To(HaveKeyWithValue("service.txt", []byte("with <removed>")))
				Expect(text(files)).ToNot(ContainSubstring(secret))
			},
			Entry("the password", "password: "+secret),
			Entry("the license key", "license-key: "+secret),
			Entry("a value in a block of its own", "license-key: |\n  "+secret+"\n"),
			Entry("the encryption key", "secrets-key: "+secret),
			Entry("a client secret", "oidc-providers: [{client-secret: "+secret+"}]"),
			Entry("text in place of the providers", "oidc-providers: "+secret),
			Entry("text in place of a provider", "oidc-providers: ["+secret+"]"),
			Entry("a key in upper case", "PASSWORD: "+secret),
			Entry("an unknown key", "api-token: "+secret),
			Entry("a key with a spelling mistake", "pass-word: "+secret),
			Entry("a list below an unknown key", "tokens: ["+secret+"]"),
			Entry("an object below an unknown key", "vault: {name: "+secret+"}"),
			Entry(
				"an unknown key of an object",
				"oidc-providers: [{token: "+secret+"}]",
			),
			Entry("an empty key of a listener", "listen: [{\"\": "+secret+"}]"),
			Entry("an object where a public key has text", "data: {token: "+secret+"}"),
			Entry("a value in a comment too", "password: "+secret+"\n# was "+secret),
			Entry("a value that an alias repeats", "password: &p "+secret+"\ndata: *p"),
			// Windows PowerShell writes both forms.
			Entry("a value after a byte order mark", "\ufeffpassword: "+secret),
			Entry(
				"a value in UTF-16",
				"\xff\xfe"+strings.Join(strings.Split("password: "+secret, ""), "\x00")+
					"\x00",
			),
		)

		It("Should remove the comments", func() {
			configure("insecure: true # the old password was " + secret + "\n")
			Expect(text(build())).ToNot(ContainSubstring(secret))
		})

		It("Should show an address in place of a listener", func() {
			configure("listen: [localhost:9090, 0.0.0.0:9091]\npassword: " + secret)
			Expect(config(build())).To(HaveKeyWithValue(
				"listen", []any{"localhost:9090", "0.0.0.0:9091"},
			))
		})

		It("Should remove a number in place of the providers", func() {
			configure("oidc-providers: 8675309123")
			Expect(config(build())).To(HaveKeyWithValue("oidc-providers", "<removed>"))
		})

		It("Should remove a value with more than one line from a public key", func() {
			configure("node-key: |\n  -----BEGIN KEY-----\n  " + secret + "\n")
			files := build()
			Expect(config(files)).To(HaveKeyWithValue("node-key", "<removed>"))
			Expect(text(files)).ToNot(ContainSubstring(secret))
		})

		It("Should remove a value that JSON writes in another form", func() {
			configure(`password: 'quote"and\slash'`)
			cfg.ReadLog = func(int) ([]byte, error) {
				return []byte(`{"msg":"got quote\"and\\slash"}`), nil
			}
			Expect(build()).To(HaveKeyWithValue(
				"logs/synnax.log", []byte(`{"msg":"got <removed>"}`),
			))
		})

		DescribeTable("Should remove a root password that the Core generated",
			func(config string) {
				cfg.ConfigPath = filepath.Join(dir, "config.yaml")
				Expect(
					os.WriteFile(cfg.ConfigPath, []byte(config), 0o600),
				).To(Succeed())
				cfg.ReadLog = func(int) ([]byte, error) {
					return []byte(
						"10:00 generated root password for a: b: " + secret + "\n" +
							"10:01 started\n",
					), nil
				}
				Expect(build()).To(HaveKeyWithValue(
					"logs/synnax.log",
					[]byte("10:00 generated root password<removed>\n10:01 started\n"),
				))
			},
			Entry("with a config file", "mem: true\n"),
			Entry("with a config file that is not valid YAML", "mem: [\n"),
		)

		It("Should not show a short value by the gaps in the log", func() {
			configure("password: core")
			cfg.ReadLog = func(int) ([]byte, error) { return []byte("the core runs"), nil }
			files := build()
			Expect(config(files)).To(HaveKeyWithValue("password", "<removed>"))
			Expect(
				files,
			).To(HaveKeyWithValue("logs/synnax.log", []byte("the core runs")))
		})

		DescribeTable(
			"Should hold no config file that it cannot read, and not quote it",
			func(content string) {
				configure(content)
				files := build()
				Expect(files).ToNot(HaveKey("config.yaml"))
				Expect(summary(files)).To(HaveKeyWithValue(
					"problems", ConsistOf("config.yaml: the file is not valid YAML"),
				))
				Expect(text(files)).ToNot(ContainSubstring(secret))
			},
			Entry("text", secret),
			Entry("a list", "- "+secret),
			Entry("a broken file", "password: \""+secret),
		)
	})
})
