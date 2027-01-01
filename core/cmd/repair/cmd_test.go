// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package repair_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/synnax/cmd/repair"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// indexKey is the key of the one channel of the data of a spec.
const indexKey cesium.ChannelKey = 1

// runRepairIn runs synnax repair with args on the data directory dir, reads its answers
// from in, and returns its output.
func runRepairIn(in io.Reader, dir string, args ...string) (string, error) {
	var out bytes.Buffer
	cmd := repair.NewCmd()
	cmd.SetIn(in)
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append(args, "--data", dir))
	err := cmd.Execute()
	return out.String(), err
}

// runRepair runs synnax repair with args on the data directory dir. Its input is a file
// that answers yes but is not a terminal, so the command takes no answer from it.
func runRepair(dir string, args ...string) (string, error) {
	GinkgoHelper()
	f := MustSucceed(os.CreateTemp(GinkgoT().TempDir(), "answers"))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	MustSucceed(f.WriteString("y\n"))
	MustSucceed(f.Seek(0, io.SeekStart))
	return runRepairIn(f, dir, args...)
}

// openDir opens the data directory dir and runs the Layer. The returned close stops the
// run and closes the Layer.
func openDir(ctx context.Context, dir string) (*storage.Layer, func()) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:     dir,
		Version:     "0.0.0",
		LogFileSize: LogFileSize,
	}))
	stop := GoRun(ctx, l.Run)
	return l, func() {
		GinkgoHelper()
		Expect(stop()).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
	}
}

// createOld makes dir hold the data of a Core before 0.63: a key-value store with no
// Cesium identity, and channel indexKey with one stamp at second in the old layout.
func createOld(ctx context.Context, dir string, second telem.TimeStamp) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: "0.0.0", LogFileSize: LogFileSize},
	))
	Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
	root := filepath.Join(dir, "cesium")
	Expect(os.RemoveAll(root)).To(Succeed())
	Expect(os.Mkdir(root, 0o700)).To(Succeed())
	b := telem.NewSeriesSecondsTSV(second).Data
	first := second * telem.SecondTS
	Expect(oldlayout.Write(
		MustSucceed(xfs.Default.Sub(root)),
		oldlayout.Key{
			Channel: oldlayout.Channel{
				Key:      indexKey,
				Index:    indexKey,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Counter: 1,
			Pointers: []oldlayout.Pointer{{
				TimeRange: first.Range(first + 1),
				File:      1,
				Size:      uint32(len(b)),
			}},
			Files: map[uint16][]byte{1: b},
		},
	)).To(Succeed())
}

// commit commits one stamp at second on channel indexKey of l.
func commit(ctx context.Context, l *storage.Layer, second telem.TimeStamp) {
	GinkgoHelper()
	w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{indexKey},
		Types:    map[cesium.ChannelKey]telem.DataType{indexKey: telem.TimestampT},
		Clock:    indexKey,
		Start:    second * telem.SecondTS,
	}))
	MustSucceed2(w.Write(ctx, telem.UnaryFrame(
		indexKey,
		telem.NewSeriesSecondsTSV(second),
	), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

// stamps returns the stamps of channel indexKey in the data directory dir, which it
// opens on the pointer log.
func stamps(ctx context.Context, dir string) []telem.TimeStamp {
	GinkgoHelper()
	l, closeLayer := openDir(ctx, dir)
	defer closeLayer()
	fr := MustSucceed(l.TS.Read(ctx, telem.TimeRangeMax, indexKey))
	var all []telem.TimeStamp
	for s := range fr.Series() {
		for b := range slices.Chunk(s.Data, 8) {
			all = append(all, telem.TimeStamp(binary.LittleEndian.Uint64(b)))
		}
	}
	return all
}

var _ = Describe("Repair", func() {
	var dir string
	BeforeEach(func() { dir = GinkgoT().TempDir() })

	Describe("a metadata store that records another database", func() {
		// The directory holds a stamp in the old layout, and one that the Core wrote
		// after it converted the files. The metadata store then lost their database.
		BeforeEach(func(ctx SpecContext) {
			createOld(ctx, dir, 1)
			l, closeLayer := openDir(ctx, dir)
			Expect(l.TS.Identity().Converted).To(BeTrue())
			commit(ctx, l, 2)
			Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
			closeLayer()
		})
		expectRefused := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.0.0",
				LogFileSize: LogFileSize,
			})).Error().To(MatchError(cesium.ErrIdentity))
		}

		DescribeTable("Should say what each flag keeps and refuse, naming --yes, with "+
			"no terminal", func(ctx SpecContext, flag, keeps, other string) {
			out, err := runRepair(dir, flag)
			Expect(err).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("--yes")),
			))
			Expect(out).To(And(ContainSubstring(keeps), ContainSubstring(other)))
			expectRefused(ctx)
		},
			Entry("--adopt", "--adopt", "--adopt keeps every telemetry file",
				"--convert would keep that telemetry, and move the files"),
			Entry("--convert", "--convert",
				"lacks the telemetry in the files that it moves",
				"--adopt would keep that telemetry, but not the telemetry that an "+
					"older Core wrote"),
		)

		It("Should keep every sample with --adopt --yes", func(ctx SpecContext) {
			expectRefused(ctx)
			Expect(MustSucceed(runRepair(dir, "--adopt", "--yes"))).
				To(ContainSubstring("Adopted the telemetry files."))
			Expect(stamps(ctx, dir)).
				To(Equal([]telem.TimeStamp{1 * telem.SecondTS, 2 * telem.SecondTS}))
		})

		DescribeTable("Should repair on a yes answer", func(
			ctx SpecContext,
			flag, done string,
			want []telem.TimeStamp,
		) {
			out := MustSucceed(runRepairIn(strings.NewReader("y\n"), dir, flag))
			Expect(out).To(And(ContainSubstring("[y/N]"), ContainSubstring(done)))
			Expect(stamps(ctx, dir)).To(Equal(want))
		},
			Entry("--adopt", "--adopt", "Adopted the telemetry files.",
				[]telem.TimeStamp{1 * telem.SecondTS, 2 * telem.SecondTS}),
			Entry("--convert", "--convert", "Moved the files of the new storage "+
				"layout aside", []telem.TimeStamp{1 * telem.SecondTS}),
		)

		DescribeTable("Should change nothing on an answer that is not yes", func(
			ctx SpecContext,
			flag, answer string,
		) {
			out := MustSucceed(runRepairIn(strings.NewReader(answer), dir, flag))
			Expect(out).To(And(
				ContainSubstring("[y/N]"),
				ContainSubstring("Changed nothing."),
			))
			expectRefused(ctx)
		},
			Entry("--adopt and no", "--adopt", "n\n"),
			Entry("--convert and no", "--convert", "no\n"),
			Entry("--adopt and an empty line", "--adopt", "\n"),
		)

		DescribeTable("Should refuse an input that ends with no answer, and change "+
			"nothing", func(ctx SpecContext, flag string) {
			out, err := runRepairIn(strings.NewReader(""), dir, flag)
			Expect(err).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the input ended with no answer")),
			))
			Expect(out).To(And(
				ContainSubstring("[y/N]"),
				Not(ContainSubstring("Changed nothing.")),
			))
			expectRefused(ctx)
		},
			Entry("--adopt", "--adopt"),
			Entry("--convert", "--convert"),
		)

		It("Should go back to the samples of the old layout with --convert --yes", func(
			ctx SpecContext,
		) {
			Expect(MustSucceed(runRepair(dir, "--convert", "--yes"))).
				To(MatchRegexp(`aside, with the suffix \.[0-9a-f]{16}\.undone\.`))
			Expect(stamps(ctx, dir)).To(Equal([]telem.TimeStamp{1 * telem.SecondTS}))
		})

		It("Should refuse a repair with both flags, and change nothing", func(
			ctx SpecContext,
		) {
			Expect(runRepair(dir, "--adopt", "--convert", "--yes")).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("give --adopt or --convert, not both")),
			))
			expectRefused(ctx)
		})

		It("Should name both flags when a repair with no flag finds the files of "+
			"another database, and change nothing", func(ctx SpecContext) {
			Expect(runRepair(dir, "--yes")).Error().To(And(
				MatchError(cesium.ErrIdentity),
				MatchError(ContainSubstring("`synnax repair --adopt`")),
			))
			expectRefused(ctx)
		})

		It("Should take neither the flags nor the answer from the environment", func(
			ctx SpecContext,
		) {
			for _, name := range []string{"YES", "ADOPT", "CONVERT"} {
				GinkgoT().Setenv("SYNNAX_"+name, "true")
			}
			viper.SetEnvPrefix("synnax")
			viper.AutomaticEnv()
			DeferCleanup(viper.Reset)
			Expect(runRepair(dir)).Error().To(MatchError(cesium.ErrIdentity))
			out, err := runRepair(dir, "--adopt")
			Expect(err).To(MatchError(ContainSubstring("--yes")))
			Expect(out).To(ContainSubstring("--adopt keeps every telemetry file"))
			expectRefused(ctx)
		})
	})

	DescribeTable("Should fail on data that opens, and keep the data", func(
		ctx SpecContext,
		flag string,
	) {
		l, closeLayer := openDir(ctx, dir)
		commit(ctx, l, 1)
		closeLayer()
		Expect(runRepair(dir, flag, "--yes")).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"records the database of the telemetry files already",
			)),
		))
		Expect(stamps(ctx, dir)).To(Equal([]telem.TimeStamp{1 * telem.SecondTS}))
	},
		Entry("--adopt", "--adopt"),
		Entry("--convert", "--convert"),
	)

	It("Should name each way in the help text", func() {
		var out bytes.Buffer
		cmd := repair.NewCmd()
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--help"})
		Expect(cmd.Execute()).To(Succeed())
		Expect(out.String()).To(And(
			ContainSubstring("With no flag, the command finds the damage of the "+
				"telemetry files"),
			ContainSubstring("A start of the Core makes the same repair without a "+
				"question"),
			ContainSubstring("--adopt keeps every telemetry file. Use it after a lost "+
				"or restored metadata store"),
			ContainSubstring("--convert goes back to the old files. Use it after an "+
				"undo of the update that converted the files."),
		))
	})

	Describe("damage of the telemetry files", func() {
		damage := func(ctx SpecContext) {
			GinkgoHelper()
			WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3},
				[]telem.TimeStamp{4})
			BreakCommit(dir, 3*telem.SecondTS)
		}
		expectCorrupt := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(storage.OpenLayer(ctx, PointerLog(dir), storage.LayerConfig{
				UpdateDisabled: new(true),
			})).Error().To(MatchError(ContainSubstring("corrupt")))
		}
		// breakHeads changes a byte of the header sector of each head of the
		// time-series storage of dir.
		breakHeads := func() {
			GinkgoHelper()
			root := filepath.Join(dir, "cesium")
			var heads int
			for _, info := range MustSucceed(os.ReadDir(root)) {
				if filepath.Ext(info.Name()) != ".head" {
					continue
				}
				f := MustSucceed(os.OpenFile(
					filepath.Clean(filepath.Join(root, info.Name())),
					os.O_RDWR,
					0,
				))
				b := make([]byte, 1)
				MustSucceed(f.ReadAt(b, 40))
				MustSucceed(f.WriteAt([]byte{b[0] ^ 0xFF}, 40))
				Expect(f.Close()).To(Succeed())
				heads++
			}
			Expect(heads).To(BeNumerically(">", 0))
		}

		It("Should list the damage and refuse, naming --yes, with no terminal", func(
			ctx SpecContext,
		) {
			damage(ctx)
			out, err := runRepair(dir)
			Expect(err).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("--yes")),
			))
			Expect(out).To(And(
				ContainSubstring("Bad frames in the storage log"),
				ContainSubstring("Data to rebuild"),
			))
			expectCorrupt(ctx)
		})

		It("Should repair with --yes, so the Core opens the data", func(
			ctx SpecContext,
		) {
			damage(ctx)
			Expect(MustSucceed(runRepair(dir, "--yes"))).
				To(ContainSubstring("Repaired. The Core can start."))
			Expect(Stamps(ctx, dir)).To(HaveLen(4))
		})

		It("Should repair on a yes answer, after the list", func(ctx SpecContext) {
			damage(ctx)
			out := MustSucceed(runRepairIn(strings.NewReader("y\n"), dir))
			Expect(out).To(MatchRegexp(
				`(?s)Bad frames in the storage log.*Repair the data\? \[y/N\] .*` +
					`Repaired\. The Core can start\.`,
			))
			Expect(Stamps(ctx, dir)).To(HaveLen(4))
		})

		It("Should list a record that breaks a rule, and skip it on a yes answer", func(
			ctx SpecContext,
		) {
			WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3})
			cesiumtestutil.AppendRefusedSeal(
				MustSucceed(xfs.Default.Sub(filepath.Join(dir, "cesium"))),
			)
			Expect(storage.OpenLayer(ctx, PointerLog(dir))).Error().
				To(MatchError(ContainSubstring("Run `synnax repair`")))
			out := MustSucceed(runRepairIn(strings.NewReader("y\n"), dir))
			Expect(out).To(MatchRegexp(
				`(?s)Records that break a rule.*Seal.*which no create made.*` +
					`Repair the data\? \[y/N\] .*Repaired\. The Core can start\.`,
			))
			Expect(Stamps(ctx, dir)).To(HaveLen(3))
		})

		It("Should change nothing on an answer that is not yes", func(ctx SpecContext) {
			damage(ctx)
			logFile := filepath.Clean(
				filepath.Join(dir, "cesium", "0000000000000001.log"),
			)
			before := MustSucceed(os.ReadFile(logFile))
			out := MustSucceed(runRepairIn(strings.NewReader("n\n"), dir))
			Expect(out).To(And(
				ContainSubstring("Bad frames in the storage log"),
				HaveSuffix("[y/N] \nChanged nothing.\n"),
			))
			Expect(os.ReadFile(logFile)).To(Equal(before))
			expectCorrupt(ctx)
		})

		It("Should list each head that does not load, and repair from the logs", func(
			ctx SpecContext,
		) {
			WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3})
			breakHeads()
			expectCorrupt(ctx)
			Expect(MustSucceed(runRepair(dir, "--yes"))).To(And(
				ContainSubstring("Heads, logs, and parts that do not load"),
				ContainSubstring("Repaired. The Core can start."),
			))
			Expect(Stamps(ctx, dir)).To(HaveLen(3))
		})

		// writeParts writes one sample of the index at each of 1 to 4 s, each in a
		// part of the time-series storage of dir.
		writeParts := func(ctx SpecContext) {
			GinkgoHelper()
			clock := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
			cfg := PointerLog(dir)
			cfg.Clock, cfg.PartSize = clock, telem.Byte
			l := MustSucceed(storage.OpenLayer(ctx, cfg))
			stop := GoRun(ctx, l.Run)
			// The switch after a commit seals its segment, and the next switch moves
			// its record to a part. The switch to log 5 removes log 3, so the part of
			// switch 3 is older than each log.
			for g := 2; g <= 5; g++ {
				second := telem.TimeStamp(g - 1)
				w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{IndexKey},
					Types: map[cesium.ChannelKey]telem.DataType{
						IndexKey: telem.TimestampT,
					},
					Clock: IndexKey,
					Start: second * telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(
					IndexKey,
					telem.NewSeriesSecondsTSV(second),
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				Eventually(clock.Deadlines).WithTimeout(10 * time.Second).
					Should(ContainElement(
						BeTemporally("==", clock.Now().Add(24*time.Hour)),
					))
				clock.Advance(25 * time.Hour)
				head := filepath.Join(dir, "cesium", fmt.Sprintf("%016x.head", g))
				Eventually(func() error {
					_, err := os.Stat(head)
					return err
				}).WithTimeout(10 * time.Second).Should(Succeed())
			}
			Expect(stop()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		}

		It("Should list each channel whose deleted samples can be back, when it loads "+
			"them from a part older than each log", func(ctx SpecContext) {
			writeParts(ctx)
			breakHeads()
			out := MustSucceed(runRepair(dir, "--yes"))
			Expect(out).To(MatchRegexp(
				`(?m)^Channels whose deleted samples can be back\n` +
					`CHANNEL +SEGMENTS +TIME RANGE\n` +
					strconv.Itoa(int(IndexKey)) + ` +[1-9][0-9]* +\S`,
			))
			Expect(out).To(ContainSubstring("Repaired. The Core can start."))
			Expect(Stamps(ctx, dir)).To(Equal([]telem.TimeStamp{
				telem.SecondTS,
				2 * telem.SecondTS,
				3 * telem.SecondTS,
				4 * telem.SecondTS,
			}))
		})

		It("Should list the channels of a bad part whose records do not read",
			func(ctx SpecContext) {
				writeParts(ctx)
				root := MustSucceed(os.OpenRoot(filepath.Join(dir, "cesium")))
				var parts int
				for _, info := range MustSucceed(fs.ReadDir(root.FS(), ".")) {
					if filepath.Ext(info.Name()) != ".part" {
						continue
					}
					// The flip fails both checksums of the one chunk of the part,
					// which holds its channel records.
					b := MustSucceed(root.ReadFile(info.Name()))
					b[4096+8] ^= 0xFF
					Expect(root.WriteFile(info.Name(), b, 0o600)).To(Succeed())
					parts++
				}
				Expect(root.Close()).To(Succeed())
				Expect(parts).To(BeNumerically(">", 0))
				out := MustSucceed(runRepair(dir, "--yes"))
				Expect(out).To(MatchRegexp(
					`(?m)^Channels that can lack samples of a bad part\n` +
						`CHANNEL +PART +SEGMENTS +TIME RANGE\n` +
						strconv.Itoa(int(IndexKey)) + ` +[1-9][0-9]* +unknown +\S`,
				))
				Expect(out).To(ContainSubstring("Repaired. The Core can start."))
			})

		It("Should list old files that stay in place before and after confirmation",
			func(ctx SpecContext) {
				damage(ctx)
				key := strconv.Itoa(int(IndexKey))
				path := filepath.Join(dir, "cesium", key)
				empty := filepath.Clean(filepath.Join(path, "2.domain"))
				old := filepath.Clean(filepath.Join(path, "10.domain"))
				Expect(os.WriteFile(old, []byte("data"), 0o600)).To(Succeed())
				Expect(os.WriteFile(empty, nil, 0o600)).To(Succeed())
				preview, err := runRepair(dir)
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(preview).To(ContainSubstring(
					"Old files left in place without a segment\nFILE\n" +
						key + "/2.domain\n" + key + "/10.domain\n",
				))
				Expect(preview).NotTo(ContainSubstring("Files to set aside"))
				out := MustSucceed(runRepair(dir, "--yes"))
				Expect(out).To(HavePrefix(preview))
				Expect(out).To(ContainSubstring("Repaired. The Core can start."))
				Expect(os.ReadFile(old)).To(Equal([]byte("data")))
				Expect(os.ReadFile(empty)).To(BeEmpty())
				Expect(runRepair(dir)).
					To(Equal("Nothing to repair: the database opens.\n"))
			})

		It("Should list the samples that a segment file cut short lacks, with their "+
			"time range", func(ctx SpecContext) {
			damage(ctx)
			files := MustSucceed(
				filepath.Glob(filepath.Join(dir, "cesium", "*", "*.seg")),
			)
			Expect(files).To(HaveLen(1))
			// The four stamps take 32 bytes.
			Expect(os.Truncate(files[0], 8)).To(Succeed())
			out := MustSucceed(runRepair(dir, "--yes"))
			tr := (1 * telem.SecondTS).Range(4*telem.SecondTS + 1)
			Expect(out).To(MatchRegexp(
				`%d +%[1]d/0000000000000001\.seg +3 +24 +%s +its file holds 8 of its 32 `+
					`committed bytes`,
				IndexKey,
				regexp.QuoteMeta(tr.String()),
			))
			Expect(out).To(And(
				ContainSubstring("To keep it, copy these files"),
				ContainSubstring("Repaired. The Core can start."),
			))
		})

		It("Should list the channel of samples whose unit is lost", func(
			ctx SpecContext,
		) {
			WriteSyncedData(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3},
				[]telem.TimeStamp{4})
			// The first commit shares its frame with the records of the segments.
			BreakCommit(dir, telem.SecondTS)
			Expect(MustSucceed(runRepair(dir, "--yes"))).To(MatchRegexp(
				`(?m)^Channels with samples whose unit is lost\nCHANNEL\n%d$`,
				DataKey,
			))
		})

		It("Should list a segment file that is gone first, with the data that it "+
			"times, and say to put it back", func(ctx SpecContext) {
			WriteSyncedData(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3},
				[]telem.TimeStamp{4})
			BreakCommit(dir, 3*telem.SecondTS)
			files := MustSucceed(filepath.Glob(filepath.Join(
				dir, "cesium", strconv.Itoa(int(IndexKey)), "*.seg",
			)))
			Expect(files).To(HaveLen(1))
			Expect(os.Remove(files[0])).To(Succeed())
			out, err := runRepair(dir)
			Expect(err).To(MatchError(validate.ErrValidation))
			file := `/[0-9a-f]{16}\.seg`
			Expect(out).To(MatchRegexp(
				`^\nSegments whose files are gone\nCHANNEL +FILE +TIME RANGE\n`+
					`%d +%[1]d%s +%s\n\nData that loses its stamps\n`+
					`CHANNEL +FILE +SAMPLES +BYTES +TIME RANGE\n%d +%[4]d%[2]s +2 +16 `,
				IndexKey,
				file,
				regexp.QuoteMeta(
					(1 * telem.SecondTS).Range(4*telem.SecondTS+1).String(),
				),
				DataKey,
			))
			Expect(
				out,
			).To(ContainSubstring("Put the files back in the cesium directory"))
		})

		It("Should say that data that opens has nothing to repair", func(
			ctx SpecContext,
		) {
			WriteSynced(ctx, dir, []telem.TimeStamp{1, 2})
			Expect(runRepair(dir)).
				To(Equal("Nothing to repair: the database opens.\n"))
		})

		It("Should refuse while an update of the data did not commit, and change "+
			"nothing", func(ctx SpecContext) {
			damage(ctx)
			Expect(os.WriteFile(
				filepath.Join(dir, "UPDATING"),
				[]byte("backup\n0.60.0"),
				0o600,
			)).To(Succeed())
			out, err := runRepair(dir, "--yes")
			Expect(err).To(And(
				MatchError(func(err error) bool {
					return errors.Is(err, storage.ErrRefused)
				}, "storage.ErrRefused"),
				MatchError(ContainSubstring("update of the data to Core 0.60.0")),
			))
			Expect(out).To(BeEmpty())
			Expect(os.Remove(filepath.Join(dir, "UPDATING"))).To(Succeed())
			expectCorrupt(ctx)
		})
	})
})
