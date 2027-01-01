// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package update_test

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update"
	"github.com/synnaxlabs/synnax/pkg/release"
	storagetest "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Update", func() {
	var dir string
	BeforeEach(func() {
		dir = MustSucceed(os.MkdirTemp("", "synnax-update"))
		DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
	})

	// runIn runs the command with args and the answers in input, and returns its
	// output.
	runIn := func(input string, args ...string) (string, error) {
		var out bytes.Buffer
		cmd := update.NewCmd(release.DefaultConfig)
		cmd.SetIn(strings.NewReader(input))
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append(
			args,
			"--data", dir,
			"--log-file-path", filepath.Join(dir, "logs", "synnax.log"),
		))
		err := cmd.Execute()
		return out.String(), err
	}
	run := func(args ...string) (string, error) { return runIn("", args...) }

	DescribeTable("Should fail when it cannot create the folder of the log file",
		func(sub string) {
			file := filepath.Join(dir, "logs")
			Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
			cmd := update.NewCmd(release.DefaultConfig)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{
				sub,
				"--data", dir,
				"--log-file-path", filepath.Join(file, "synnax.log"),
			})
			Expect(cmd.Execute()).To(MatchError(os.ErrExist))
		},
		Entry("history", "history"),
		Entry("retry", "retry"),
		Entry("undo", "undo"),
	)

	DescribeTable("Should refuse flags that do not fit",
		func(want string, args ...string) {
			cmd := update.NewCmd(release.DefaultConfig)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(args)
			err := cmd.Execute()
			Expect(err).To(MatchError(want))
			Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
		},
		Entry("a version and a file", "Give a version or --file, not both.",
			"0.61.0", "--file", "synnax"),
		Entry("a signature for a release",
			"Give --signed only with --file. Each release is signed.",
			"0.61.0", "--signed"),
	)

	Describe("History", func() {
		It("Should say when there are no backups", func() {
			Expect(MustSucceed(run("history"))).To(Equal("There are no backups.\n"))
		})

		It("Should list the backups", func() {
			storagetest.WriteBackup(dir, "0000000001-0.59.0")
			storagetest.WriteBackup(dir, "0000000002-0.60.0")
			out := MustSucceed(run("history"))
			Expect(out).To(ContainSubstring("BACKUP"))
			Expect(out).To(MatchRegexp(`0000000001-0\.59\.0 .* 0\.59\.0\n`))
			Expect(out).To(MatchRegexp(`0000000002-0\.60\.0 .* 0\.60\.0\n`))
			Expect(out).To(ContainSubstring("synnax update undo <backup>"))
		})
	})

	Describe("Retry", func() {
		It("Should let the failed version update the data again", func() {
			failed := filepath.Join(dir, "UPDATE_FAILED")
			Expect(os.WriteFile(failed, []byte("0.61.0"), 0o600)).To(Succeed())
			Expect(MustSucceed(run("retry"))).
				To(Equal("Core 0.61.0 updates the data again at its next start.\n"))
			Expect(failed).ToNot(BeAnExistingFile())
		})

		It("Should return an error when no update failed", func() {
			Expect(run("retry")).Error().
				To(MatchError("there is no failed update to retry"))
		})
	})

	Describe("Undo", func() {
		BeforeEach(func() {
			Expect(
				os.WriteFile(filepath.Join(dir, "VERSION"), []byte("0.60.0"), 0o600),
			).
				To(Succeed())
		})

		It("Should restore the newest backup and name the Core to run", func() {
			storagetest.WriteBackup(dir, "0000000001-0.58.0")
			storagetest.WriteBackup(dir, "0000000002-0.59.0")
			Expect(MustSucceed(run("undo"))).To(Equal(
				"Restored backup 0000000002-0.59.0.\nRun Core 0.59.0 on the data.\n",
			))
			Expect(fs.ReadFile(os.DirFS(dir), "VERSION")).
				To(BeEquivalentTo("0.59.0"))
		})

		It("Should give other users no permission on the restored files", func() {
			if runtime.GOOS == "windows" {
				Skip("Windows has no permission bits for other users")
			}
			storagetest.WriteBackup(dir, "0000000001-0.59.0", "kv/MANIFEST-000001")
			MustSucceed(run("undo"))
			info := MustSucceed(os.Stat(filepath.Join(dir, "kv", "MANIFEST-000001")))
			Expect(info.Mode().Perm() & 0o007).To(BeZero())
		})

		It("Should put back only the key-value store of a backup that holds other "+
			"files of its disk", func() {
			storagetest.WriteBackup(
				dir,
				"0000000001-0.59.0",
				"kv/MANIFEST-000001",
				"kv/notes.txt",
				"kv/cesium/1/0.domain",
			)
			MustSucceed(run("undo"))
			restored := MustSucceed(os.ReadDir(filepath.Join(dir, "kv")))
			Expect(restored).To(HaveLen(1))
			Expect(restored[0].Name()).To(Equal("MANIFEST-000001"))
		})

		It("Should restore the named backup", func() {
			storagetest.WriteBackup(dir, "0000000001-0.58.0")
			storagetest.WriteBackup(dir, "0000000002-0.59.0")
			Expect(MustSucceed(run("undo", "0000000001-0.58.0"))).
				To(HavePrefix("Restored backup 0000000001-0.58.0.\n"))
			Expect(fs.ReadFile(os.DirFS(dir), "VERSION")).
				To(BeEquivalentTo("0.58.0"))
		})

		It("Should name where it moved channels created after the backup", func() {
			storagetest.WriteBackup(dir, "0000000001-0.59.0")
			Expect(os.MkdirAll(filepath.Join(dir, "cesium", "7"), 0o700)).To(Succeed())
			Expect(MustSucceed(run("undo"))).To(ContainSubstring(
				"Moved the telemetry of channels created after the backup to " +
					filepath.Join(dir, "cesium", "orphaned-"),
			))
		})

		It("Should say when the backup does not record its version", func() {
			storagetest.WriteBackup(dir, "0000000001-unknown")
			Expect(MustSucceed(run("undo"))).
				To(ContainSubstring("The backup does not record its Core version."))
		})

		It("Should not undo the same update twice", func() {
			storagetest.WriteBackup(dir, "0000000001-0.59.0")
			MustSucceed(run("undo"))
			Expect(run("undo")).Error().To(MatchError(ContainSubstring(
				"run `synnax update undo 0000000001-0.59.0`",
			)))
		})

		It("Should return an error when there is no backup", func() {
			Expect(run("undo")).Error().
				To(MatchError(ContainSubstring("there is no update to undo")))
		})

		Context("When the undo goes back to before the conversion", func() {
			BeforeEach(func() {
				storagetest.WriteBackup(dir, "0000000001-0.62.0", "cesium/1/meta.json")
				// A head in the Cesium directory marks the pointer log.
				Expect(os.MkdirAll(filepath.Join(dir, "cesium"), 0o700)).To(Succeed())
				Expect(os.WriteFile(
					filepath.Join(dir, "cesium", "0000000000000001.head"),
					nil,
					0o600,
				)).To(Succeed())
			})

			DescribeTable("Should warn, and stop when the answer is not yes",
				func(input string) {
					out, err := runIn(input, "undo")
					Expect(err).To(MatchError("stopped the undo. To undo anyway, " +
						"run the command again with --yes"))
					Expect(out).To(ContainSubstring(
						"The telemetry written after that update is lost",
					))
					Expect(fs.ReadFile(os.DirFS(dir), "VERSION")).
						To(BeEquivalentTo("0.60.0"))
				},
				Entry("no answer", ""),
				Entry("no", "n\n"),
			)

			It("Should undo after a yes", func() {
				Expect(MustSucceed(runIn("y\n", "undo"))).To(SatisfyAll(
					ContainSubstring("Undo anyway? [y/N] "),
					ContainSubstring("Restored backup 0000000001-0.62.0."),
				))
				Expect(fs.ReadFile(os.DirFS(dir), "VERSION")).
					To(BeEquivalentTo("0.62.0"))
			})

			It("Should warn and undo with no question with --yes", func() {
				Expect(MustSucceed(run("undo", "--yes"))).To(SatisfyAll(
					ContainSubstring("The telemetry written after that update is lost"),
					Not(ContainSubstring("[y/N]")),
					ContainSubstring("Restored backup 0000000001-0.62.0."),
				))
			})

			It("Should stop with no question when the input is a file, not a "+
				"terminal", func() {
				in := filepath.Join(dir, "answers")
				Expect(os.WriteFile(in, []byte("y\n"), 0o600)).To(Succeed())
				f := MustSucceed(os.Open(filepath.Clean(in)))
				DeferCleanup(func() { Expect(f.Close()).To(Succeed()) })
				var out bytes.Buffer
				cmd := update.NewCmd(release.DefaultConfig)
				cmd.SetIn(f)
				cmd.SetOut(&out)
				cmd.SetErr(io.Discard)
				cmd.SetArgs([]string{
					"undo",
					"--data", dir,
					"--log-file-path", filepath.Join(dir, "logs", "synnax.log"),
				})
				Expect(
					cmd.Execute(),
				).To(MatchError(ContainSubstring("again with --yes")))
				Expect(out.String()).To(SatisfyAll(
					ContainSubstring("The telemetry written after that update is lost"),
					Not(ContainSubstring("[y/N]")),
				))
				Expect(fs.ReadFile(os.DirFS(dir), "VERSION")).
					To(BeEquivalentTo("0.60.0"))
			})

			It("Should ask before the restore of a named backup", func() {
				out, err := runIn("n\n", "undo", "0000000001-0.62.0")
				Expect(out).To(ContainSubstring("Undo anyway? [y/N] "))
				Expect(err).To(MatchError(ContainSubstring("again with --yes")))
				Expect(fs.ReadFile(os.DirFS(dir), "VERSION")).
					To(BeEquivalentTo("0.60.0"))
			})
		})

		It("Should not ask when the data holds no head of the pointer log", func() {
			storagetest.WriteBackup(dir, "0000000001-0.63.0")
			Expect(MustSucceed(runIn("", "undo"))).To(SatisfyAll(
				Not(ContainSubstring("[y/N]")),
				ContainSubstring("Restored backup 0000000001-0.63.0."),
			))
		})

		It("Should return an error for a missing backup", func() {
			Expect(run("undo", "0000000001-0.59.0")).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(
					ContainSubstring("failed to restore backup 0000000001-0.59.0"),
				),
			))
		})
	})
})
