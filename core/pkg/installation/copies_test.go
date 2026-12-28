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
	"bytes"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Copies", func() {
	const secret = "hunter2-secret-value"
	var (
		copies *installation.Copies
		cfg    installation.CopiesConfig
		paths  installation.CopyPaths
	)
	put := func(path, text string) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
	}
	read := func(path string) string {
		GinkgoHelper()
		return string(MustSucceed(os.ReadFile(filepath.Clean(path))))
	}
	write := func(entry string) {
		GinkgoHelper()
		Expect(copies.Write([]byte(entry))).To(Equal(len(entry)))
	}
	open := func() {
		GinkgoHelper()
		Expect(copies.Open(cfg)).To(Succeed())
		paths = MustSucceed(installation.FindCopies(cfg.Dir))
	}
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		cfg = installation.CopiesConfig{
			Dir:          filepath.Join(dir, "state"),
			ConfigPath:   filepath.Join(dir, "config.yaml"),
			CrashLogPath: filepath.Join(dir, "crash.log"),
		}
		put(cfg.ConfigPath, "insecure: true\npassword: "+secret+"\n")
		copies = DeferClose(&installation.Copies{})
	})

	It("Should copy each entry of the log, also from before Open", func() {
		write("one\n")
		write("two\n")
		open()
		write("three\n")
		Expect(read(paths.Log)).To(Equal("one\ntwo\nthree\n"))
	})

	It("Should add to the copy that an earlier Core wrote", func() {
		open()
		write("one\n")
		Expect(copies.Close()).To(Succeed())
		copies = DeferClose(&installation.Copies{})
		write("two\n")
		open()
		Expect(read(paths.Log)).To(Equal("one\ntwo\n"))
	})

	It("Should remove each secret from each copy", func() {
		put(cfg.CrashLogPath, "panic: "+secret+"\n")
		write("early " + secret + "\n")
		open()
		write("late " + secret + "\n")
		Expect(read(paths.Log)).To(Equal("early <removed>\nlate <removed>\n"))
		Expect(read(paths.CrashLog)).To(Equal("panic: <removed>\n"))
		Expect(read(paths.Config)).
			To(Equal("insecure: true\npassword: <removed>\n"))
	})

	It("Should follow a change of the config file at the next start", func() {
		open()
		Expect(copies.Close()).To(Succeed())
		put(cfg.ConfigPath, "insecure: false\n")
		copies = DeferClose(&installation.Copies{})
		open()
		Expect(read(paths.Config)).To(Equal("insecure: false\n"))
	})

	It("Should remove the copy of a crash log that is gone", func() {
		put(cfg.CrashLogPath, "panic\n")
		open()
		Expect(paths.CrashLog).To(BeAnExistingFile())
		Expect(copies.Close()).To(Succeed())
		Expect(os.Remove(cfg.CrashLogPath)).To(Succeed())
		copies = DeferClose(&installation.Copies{})
		open()
		Expect(paths.CrashLog).ToNot(BeAnExistingFile())
	})

	It("Should copy no crash log for a Core that keeps none", func() {
		cfg.CrashLogPath = ""
		open()
		Expect(paths.CrashLog).ToNot(BeAnExistingFile())
		Expect(paths.Config).To(BeAnExistingFile())
	})

	It("Should copy nothing when it cannot tell the secrets", func() {
		put(cfg.CrashLogPath, "panic\n")
		open()
		write("one\n")
		Expect(copies.Close()).To(Succeed())
		put(cfg.ConfigPath, "password: ["+secret+"\n")
		put(cfg.CrashLogPath, "panic: "+secret+"\n")
		copies = DeferClose(&installation.Copies{})
		write("early " + secret + "\n")
		Expect(copies.Open(cfg)).To(MatchError("the file is not valid YAML"))
		write("late " + secret + "\n")
		Expect(read(paths.Log)).To(Equal("one\n"))
		Expect(paths.Config).ToNot(BeAnExistingFile())
		Expect(paths.CrashLog).ToNot(BeAnExistingFile())
	})

	It("Should fail when there is no config file", func() {
		Expect(os.Remove(cfg.ConfigPath)).To(Succeed())
		Expect(copies.Open(cfg)).To(MatchError(os.ErrNotExist))
	})

	It("Should fail when it cannot make the state folder", func() {
		cfg.Dir = filepath.Join(cfg.ConfigPath, "state")
		Expect(copies.Open(cfg)).To(MatchError(ContainSubstring(cfg.ConfigPath)))
		write("one\n")
	})

	It("Should keep only the last 10 MB of a long log", func() {
		open()
		const size = 1 << 20
		for i := range 21 {
			write(strings.Repeat(string(rune('a'+i)), size-1) + "\n")
		}
		log := []byte(read(paths.Log))
		Expect(len(log)).To(Equal(installation.MaxLogCopy))
		Expect(bytes.Count(log, []byte("\n"))).To(Equal(10))
		Expect(log[0]).To(Equal(byte('l')))
		write("the next entry\n")
		Expect(read(paths.Log)).To(HaveSuffix("u\nthe next entry\n"))
	})

	It("Should drop an entry after Close", func() {
		open()
		write("one\n")
		Expect(copies.Close()).To(Succeed())
		write("two\n")
		Expect(read(paths.Log)).To(Equal("one\n"))
	})
})

var _ = Describe("FindCopies", func() {
	It("Should find the copies in the state folder of a Core", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "state")
		Expect(installation.WriteHold(dir, installation.Hold{
			StartType: installation.StartTypeAutomatic,
		})).To(Succeed())
		Expect(installation.FindCopies(dir)).To(Equal(installation.CopyPaths{
			Config:   filepath.Join(dir, "config.yaml"),
			Log:      filepath.Join(dir, "synnax.log"),
			CrashLog: filepath.Join(dir, "crash.log"),
		}))
	})
})
