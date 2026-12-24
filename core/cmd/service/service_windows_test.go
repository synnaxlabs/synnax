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
		BeforeEach(func() { SetDACL(tmpDir, "D:(A;OICI;FA;;;WD)") })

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
			planted := filepath.Join(filepath.Dir(configPath), "planted.txt")
			Expect(os.MkdirAll(filepath.Dir(configPath), 0o755)).To(Succeed())
			Expect(os.WriteFile(planted, nil, 0o600)).To(Succeed())
			SetOwner(ctx, planted, LocalSID(windows.WinAccountGuestSid))
			var out strings.Builder
			Expect(service.WriteConfig(&out, configPath)).To(Succeed())
			Expect(out.String()).To(MatchRegexp(
				`^Warning: another account owns .*\\planted\.txt and can change `,
			))
			Expect(configPath).To(BeAnExistingFile())
			out.Reset()
			Expect(service.WriteConfig(&out, configPath)).To(Succeed())
			Expect(out.String()).To(BeEmpty())
		})
	})

	Describe("A config file that another account owns", func() {
		const content = "data: C:\\planted\n"
		var unchecked string
		plant := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(os.MkdirAll(filepath.Dir(configPath), 0o755)).To(Succeed())
			Expect(os.WriteFile(configPath, []byte(content), 0o600)).To(Succeed())
			SetOwner(ctx, configPath, LocalSID(windows.WinAccountGuestSid))
		}
		BeforeEach(func(ctx SpecContext) {
			unchecked = configPath + ".unchecked"
			plant(ctx)
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(MatchError(
				"another account owned " + configPath + ", so the service does not use " +
					"it. It is now " + unchecked + ". To keep its settings, copy it to " +
					"the old name and check the copy. Then install the service again",
			))
			Expect(configPath).ToNot(BeAnExistingFile())
			Expect(os.ReadFile(filepath.Clean(unchecked))).
				To(BeEquivalentTo(content))
		})

		It("Should not be in the way of the next install", func() {
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			Expect(os.ReadFile(filepath.Clean(configPath))).
				To(ContainSubstring("listen: localhost:9090"))
		})

		It("Should give its settings to the service as a copy", func() {
			Expect(os.WriteFile(configPath, []byte(content), 0o600)).To(Succeed())
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(Succeed())
			Expect(os.ReadFile(filepath.Clean(configPath))).To(BeEquivalentTo(content))
		})

		It("Should not replace a file that was renamed before", func(ctx SpecContext) {
			Expect(os.WriteFile(unchecked, []byte("first"), 0o600)).To(Succeed())
			plant(ctx)
			Expect(service.WriteConfig(GinkgoWriter, configPath)).To(MatchError(And(
				ContainSubstring("another account owns "+configPath+","),
				ContainSubstring("and "+unchecked+" is in the way"),
			)))
			Expect(os.ReadFile(filepath.Clean(unchecked))).To(BeEquivalentTo("first"))
			Expect(os.ReadFile(filepath.Clean(configPath))).To(BeEquivalentTo(content))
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
			To(MatchError(ContainSubstring("another account owned " + configPath)))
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
	const id = "00112233445566778899aabbccddeeff"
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
				`\\.\pipe\synnax-core-`+id,
			)),
			windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
			windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS,
			1, 0, 4096, 0, nil,
		))
		pipe := testutil.DeferClose(os.NewFile(uintptr(handle), id))
		want := execute()
		Expect(want).To(HaveOccurred())
		Expect(execute("--answer", id)).To(MatchError(want.Error()))
		Expect(answer.Read(pipe)).To(MatchError(want.Error()))
	})

	It("Should not follow the folder that the user set", func() {
		folder := testutil.MustSucceed(windows.KnownFolderPath(
			windows.FOLDERID_ProgramData,
			windows.KF_FLAG_DEFAULT,
		))
		GinkgoT().Setenv("ProgramData", GinkgoT().TempDir())
		Expect(execute("--answer", id)).
			To(MatchError(ContainSubstring("failed to open the pipe")))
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
