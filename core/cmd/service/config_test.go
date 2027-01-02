// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/service"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.yaml.in/yaml/v3"
)

var _ = Describe("WriteConfig", func() {
	var path string
	// install writes a new service config file from the start flags in args, and
	// returns the settings in the file.
	install := func(args ...string) map[string]any {
		GinkgoHelper()
		cmd := &cobra.Command{}
		cmdstart.AddFlags(cmd)
		Expect(cmd.ParseFlags(args)).To(Succeed())
		Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
		Expect(service.WriteConfig(GinkgoWriter, path)).To(Succeed())
		settings := make(map[string]any)
		data := MustSucceed(os.ReadFile(filepath.Clean(path)))
		Expect(yaml.Unmarshal(data, &settings)).To(Succeed())
		return settings
	}

	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
		path = filepath.Join(GinkgoT().TempDir(), "synnax", "config.yaml")
	})

	It("Should write the config version", func() {
		Expect(install()).To(HaveKeyWithValue(
			cmdstart.FlagConfigVersion,
			cmdstart.ServiceConfigVersion,
		))
	})

	It("Should leave out fips when the operator does not give the flag", func() {
		settings := install()
		Expect(settings).ToNot(HaveKey(cmdstart.FlagFIPS))
		Expect(settings).To(HaveKey(cmdstart.FlagInsecure))
	})

	It("Should write a false fips flag", func() {
		Expect(install("--fips=false")).
			To(HaveKeyWithValue(cmdstart.FlagFIPS, false))
	})

	It("Should write a true fips flag", func() {
		Expect(install("--fips")).To(HaveKeyWithValue(cmdstart.FlagFIPS, true))
	})

	DescribeTable(
		"Should write a number that the Core can pick only when the operator "+
			"gives the flag",
		func(flag string) {
			Expect(install()).ToNot(HaveKey(flag))
			Expect(os.Remove(path)).To(Succeed())
			Expect(install("--" + flag + "=20")).To(HaveKeyWithValue(flag, 20))
		},
		Entry("the disk reserve", cmdstart.FlagDiskReserve),
		Entry("the background disk rate", cmdstart.FlagBackgroundDiskRate),
	)

	DescribeTable("Should leave out the settings of the install", func(key string) {
		viper.Set(key, "value")
		Expect(install()).ToNot(HaveKey(key))
	},
		Entry("the start with the computer", "auto-start"),
		Entry("the config file that the install read", "config"),
		Entry("the copy of the data", "copy-data"),
	)

	It("Should keep a config file that exists", func() {
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.WriteFile(path, []byte("listen: localhost:9091\n"), 0o600)).
			To(Succeed())
		Expect(install("--fips")).To(Equal(map[string]any{
			"listen": "localhost:9091",
		}))
	})

	It("Should write no file when a setting has another type", func() {
		cmd := &cobra.Command{}
		cmdstart.AddFlags(cmd)
		Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
		viper.Set(cmdstart.FlagInsecure, "yes")
		Expect(service.WriteConfig(GinkgoWriter, path)).To(And(
			MatchError(validate.ErrValidation),
			MatchError(HavePrefix(`invalid --insecure: "yes" is not true or false`)),
		))
		Expect(path).ToNot(BeAnExistingFile())
	})

	It("Should refuse a flag of only the install command with another type", func() {
		cmd, _ := MustSucceed2(service.NewCmd().Find([]string{"install"}))
		cmd.Flags().VisitAll(func(flag *pflag.Flag) {
			if flag.Name == "encrypt" || flag.Name == "auto-start" {
				viper.Set(flag.Name, "yes")
			}
		})
		// Only the first step runs, so a failure of the spec installs no service.
		Expect(cmd.PreRunE(cmd, nil)).To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`"yes" is not true or false`)),
		))
	})

	Describe("--encrypt", func() {
		// encrypted is what the installers ask for.
		encrypted := func(args ...string) map[string]any {
			GinkgoHelper()
			viper.Set("encrypt", true)
			return install(args...)
		}

		BeforeEach(func() {
			// The default folder can hold the certificates of a real Core.
			viper.SetDefault(cmdcert.FlagCertsDir, GinkgoT().TempDir())
		})

		It("Should serve TLS to programs on this computer only", func() {
			settings := encrypted()
			Expect(settings).To(And(
				HaveKeyWithValue(cmdstart.FlagInsecure, false),
				HaveKeyWithValue("listen", []any{map[string]any{
					"address":        "localhost:9090",
					"loopback":       true,
					"plain-loopback": true,
					"cert":           map[string]any{"source": "auto"},
				}}),
				Not(HaveKey("encrypt")),
			))
		})

		It("Should keep the port that the operator gives", func() {
			Expect(encrypted("--listen=localhost:9191")["listen"]).
				To(ConsistOf(HaveKeyWithValue("address", "localhost:9191")))
		})

		It("Should write nothing for a host that is not this computer", func() {
			cmd := &cobra.Command{}
			cmdstart.AddFlags(cmd)
			Expect(cmd.ParseFlags([]string{"--listen=core.example.com:9090"})).
				To(Succeed())
			Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
			viper.Set("encrypt", true)
			Expect(service.WriteConfig(GinkgoWriter, path)).
				To(MatchError(validate.ErrValidation))
			Expect(path).ToNot(BeAnExistingFile())
		})

		DescribeTable("Should write nothing beside one file of a CA pair",
			func(gone, left string) {
				certs := GinkgoT().TempDir()
				Expect(MustSucceed(cert.NewFactory(cert.FactoryConfig{
					CertsDir: certs,
					KeySize:  testutil.SmallKeySize,
				})).CreateCAPair()).To(Succeed())
				Expect(os.Remove(filepath.Join(certs, gone))).To(Succeed())
				before := testutil.ReadDir(certs)
				cmd := &cobra.Command{}
				cmdstart.AddFlags(cmd)
				Expect(cmd.ParseFlags([]string{"--certs-dir=" + certs})).To(Succeed())
				Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
				viper.Set("encrypt", true)
				Expect(service.WriteConfig(GinkgoWriter, path)).To(And(
					MatchError(
						func(err error) bool { return errors.Is(err, cert.ErrInvalid) },
						"cert.ErrInvalid",
					),
					MatchError(ContainSubstring("has "+left+" but not "+gone)),
				))
				Expect(path).ToNot(BeAnExistingFile())
				Expect(testutil.ReadDir(certs)).To(Equal(before))
			},
			Entry("the certificate", "ca.key", "ca.crt"),
			Entry("the key", "ca.crt", "ca.key"),
		)

		It("Should leave the certificates folder to the Core", func() {
			certs := filepath.Join(GinkgoT().TempDir(), "certs")
			encrypted("--certs-dir=" + certs)
			Expect(certs).ToNot(BeAnExistingFile())
		})

		It("Should keep a config file that exists, byte for byte", func() {
			const config = "# Ask Ana before a change.\nlisten:   localhost:9091\n" +
				"insecure: true\n"
			Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
			Expect(os.WriteFile(path, []byte(config), 0o600)).To(Succeed())
			encrypted()
			Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo(config))
		})
	})

	Describe("File system errors", func() {
		BeforeEach(func() {
			if runtime.GOOS == "windows" {
				Skip("Windows reports these errors with other codes")
			}
		})

		It("Should fail when the path is below a file", func() {
			parent := filepath.Join(GinkgoT().TempDir(), "file")
			Expect(os.WriteFile(parent, nil, 0o600)).To(Succeed())
			path = filepath.Join(parent, "config.yaml")
			Expect(
				service.WriteConfig(GinkgoWriter, path),
			).To(MatchError(syscall.ENOTDIR))
		})

		It("Should fail when the folder cannot be made", func() {
			dir := filepath.Join(GinkgoT().TempDir(), "synnax")
			Expect(
				os.Symlink(filepath.Join(GinkgoT().TempDir(), "missing"), dir),
			).To(Succeed())
			Expect(
				service.WriteConfig(GinkgoWriter, filepath.Join(dir, "config.yaml")),
			).
				To(MatchError(fs.ErrExist))
		})

		It("Should fail when the file cannot be written", func() {
			Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
			Expect(os.Symlink(filepath.Join(GinkgoT().TempDir(), "a", "b"), path)).
				To(Succeed())
			Expect(
				service.WriteConfig(GinkgoWriter, path),
			).To(MatchError(fs.ErrNotExist))
		})
	})
})

var _ = Describe("The settings in the status", func() {
	format := func(info service.StatusInfo) string {
		cmd, out := &cobra.Command{}, new(bytes.Buffer)
		cmd.SetOut(out)
		service.FormatStatus(cmd, info)
		return out.String()
	}

	It("Should show the settings", func() {
		Expect(format(service.StatusInfo{
			ConfigPath: "config.yaml",
			DataDir:    "data",
			LogFile:    "synnax.log",
			CertsDir:   "certs",
			Listen:     "localhost:9090",
			Insecure:   true,
		})).To(And(
			ContainSubstring("Config file:  config.yaml\n"),
			ContainSubstring("Data dir:     data\n"),
			ContainSubstring("Log file:     synnax.log\n"),
			ContainSubstring("Certs dir:    certs\n"),
			ContainSubstring("Listen:       localhost:9090\n"),
			ContainSubstring("Insecure:     true\n"),
		))
	})

	DescribeTable("Files with no settings", func(err error, want string) {
		Expect(format(service.StatusInfo{ConfigError: err})).
			To(ContainSubstring(want))
	},
		Entry("closed to the user", &fs.PathError{Err: fs.ErrPermission},
			"(Only an administrator can read it)"),
		Entry("missing", &fs.PathError{Err: fs.ErrNotExist},
			"(No config file found)"),
		Entry("not valid", errors.New("line 3"),
			"(Error reading config: line 3)"),
		Entry("empty", nil, "(No settings found)"),
	)
})
