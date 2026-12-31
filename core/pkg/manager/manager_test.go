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
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/synnax/pkg/manager/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// packTool returns a file system with the archive of the tool in the given version. Its
// program is a copy of the test binary.
func packTool(version string) fstest.MapFS {
	GinkgoHelper()
	self := MustSucceed(os.Executable())
	return testutil.PackTool(version, MustSucceed(os.ReadFile(filepath.Clean(self))))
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
		_, program, version = testutil.Paths()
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

		It("Should keep the old tool when the new one is gone", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			tool.FS = packTool("0.64.0")
			GinkgoT().Setenv(envVanish, "yes")
			Expect(tool.Update(ctx)).To(MatchError(os.ErrNotExist))
			Expect(read(version)).To(Equal("0.63.0"))
			open()()
			Expect(tool.Staging).ToNot(BeADirectory())
		})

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
				func() fstest.MapFS { return testutil.Pack(nil) },
				"has no version",
			),
			Entry("a link", func() fstest.MapFS {
				return testutil.Pack(nil, tar.Header{
					Name: "link", Linkname: "/etc", Typeflag: tar.TypeSymlink,
				})
			}, "\"link\" is not a folder or a file"),
			Entry("a path outside of the folder", func() fstest.MapFS {
				_, _, version := testutil.Paths()
				folders := filepath.ToSlash(filepath.Dir(version))
				return testutil.Pack(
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
				Expect(tool.Remove(ctx, GinkgoWriter)).To(Succeed())
				Expect(program).ToNot(BeAnExistingFile())
				Expect(version).ToNot(BeAnExistingFile())
				Expect(other).To(BeAnExistingFile())
				Expect(read(calls)).To(HaveSuffix("\nunregister " + program))
				Expect(tool.Staging).ToNot(BeADirectory())
			},
		)

		It("Should remove the folder that held only the tool", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(tool.Remove(ctx, GinkgoWriter)).To(Succeed())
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
			Expect(tool.Remove(ctx, GinkgoWriter)).To(Succeed())
			Expect(tool.Staging).ToNot(BeADirectory())
			Eventually(done).Should(BeClosed())
		}, SpecTimeout(time.Minute))

		DescribeTable("Should finish a removal that failed",
			func(
				ctx SpecContext,
				fail func(SpecContext) (repair func(), remove context.Context),
				message string,
			) {
				Expect(tool.Update(ctx)).To(Succeed())
				repair, removeCtx := fail(ctx)
				Expect(tool.Remove(removeCtx, GinkgoWriter)).
					To(MatchError(ContainSubstring(message)))
				Expect(tool.Installed()).To(BeTrue())
				repair()
				Expect(tool.Remove(ctx, GinkgoWriter)).To(Succeed())
				Expect(tool.Installed()).To(BeFalse())
				Expect(program).ToNot(BeAnExistingFile())
				Expect(version).ToNot(BeAnExistingFile())
				Expect(tool.Staging).ToNot(BeADirectory())
			},
			Entry(
				"to unpack the tool",
				func(ctx SpecContext) (func(), context.Context) {
					Expect(os.WriteFile(tool.Staging, nil, 0o600)).To(Succeed())
					return func() {
						Expect(os.Remove(tool.Staging)).To(Succeed())
					}, ctx
				},
				"mkdir",
			),
			Entry(
				"to move the files, and keep an open tool open",
				func(ctx SpecContext) (func(), context.Context) {
					// The entry of the archive that holds the program.
					rel := MustSucceed(filepath.Rel(tool.Dir, program))
					entry, _, _ := strings.Cut(rel, string(filepath.Separator))
					release := Hold(filepath.Join(tool.Dir, entry))
					return func() {
						Expect(version).To(BeAnExistingFile())
						open()()
						release()
					}, ctx
				},
				"rename",
			),
			Entry(
				"to delete the moved files",
				func(ctx SpecContext) (func(), context.Context) {
					Expect(os.MkdirAll(tool.Staging, 0o700)).To(Succeed())
					stuck := filepath.Join(tool.Staging, "stuck")
					Expect(os.WriteFile(stuck, nil, 0o600)).To(Succeed())
					release := Hold(stuck)
					// The spec does not wait as long as an open tool can need.
					removeCtx, cancel := context.WithCancel(ctx)
					go func() {
						defer GinkgoRecover()
						defer cancel()
						Eventually(program).WithContext(ctx).
							ShouldNot(BeAnExistingFile())
					}()
					return release, removeCtx
				},
				"failed to delete the files of the management tool. Close it if it is "+
					"open: ",
			),
		)

		It("Should remove a tool that cannot start, with a warning", func(
			ctx SpecContext,
		) {
			Expect(tool.Update(ctx)).To(Succeed())
			GinkgoT().Setenv(envFail, "no rights")
			out := gbytes.NewBuffer()
			Expect(tool.Remove(ctx, out)).To(Succeed())
			Expect(string(out.Contents())).To(SatisfyAll(
				HavePrefix("Warning: the management tool can still be in the list of "+
					"programs that start at a login: the management tool did not "+
					"unregister itself: no rights"),
				HaveSuffix(": exit status 1\n"),
			))
			Expect(tool.Installed()).To(BeFalse())
			Expect(tool.Dir).ToNot(BeADirectory())
			Expect(tool.Staging).ToNot(BeADirectory())
		})

		It("Should remove the installed tool when the unpacked one is gone", func(
			ctx SpecContext,
		) {
			Expect(tool.Update(ctx)).To(Succeed())
			GinkgoT().Setenv(envVanish, "yes")
			GinkgoT().Setenv(envFail, "deleted")
			out := gbytes.NewBuffer()
			Expect(tool.Remove(ctx, out)).To(Succeed())
			Expect(out).To(gbytes.Say("did not unregister itself: deleted"))
			Expect(program).ToNot(BeAnExistingFile())
			Expect(tool.Installed()).To(BeFalse())
			Expect(tool.Dir).ToNot(BeADirectory())
			Expect(tool.Staging).ToNot(BeADirectory())
		})

		It("Should keep the tool when it cannot write the warning", func(
			ctx SpecContext,
		) {
			Expect(tool.Update(ctx)).To(Succeed())
			GinkgoT().Setenv(envFail, "no rights")
			out := gbytes.NewBuffer()
			Expect(out.Close()).To(Succeed())
			Expect(tool.Remove(ctx, out)).
				To(MatchError("attempt to write to closed buffer"))
			Expect(program).To(BeAnExistingFile())
		})

		It("Should do nothing more for a tool that is gone", func(ctx SpecContext) {
			Expect(tool.Remove(ctx, GinkgoWriter)).To(Succeed())
			Expect(tool.Remove(ctx, GinkgoWriter)).To(Succeed())
		})

		It("Should do nothing in a Core with no tool", func(ctx SpecContext) {
			tool.FS = fstest.MapFS{}
			Expect(tool.Installed()).To(BeFalse())
			Expect(tool.Remove(ctx, GinkgoWriter)).To(Succeed())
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
