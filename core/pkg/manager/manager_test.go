// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package manager_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/manager"
	. "github.com/synnaxlabs/x/testutil"
)

// paths returns the folders of the archive, and the paths of the program and the
// version in it.
func paths() (folders []string, program, version string) {
	if runtime.GOOS == "windows" {
		return nil, "synnax-manager.exe", "version"
	}
	const contents = "Synnax Core.app/Contents"
	return []string{
		"Synnax Core.app", contents, contents + "/MacOS", contents + "/Resources",
	}, contents + "/MacOS/synnax-manager", contents + "/Resources/version"
}

// pack returns a file system that holds an archive of entries.
func pack(entries ...tar.Header) fstest.MapFS {
	GinkgoHelper()
	return packWith(nil, entries...)
}

func packWith(content map[string][]byte, entries ...tar.Header) fstest.MapFS {
	GinkgoHelper()
	var out bytes.Buffer
	zipped := MustSucceed(gzip.NewWriterLevel(&out, gzip.BestSpeed))
	archive := tar.NewWriter(zipped)
	for _, entry := range entries {
		entry.Size = int64(len(content[entry.Name]))
		Expect(archive.WriteHeader(&entry)).To(Succeed())
		MustSucceed(archive.Write(content[entry.Name]))
	}
	Expect(archive.Close()).To(Succeed())
	Expect(zipped.Close()).To(Succeed())
	return fstest.MapFS{"manager.tar.gz": &fstest.MapFile{Data: out.Bytes()}}
}

// packTool returns a file system with the archive of the tool in the given version. Its
// program is a copy of the test binary.
func packTool(version string) fstest.MapFS {
	GinkgoHelper()
	folders, program, versionFile := paths()
	self := MustSucceed(os.Executable())
	var entries []tar.Header
	for _, folder := range folders {
		entries = append(entries, tar.Header{
			Name: folder + "/", Typeflag: tar.TypeDir, Mode: 0o700,
		})
	}
	return packWith(
		map[string][]byte{
			program:     MustSucceed(os.ReadFile(filepath.Clean(self))),
			versionFile: []byte(version + "\n"),
		},
		append(
			entries,
			tar.Header{Name: program, Typeflag: tar.TypeReg, Mode: 0o700},
			tar.Header{Name: versionFile, Typeflag: tar.TypeReg, Mode: 0o600},
		)...,
	)
}

var _ = Describe("Tool", func() {
	var (
		tool    manager.Tool
		program string
		version string
		calls   string
	)
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		tool = manager.Tool{
			FS:      packTool("0.63.0"),
			Dir:     filepath.Join(dir, "installed"),
			Staging: filepath.Join(dir, "staging"),
		}
		_, program, version = paths()
		program = filepath.Join(tool.Dir, filepath.FromSlash(program))
		version = filepath.Join(tool.Dir, filepath.FromSlash(version))
		calls = filepath.Join(dir, "calls")
		GinkgoT().Setenv(envCalls, calls)
	})
	read := func(path string) string {
		GinkgoHelper()
		return strings.TrimSpace(string(MustSucceed(os.ReadFile(filepath.Clean(path)))))
	}
	// open starts the installed tool, and returns the function that closes it.
	open := func() func() {
		GinkgoHelper()
		cmd := exec.Command(program, "open")
		input := MustSucceed(cmd.StdinPipe())
		Expect(cmd.Start()).To(Succeed())
		return func() {
			GinkgoHelper()
			Expect(input.Close()).To(Succeed())
			Expect(cmd.Wait()).To(Succeed())
		}
	}

	Describe("Update", func() {
		It("Should install the tool and register it", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(read(version)).To(Equal("0.63.0"))
			Expect(read(calls)).To(Equal("register " + program))
			open()()
			Expect(tool.Staging).ToNot(BeADirectory())
		})

		It("Should let every user open the tool", func(ctx SpecContext) {
			if runtime.GOOS == "windows" {
				Skip("Windows takes the access from the folder")
			}
			Expect(tool.Update(ctx)).To(Succeed())
			mode := func(path string) os.FileMode {
				GinkgoHelper()
				return MustSucceed(os.Stat(path)).Mode().Perm()
			}
			Expect(mode(program)).To(BeEquivalentTo(0o755))
			Expect(mode(version)).To(BeEquivalentTo(0o644))
			for path := filepath.Dir(program); path != tool.Dir; {
				Expect(mode(path)).To(BeEquivalentTo(0o755))
				path = filepath.Dir(path)
			}
		})

		It("Should leave a tool with the same version alone", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(os.Remove(program)).To(Succeed())
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(program).ToNot(BeAnExistingFile())
			Expect(read(calls)).To(Equal("register " + program))
		})

		DescribeTable("Should replace a tool with another version",
			func(ctx SpecContext, other string) {
				Expect(tool.Update(ctx)).To(Succeed())
				tool.FS = packTool(other)
				Expect(tool.Update(ctx)).To(Succeed())
				Expect(read(version)).To(Equal(other))
				Expect(strings.Count(read(calls), "register ")).To(Equal(2))
				Expect(tool.Staging).ToNot(BeADirectory())
			},
			Entry("newer", "0.64.0"),
			Entry("older", "0.62.9"),
		)

		It("Should replace a tool that is open", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			closeTool := open()
			tool.FS = packTool("0.64.0")
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(read(version)).To(Equal("0.64.0"))
			open()()
			closeTool()
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(tool.Staging).ToNot(BeADirectory())
		})

		It(
			"Should keep the old tool when the new one cannot register",
			func(ctx SpecContext) {
				Expect(tool.Update(ctx)).To(Succeed())
				tool.FS = packTool("0.64.0")
				GinkgoT().Setenv(envFail, "no rights")
				Expect(tool.Update(ctx)).To(MatchError(And(
					ContainSubstring("did not register itself: no rights"),
					ContainSubstring("exit status 1"),
				)))
				Expect(read(version)).To(Equal("0.63.0"))
				Expect(tool.Staging).ToNot(BeADirectory())
				GinkgoT().Setenv(envFail, "")
				Expect(tool.Update(ctx)).To(Succeed())
				Expect(read(version)).To(Equal("0.64.0"))
			},
		)

		It("Should do nothing in a Core with no tool", func(ctx SpecContext) {
			tool.FS = fstest.MapFS{}
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(tool.Dir).ToNot(BeADirectory())
			Expect(calls).ToNot(BeAnExistingFile())
		})

		DescribeTable(
			"Should not install an archive that is not right",
			func(ctx SpecContext, archive func() fstest.MapFS, message string) {
				tool.FS = archive()
				Expect(tool.Update(ctx)).To(MatchError(ContainSubstring(message)))
				Expect(tool.Dir).ToNot(BeADirectory())
				Expect(tool.Staging).ToNot(BeADirectory())
			},
			Entry("no archive format", func() fstest.MapFS {
				return fstest.MapFS{"manager.tar.gz": &fstest.MapFile{
					Data: bytes.Repeat([]byte("no archive"), 100),
				}}
			}, "invalid header"),
			Entry(
				"no version",
				func() fstest.MapFS { return pack() },
				"has no version",
			),
			Entry("a link", func() fstest.MapFS {
				return pack(tar.Header{
					Name: "link", Linkname: "/etc", Typeflag: tar.TypeSymlink,
				})
			}, "link is not a folder or a file"),
			Entry("a path outside of the folder", func() fstest.MapFS {
				_, _, version := paths()
				folders := filepath.ToSlash(filepath.Dir(version))
				return packWith(
					map[string][]byte{version: []byte("0.63.0")},
					tar.Header{Name: folders + "/", Typeflag: tar.TypeDir},
					tar.Header{Name: version, Typeflag: tar.TypeReg},
					tar.Header{Name: "../evil", Typeflag: tar.TypeReg},
				)
			}, "failed to unpack the management tool"),
		)
	})

	Describe("Remove", func() {
		It(
			"Should remove the tool after it takes itself off the computer",
			func(ctx SpecContext) {
				Expect(tool.Update(ctx)).To(Succeed())
				other := filepath.Join(tool.Dir, "other")
				Expect(os.WriteFile(other, nil, 0o600)).To(Succeed())
				Expect(tool.Remove(ctx)).To(Succeed())
				Expect(program).ToNot(BeAnExistingFile())
				Expect(version).ToNot(BeAnExistingFile())
				Expect(other).To(BeAnExistingFile())
				Expect(read(calls)).To(HaveSuffix("\nunregister " + program))
				Expect(tool.Staging).ToNot(BeADirectory())
			},
		)

		It("Should remove the folder that held only the tool", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(tool.Remove(ctx)).To(Succeed())
			Expect(tool.Dir).ToNot(BeADirectory())
		})

		It("Should wait for an open tool to close", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			closeTool := open()
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				defer closeTool()
				Eventually(program).WithContext(ctx).ShouldNot(BeAnExistingFile())
			}()
			Expect(tool.Remove(ctx)).To(Succeed())
			Expect(tool.Staging).ToNot(BeADirectory())
			Eventually(done).Should(BeClosed())
		}, SpecTimeout(time.Minute))

		It("Should remove the files also when the tool fails", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			GinkgoT().Setenv(envFail, "no rights")
			Expect(tool.Remove(ctx)).To(MatchError(
				ContainSubstring("did not unregister itself: no rights"),
			))
			Expect(program).ToNot(BeAnExistingFile())
			Expect(tool.Staging).ToNot(BeADirectory())
		})

		It("Should do nothing more for a tool that is gone", func(ctx SpecContext) {
			Expect(tool.Remove(ctx)).To(Succeed())
			Expect(tool.Remove(ctx)).To(Succeed())
		})

		It("Should do nothing in a Core with no tool", func(ctx SpecContext) {
			tool.FS = fstest.MapFS{}
			Expect(tool.Remove(ctx)).To(Succeed())
			Expect(calls).ToNot(BeAnExistingFile())
		})
	})

	Describe("System", func() {
		It("Should keep the new tool in the folder of the service", func() {
			system := manager.System(filepath.Join("a", "service"))
			Expect(system.Staging).To(HavePrefix(filepath.Join("a", "service") +
				string(filepath.Separator)))
			if runtime.GOOS == "darwin" {
				Expect(system.Dir).To(Equal("/Applications"))
			} else {
				Expect(system.Dir).To(Equal(filepath.Join("a", "service", "Manager")))
			}
		})
	})
})
