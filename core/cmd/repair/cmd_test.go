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
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/synnax/cmd/repair"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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

// openDir opens the data directory dir, on the pointer log when onLog is true, and runs
// the Layer. The returned close stops the run and closes the Layer.
func openDir(ctx context.Context, dir string, onLog bool) (*storage.Layer, func()) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:           dir,
		Version:           "0.0.0",
		PointerLogEnabled: new(onLog),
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
		storage.LayerConfig{Dirname: dir, Version: "0.0.0"},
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
	l, closeLayer := openDir(ctx, dir, true)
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
			l, closeLayer := openDir(ctx, dir, true)
			Expect(l.TS.Identity().Converted).To(BeTrue())
			commit(ctx, l, 2)
			Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
			closeLayer()
		})
		expectRefused := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:           dir,
				Version:           "0.0.0",
				PointerLogEnabled: new(true),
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

		DescribeTable("Should refuse a repair with no flag or both, and change nothing",
			func(ctx SpecContext, args ...string) {
				Expect(runRepair(dir, args...)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("give --adopt or --convert")),
				))
				expectRefused(ctx)
			},
			Entry("no flag", "--yes"),
			Entry("both flags", "--adopt", "--convert", "--yes"),
		)

		It("Should take neither the flags nor the answer from the environment", func(
			ctx SpecContext,
		) {
			for _, name := range []string{"YES", "ADOPT", "CONVERT"} {
				GinkgoT().Setenv("SYNNAX_"+name, "true")
			}
			viper.SetEnvPrefix("synnax")
			viper.AutomaticEnv()
			DeferCleanup(viper.Reset)
			Expect(runRepair(dir)).Error().
				To(MatchError(ContainSubstring("give --adopt or --convert")))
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
		l, closeLayer := openDir(ctx, dir, true)
		Expect(l.TS.CreateChannel(ctx, cesium.Channel{
			Key:      indexKey,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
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

	It("Should name both cases in the help text", func() {
		var out bytes.Buffer
		cmd := repair.NewCmd()
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--help"})
		Expect(cmd.Execute()).To(Succeed())
		Expect(out.String()).To(And(
			ContainSubstring("--adopt keeps every telemetry file. Use it after a lost "+
				"or restored metadata store"),
			ContainSubstring("--convert goes back to the old files. Use it after an "+
				"undo of the update that converted the files."),
		))
	})
})
