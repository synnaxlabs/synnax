// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package service_test

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/pkg/installation"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

const adminsSID = "S-1-5-32-544"

var _ = Describe("The status command", func() {
	It("Should go on when it cannot read the state of the Core", func() {
		GinkgoT().Setenv("ProgramData", GinkgoT().TempDir())
		dir := installation.StateDir()
		testutil.MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:     dir,
			Version: "0.64.0",
		})).Close(nil)
		Expect(os.WriteFile(
			filepath.Join(dir, "core.json"),
			[]byte(`{"phase": "paused"}`),
			0o600,
		)).To(Succeed())
		Expect(installation.ReadState(dir)).Error().
			To(MatchError(ContainSubstring("invalid phase")))
		cmd := service.NewCmd()
		out := new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetArgs([]string{"status"})
		Expect(cmd.Execute()).To(Succeed())
		Expect(out.String()).To(ContainSubstring("Configuration:\n"))
	})

	DescribeTable("Should show each address of the config file",
		func(listen, want string) {
			GinkgoT().Setenv("ProgramData", GinkgoT().TempDir())
			Expect(os.MkdirAll(service.ConfigDir(), 0o755)).To(Succeed())
			Expect(os.WriteFile(
				service.ConfigPath(),
				[]byte("data: 'C:\\data'\nlisten:"+listen),
				0o600,
			)).To(Succeed())
			cmd := service.NewCmd()
			out := new(bytes.Buffer)
			cmd.SetOut(out)
			cmd.SetArgs([]string{"status"})
			Expect(cmd.Execute()).To(Succeed())
			Expect(out.String()).To(ContainSubstring("  Listen:       " + want + "\n"))
		},
		Entry("an address", " localhost:9091\n", "localhost:9091"),
		Entry("a list", "\n  - address: localhost:9091\n    loopback: true\n"+
			"  - address: 10.0.0.5:9092\n", "localhost:9091, 10.0.0.5:9092"),
		Entry("a list with an item that is no map",
			"\n  - 7\n  - address: localhost:9091\n", "localhost:9091"),
	)
})

var _ = Describe("CertsDir", func() {
	It("Should return no directory when there is no service", func() {
		if _, installed, err := service.Lookup(); installed || err != nil {
			Skip("this computer has a Core service")
		}
		Expect(service.CertsDir()).To(BeEmpty())
	})
})

var _ = Describe("WriteConfig", func() {
	var (
		tmpDir     string
		origPD     string
		configPath string
	)

	BeforeEach(func() {
		tmpDir = testutil.MustSucceed(os.MkdirTemp("", "synnax-service-test-*"))

		origPD = os.Getenv("ProgramData")
		Expect(os.Setenv("ProgramData", tmpDir)).To(Succeed())

		configPath = filepath.Join(tmpDir, "Synnax", "config.yaml")

		viper.Reset()
		viper.Set("listen", "localhost:9090")
		viper.Set("insecure", true)
	})

	AfterEach(func() {
		Expect(os.Setenv("ProgramData", origPD)).To(Succeed())
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
		viper.Reset()
	})

	It("Should create a config file on fresh install", func() {
		Expect(service.WriteConfig(GinkgoWriter, service.ConfigPath())).To(Succeed())
		Expect(configPath).To(BeAnExistingFile())
		data := testutil.MustSucceed(os.ReadFile(filepath.Clean(configPath)))
		Expect(string(data)).To(ContainSubstring("listen"))
	})

	Describe("Access", func() {
		BeforeEach(func() { SetDACL(tmpDir, "D:(A;OICI;FRFX;;;WD)") })

		It("Should not let other accounts open a new config file", func() {
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			Expect(AllowedSIDs(filepath.Dir(configPath))).
				ToNot(ContainElement(EveryoneSID))
			Expect(AllowedSIDs(configPath)).ToNot(ContainElement(EveryoneSID))
		})

		It("Should stop the access of other accounts to an existing file", func() {
			Expect(os.MkdirAll(filepath.Dir(configPath), 0o755)).To(Succeed())
			Expect(os.WriteFile(configPath, nil, 0o600)).To(Succeed())
			Expect(AllowedSIDs(configPath)).To(ContainElement(EveryoneSID))
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			Expect(AllowedSIDs(configPath)).ToNot(ContainElement(EveryoneSID))
		})

		It("Should give a new config file to the Administrators group", func() {
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			Expect(testutil.MustSucceed(xfs.OwnerSID(configPath)).String()).
				To(Equal(adminsSID))
		})

		It("Should give an administrator's config file to the group", func(
			ctx SpecContext,
		) {
			user := testutil.MustSucceed(
				windows.GetCurrentProcessToken().GetTokenUser(),
			)
			Expect(os.MkdirAll(filepath.Dir(configPath), 0o755)).To(Succeed())
			Expect(os.WriteFile(configPath, nil, 0o600)).To(Succeed())
			SetOwner(ctx, configPath, user.User.Sid.String())
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			Expect(testutil.MustSucceed(xfs.OwnerSID(configPath)).String()).
				To(Equal(adminsSID))
		})

		It("Should warn about a file that another account owns", func(ctx SpecContext) {
			planted := filepath.Join(filepath.Dir(configPath), "logs", "planted.txt")
			Expect(os.MkdirAll(filepath.Dir(planted), 0o755)).To(Succeed())
			Expect(os.WriteFile(planted, nil, 0o600)).To(Succeed())
			SetOwner(ctx, planted, LocalSID(windows.WinAccountGuestSid))
			var out strings.Builder
			Expect(service.WriteConfig(&out, configPath)).To(Succeed())
			Expect(out.String()).To(MatchRegexp(
				`^Warning: another account owns .*\\logs\\planted\.txt and can change `,
			))
			Expect(configPath).To(BeAnExistingFile())
			out.Reset()
			Expect(service.WriteConfig(&out, configPath)).To(Succeed())
			Expect(out.String()).To(BeEmpty())
		})
	})

	Describe("A folder that another account could write to", func() {
		const content = "data: C:\\planted\n"
		var dir string
		BeforeEach(func() {
			SetDACL(tmpDir, "D:(A;OICI;FRFX;;;WD)")
			dir = filepath.Dir(configPath)
			Expect(os.MkdirAll(filepath.Join(dir, "data"), 0o755)).To(Succeed())
			Expect(os.WriteFile(configPath, []byte(content), 0o600)).To(Succeed())
		})
		expectRefused := func(text string) {
			GinkgoHelper()
			Expect(service.WriteConfig(GinkgoWriter, configPath)).
				To(MatchError(ContainSubstring(text)))
			Expect(os.ReadFile(filepath.Clean(configPath))).To(BeEquivalentTo(content))
			Expect(AllowedSIDs(dir)).To(ContainElement(EveryoneSID))
		}

		DescribeTable("Should refuse what another account owns, and change nothing",
			func(ctx SpecContext, name string) {
				guest := LocalSID(windows.WinAccountGuestSid)
				account, domain, _, err := testutil.
					MustSucceed(windows.StringToSid(guest)).
					LookupAccount("")
				Expect(err).ToNot(HaveOccurred())
				path := filepath.Join(dir, name)
				SetOwner(ctx, path, guest)
				expectRefused(
					"the account " + domain + `\` + account + " owns " + path +
						", so the files in " + dir + " are not safe to use",
				)

				By("Taking the ownership")
				SetOwner(ctx, path, adminsSID)
				Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			},
			Entry("the folder", ""),
			Entry("the config file", "config.yaml"),
			Entry("a folder in it", "data"),
		)

		It("Should install after the folder has a new name", func(ctx SpecContext) {
			SetOwner(ctx, dir, LocalSID(windows.WinAccountGuestSid))
			expectRefused("rename that folder, then install again")
			Expect(os.Rename(dir, dir+"-old")).To(Succeed())
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			Expect(os.ReadFile(filepath.Clean(configPath))).
				To(ContainSubstring("listen: localhost:9090"))
			Expect(
				os.ReadFile(filepath.Clean(filepath.Join(dir+"-old", "config.yaml"))),
			).
				To(BeEquivalentTo(content))
		})

		It("Should refuse a config file that others can change", func() {
			SetDACL(configPath, "D:(A;;FA;;;WD)")
			expectRefused(
				"accounts that are not administrators can change " + configPath,
			)
			Expect(AllowedSIDs(configPath)).To(ContainElement(EveryoneSID))
			Expect(os.Rename(configPath, configPath+".old")).To(Succeed())
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
		})
	})

	It("Should not write through a link that another account owns", func(
		ctx SpecContext,
	) {
		target := filepath.Join(GinkgoT().TempDir(), "target")
		Expect(os.MkdirAll(filepath.Dir(configPath), 0o755)).To(Succeed())
		Expect(os.Symlink(target, configPath)).To(Succeed())
		SetOwner(ctx, configPath, LocalSID(windows.WinAccountGuestSid))
		Expect(service.WriteConfig(GinkgoWriter, configPath)).
			To(MatchError(ContainSubstring("owns " + configPath)))
		Expect(target).ToNot(BeAnExistingFile())
	})

	It("Should preserve an existing config file on reinstall", func() {
		Expect(os.MkdirAll(filepath.Dir(configPath), 0o755)).To(Succeed())
		originalContent := []byte("listen: localhost:9091\ncustom-key: custom-value\n")
		Expect(os.WriteFile(configPath, originalContent, 0o644)).To(Succeed())

		viper.Set("listen", "localhost:9999")
		Expect(service.WriteConfig(GinkgoWriter, service.ConfigPath())).To(Succeed())

		data := testutil.MustSucceed(os.ReadFile(filepath.Clean(configPath)))
		Expect(string(data)).To(Equal(string(originalContent)))
	})
})

var _ = Describe("The answer flag", func() {
	// Each spec has its own pipe, because the specs execute in parallel.
	var id string
	// The specs of the management tool read the same file.
	var contract struct {
		Windows struct {
			Pipe         string   `json:"pipe"`
			Commands     []string `json:"commands"`
			UserCommands []string `json:"user_commands"`
		} `json:"windows"`
	}
	BeforeEach(func() {
		id = fmt.Sprintf("%016x%016x", rand.Uint64(), rand.Uint64())
		Expect(json.Unmarshal(
			testutil.MustSucceed(os.ReadFile("../../testdata/manager/requests.json")),
			&contract,
		)).To(Succeed())
	})
	// execute returns the error of a command that changes nothing: the port is not a
	// number, and before that, a user without the rights gets another error.
	execute := func(args ...string) error {
		cmd := service.NewCmd()
		cmd.SilenceErrors = true
		cmd.SetArgs(append([]string{"set", "port", "none"}, args...))
		cmd.SetOut(GinkgoWriter)
		cmd.SetErr(GinkgoWriter)
		return cmd.Execute()
	}

	It("Should send the result of the command to the pipe", func() {
		handle := testutil.MustSucceed(windows.CreateNamedPipe(
			testutil.MustSucceed(windows.UTF16PtrFromString(
				contract.Windows.Pipe+id,
			)),
			windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
			windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS,
			1, 0, 4096, 0, nil,
		))
		pipe := testutil.DeferClose(os.NewFile(uintptr(handle), id))
		want := execute()
		Expect(want).To(MatchError(Or(
			ContainSubstring("a port is a number"),
			ContainSubstring("run this command as an administrator"),
		)))
		Expect(execute("--answer", id)).To(MatchError(want.Error()))
		Expect(answer.Read(pipe)).To(MatchError(want.Error()))
	})

	It("Should refuse a path, which the rights of an administrator would open", func() {
		cmd := service.NewCmd()
		cmd.SilenceErrors = true
		path := filepath.Join(GinkgoT().TempDir(), "support.zip")
		cmd.SetArgs([]string{"support-file", path, "--answer", id})
		cmd.SetErr(GinkgoWriter)
		Expect(cmd.Execute()).To(MatchError(ContainSubstring("takes no path")))
		Expect(path).ToNot(BeAnExistingFile())
	})

	It("Should be on each command of the management tool", func() {
		checked := 0
		for _, line := range contract.Windows.Commands {
			line, ok := strings.CutPrefix(line, "service ")
			if !ok {
				continue
			}
			checked++
			args := append(strings.Fields(line), "--answer", id)
			cmd, rest := testutil.MustSucceed2(service.NewCmd().Find(args))
			Expect(cmd.Name()).To(Equal(args[0]))
			Expect(cmd.ParseFlags(rest)).To(Succeed(), line)
			Expect(cmd.ValidateArgs(cmd.Flags().Args())).To(Succeed(), line)
		}
		Expect(checked).To(Equal(13))
		Expect(contract.Windows.Commands).
			To(ContainElements(contract.Windows.UserCommands))
	})

	It("Should save a support file", func() {
		path := filepath.Join(GinkgoT().TempDir(), "support.zip")
		cmd := service.NewCmd()
		cmd.SetArgs([]string{"support-file", path})
		cmd.SetOut(GinkgoWriter)
		cmd.SetErr(GinkgoWriter)
		Expect(cmd.Execute()).To(Succeed())
		Expect(path).To(BeARegularFile())
	})

	It("Should not follow the folder that the user set", func() {
		folder := testutil.MustSucceed(windows.KnownFolderPath(
			windows.FOLDERID_ProgramData,
			windows.KF_FLAG_DEFAULT,
		))
		GinkgoT().Setenv("ProgramData", GinkgoT().TempDir())
		Expect(execute("--answer", id)).To(MatchError(execute().Error()))
		Expect(service.ConfigDir()).To(Equal(filepath.Join(folder, "Synnax")))
	})

	It("Should not show in the help", func() {
		set, _ := testutil.MustSucceed2(service.NewCmd().Find([]string{"set"}))
		Expect(set.Flags().Lookup("answer").Hidden).To(BeTrue())
	})
})

var _ = Describe("FinishUndo", func() {
	It("Should keep the state folder for a Core that has the tool", func(
		ctx SpecContext,
	) {
		GinkgoT().Setenv("ProgramData", GinkgoT().TempDir())
		Expect(os.MkdirAll(installation.StateDir(), 0o755)).To(Succeed())
		var out strings.Builder
		Expect(service.FinishUndo(ctx, &out, "0.63.0")).To(Succeed())
		Expect(out.String()).To(BeEmpty())
		Expect(installation.StateDir()).To(BeADirectory())
	})
})
