// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package purge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/cmd/purge"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// channels holds the channels that writeOld writes, by key.
var channels = map[cesium.ChannelKey]oldlayout.Channel{
	12: {Key: 12, Index: 12, IsIndex: true, DataType: telem.TimestampT, Version: 3},
	13: {Key: 13, Index: 12, DataType: telem.Float64T, Version: 3},
	14: {Key: 14, Index: 14, IsIndex: true, DataType: telem.TimestampT, Version: 3},
	15: {Key: 15, Index: 14, DataType: telem.Float64T, Version: 3},
}

// createKept makes a data directory in a new temporary directory that holds channel 12
// with data and no channel record, in the layout of a Core before 0.63, and returns it.
func createKept(ctx SpecContext) string {
	GinkgoHelper()
	dir := MustSucceed(os.MkdirTemp("", "synnax-purge"))
	DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: "0.0.0", LogFileSize: LogFileSize},
	))
	Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
	root := filepath.Join(dir, "cesium")
	Expect(os.RemoveAll(root)).To(Succeed())
	Expect(os.Mkdir(root, 0o700)).To(Succeed())
	writeOld(dir, 1, map[cesium.ChannelKey]telem.Series{
		12: telem.NewSeriesSecondsTSV(1, 2, 3),
	})
	return dir
}

// writeOld writes the series of each channel to the Cesium directory of dir from start
// seconds, as a Core before 0.63 does: one more data file and pointer per channel.
func writeOld(
	dir string,
	start telem.TimeStamp,
	series map[cesium.ChannelKey]telem.Series,
) {
	GinkgoHelper()
	fs := MustSucceed(xfs.Default.Sub(filepath.Join(dir, "cesium")))
	held := make(map[cesium.ChannelKey]oldlayout.Key)
	for _, k := range MustSucceed(oldlayout.Read(fs)) {
		held[k.Channel.Key] = k
	}
	written := make([]oldlayout.Key, 0, len(series))
	for key, s := range series {
		k, ok := held[key]
		if !ok {
			k = oldlayout.Key{Channel: channels[key], Files: map[uint16][]byte{}}
		}
		k.Counter++
		file := uint16(k.Counter)
		k.Files[file] = s.Data
		first := start * telem.SecondTS
		k.Pointers = append(k.Pointers, oldlayout.Pointer{
			TimeRange: first.Range(
				first + telem.TimeStamp(s.Len()-1)*telem.SecondTS + 1,
			),
			File: file,
			Size: uint32(len(s.Data)),
		})
		written = append(written, k)
	}
	Expect(oldlayout.Write(fs, written...)).To(Succeed())
}

// endedClock is the clock of channel 13 in the data directory that createClocked makes.
const endedClock cesium.ChannelKey = 50

// createClocked makes a data directory in a new temporary directory, on the pointer
// log, that holds channel 13 with data stamped by endedClock, and no channel records,
// and returns it. A purge of 13 ends endedClock.
func createClocked(ctx SpecContext) string {
	GinkgoHelper()
	dir := MustSucceed(os.MkdirTemp("", "synnax-purge"))
	DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
	l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname: dir,
		Version: "0.0.0",
		ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
			return []cesium.ChannelKey{endedClock}, nil
		},
		LogFileSize: LogFileSize,
	}))
	stop := StartRun(l.Run)
	// No channel records, so no key is a recorded index.
	l.TS.SetRecordedClocks(nil)
	w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
		Groups: []cesium.Group{{Keys: []cesium.ChannelKey{13}}},
		Types: map[cesium.ChannelKey]telem.DataType{
			endedClock: telem.TimestampT,
			13:         telem.Float64T,
		},
		Start: telem.SecondTS,
	}))
	Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{endedClock}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(
		[]cesium.ChannelKey{endedClock, 13},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		},
	), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
	stop()
	Expect(l.Close(ctx)).To(Succeed())
	return dir
}

// holdInDrop writes a pending drop of key to the data directory dir, as a channel
// delete whose storage delete has not finished leaves it.
func holdInDrop(ctx SpecContext, dir string, key channel.Key) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: "0.0.0", LogFileSize: LogFileSize},
	))
	Expect(gorp.NewCreate[uuid.UUID, *channel.PendingDrop]().
		Entry(&channel.PendingDrop{Key: uuid.New(), Keys: channel.Keys{key}}).
		Exec(ctx, l.Gorp)).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
}

// recordIndex writes the channel record of the index channel key to the data directory
// dir.
func recordIndex(ctx SpecContext, dir string, key channel.Key) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: "0.0.0", LogFileSize: LogFileSize},
	))
	Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
		Entry(&channel.Channel{
			Handle:     "index",
			RawKey:   key,
			DataType: telem.TimestampT,
		}).
		Exec(ctx, l.Gorp)).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
}

// runPurge runs synnax purge with args on the data directory dir, and returns its
// output.
func runPurge(dir string, args ...string) (string, error) {
	var out bytes.Buffer
	cmd := purge.NewCmd()
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append(args, "--data", dir))
	err := cmd.Execute()
	return out.String(), err
}

// entries returns the path of each file and directory in dir, relative to dir.
func entries(dir string) []string {
	GinkgoHelper()
	var found []string
	Expect(filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		found = append(found, MustSucceed(filepath.Rel(dir, path)))
		return nil
	})).To(Succeed())
	return found
}

// skipped adds to the v0.62 root of dir a channel directory 77 that holds a data file
// and no meta.json, which the open skips and reports.
func skipped(dir string) {
	GinkgoHelper()
	skip := filepath.Join(dir, "cesium", "77")
	Expect(os.Mkdir(skip, 0o700)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(skip, "1.domain"), []byte{1}, 0o600)).
		To(Succeed())
}

// skipReport is what each open prints for the directory that skipped adds.
const skipReport = "Storage reported: channel <77>: skipped a channel directory of " +
	"the old layout that holds no channel: invalid channel metadata\n"

// convertReport is what the convert of the v0.62 root prints for that directory.
const convertReport = "Storage reported: the conversion left these files unread: " +
	"the directory 77 (channel 77, skipped: no meta.json)\n"

var _ = Describe("Purge", func() {
	var dir string
	BeforeEach(func(ctx SpecContext) { dir = createKept(ctx) })

	run := func(args ...string) (string, error) { return runPurge(dir, args...) }

	It("Should list the data that no channel names, then remove it", func() {
		Expect(MustSucceed(run())).To(SatisfyAll(
			ContainSubstring("CHANNEL  BYTES"),
			MatchRegexp(`(?m)^12 +\d+$`),
			ContainSubstring("run synnax purge <channel>"),
		))
		Expect(MustSucceed(run("12"))).To(Equal("Removed the data of channel 12.\n"))
		Expect(filepath.Join(dir, "cesium", "12")).ToNot(BeAnExistingFile())
		Expect(MustSucceed(run())).
			To(Equal("No channel holds data without a channel record.\n"))
	})

	It("Should list the data that an undo leaves with no channel on a pointer log "+
		"root, then remove it", func(ctx SpecContext) {
		dir := MustSucceed(os.MkdirTemp("", "synnax-purge"))
		DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
		l := MustSucceed(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.0.0",
				LogFileSize: LogFileSize,
			},
		))
		stop := StartRun(l.Run)
		w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{12},
			Types:    map[cesium.ChannelKey]telem.DataType{12: telem.TimestampT},
			Clock:    12,
			Start:    telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{12},
			[]telem.Series{telem.NewSeriesSecondsTSV(1, 2, 3)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(l.Close(ctx)).To(Succeed())
		Expect(MustSucceed(runPurge(dir))).To(SatisfyAll(
			ContainSubstring("CHANNEL  BYTES"),
			MatchRegexp(`(?m)^12 +\d+$`),
		))
		Expect(filepath.Join(dir, "cesium", "12")).To(BeADirectory())
		Expect(MustSucceed(runPurge(dir, "12"))).
			To(Equal("Removed the data of channel 12.\n"))
		Expect(filepath.Join(dir, "cesium", "12")).ToNot(BeAnExistingFile())
		Expect(MustSucceed(runPurge(dir))).
			To(Equal("No channel holds data without a channel record.\n"))
	})

	It("Should remove the files of the clock that a purge ends with its last key "+
		"before it returns", func(ctx SpecContext) {
		dir := createClocked(ctx)
		clockDir := filepath.Join(dir, "cesium", "50")
		Expect(clockDir).To(BeADirectory())
		Expect(MustSucceed(runPurge(dir, "13"))).
			To(Equal("Removed the data of channel 13.\n"))
		Expect(filepath.Join(dir, "cesium", "13")).ToNot(BeAnExistingFile())
		Expect(clockDir).ToNot(BeAnExistingFile())
	})

	It("Should leave a key with no data as it is, and name it", func() {
		Expect(MustSucceed(run("13"))).To(Equal("Channel 13 holds no data.\n"))
		Expect(MustSucceed(run())).To(MatchRegexp(`(?m)^12 +\d+$`))
	})

	It("Should remove the data of the keys that hold it, and name the rest", func() {
		Expect(MustSucceed(run("12", "13", "14"))).To(Equal(
			"Removed the data of channel 12.\nChannels 13 and 14 hold no data.\n",
		))
		Expect(MustSucceed(run())).
			To(Equal("No channel holds data without a channel record.\n"))
	})

	It("Should refuse a key whose data a pending drop holds, and remove nothing", func(
		ctx SpecContext,
	) {
		holdInDrop(ctx, dir, 12)
		Expect(run("12")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"channel 12 has a delete in progress. Start the Core to finish it",
			)),
		))
		Expect(filepath.Join(dir, "cesium", "12")).To(BeADirectory())
	})

	It("Should print a channel directory that the open skips with the list", func() {
		skipped(dir)
		Expect(MustSucceed(run())).To(SatisfyAll(
			MatchRegexp(`(?m)^12 +\d+$`),
			MatchRegexp(`(?m)^77 +1$`),
			HaveSuffix("\n\n"+skipReport+"\n"+convertReport),
		))
		Expect(
			MustSucceed(run("77")),
		).To(Equal("Removed the data of channel 77.\n\n" + skipReport))
		Expect(filepath.Join(dir, "cesium", "77")).ToNot(BeAnExistingFile())
	})

	It("Should remove the data beside a channel directory that the open skips, and "+
		"print the directory", func() {
		skipped(dir)
		Expect(MustSucceed(run("12"))).To(Equal(
			"Removed the data of channel 12.\n\n" + skipReport + "\n" + convertReport,
		))
		Expect(filepath.Join(dir, "cesium", "12")).ToNot(BeAnExistingFile())
	})

	It("Should print the reports of the open when it refuses a purge", func(
		ctx SpecContext,
	) {
		holdInDrop(ctx, dir, 12)
		skipped(dir)
		out, err := run("12")
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel 12 has a delete in progress")),
		))
		Expect(out).To(Equal("\n" + skipReport))
	})

	It("Should remove the files of an index purged with its data channel", func() {
		writeOld(dir, 10, map[cesium.ChannelKey]telem.Series{
			12: telem.NewSeriesSecondsTSV(10, 11, 12),
			13: telem.NewSeriesV(1.0, 2.0, 3.0),
		})
		Expect(MustSucceed(run("12", "13"))).
			To(Equal("Removed the data of channels 12 and 13.\n"))
		for _, key := range []string{"12", "13"} {
			Expect(filepath.Join(dir, "cesium", key)).ToNot(BeAnExistingFile())
		}
	})

	It("Should remove the data of the last channel of an index with a channel "+
		"record, and keep the index", func(ctx SpecContext) {
		writeOld(dir, 10, map[cesium.ChannelKey]telem.Series{
			12: telem.NewSeriesSecondsTSV(10, 11, 12),
			13: telem.NewSeriesV(1.0, 2.0, 3.0),
		})
		recordIndex(ctx, dir, 12)
		Expect(MustSucceed(run("13"))).To(Equal("Removed the data of channel 13.\n"))
		Expect(filepath.Join(dir, "cesium", "13")).ToNot(BeAnExistingFile())
		Expect(filepath.Join(dir, "cesium", "12")).To(BeADirectory())
		Expect(MustSucceed(run())).
			To(Equal("No channel holds data without a channel record.\n"))
	})

	It("Should fail a purge of an index whose deleted data channel storage cannot "+
		"remove, naming the index and the failure of the data channel, and finish "+
		"the purge at a rerun", func() {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			Skip("only a user other than root on Unix cannot remove the files of a " +
				"directory with no write access")
		}
		writeOld(dir, 10, map[cesium.ChannelKey]telem.Series{
			12: telem.NewSeriesSecondsTSV(10, 11, 12),
			13: telem.NewSeriesV(1.0, 2.0, 3.0),
		})
		// The list converts the root, which writes into the directory of each channel.
		MustSucceed(run())
		removeFailed := Satisfy(func(err error) bool {
			return errors.Is(err, cesium.ErrRemoveFailed)
		})
		index := filepath.Join(dir, "cesium", "12")
		data := filepath.Join(dir, "cesium", "13")
		Expect(os.Chmod(data, 0o500)).To(Succeed())
		// A spec that fails before the rerun leaves the directory with no write access.
		DeferCleanup(func() {
			Expect(os.Chmod(data, 0o700)).To(Or(Succeed(), MatchError(fs.ErrNotExist)))
		})
		Expect(run("13")).Error().To(removeFailed)
		// The index goes only once its deleted data channel goes.
		out, err := run("12")
		Expect(err).To(SatisfyAll(
			removeFailed,
			MatchError(ContainSubstring("the data of channel 12 is still on disk")),
			MatchError(ContainSubstring("channel <13>")),
		))
		Expect(out).ToNot(ContainSubstring("Removed"))
		Expect(index).To(BeADirectory())
		Expect(os.Chmod(data, 0o700)).To(Succeed())
		Expect(MustSucceed(run("12"))).To(Equal("Channel 12 holds no data.\n"))
		Expect(index).ToNot(BeAnExistingFile())
		Expect(data).ToNot(BeAnExistingFile())
	})

	It("Should remove the data of a channel while storage fails to remove its index "+
		"purged with it, and name each", func() {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			Skip("only a user other than root on Unix cannot remove the files of a " +
				"directory with no write access")
		}
		writeOld(dir, 10, map[cesium.ChannelKey]telem.Series{
			12: telem.NewSeriesSecondsTSV(10, 11, 12),
			13: telem.NewSeriesV(1.0, 2.0, 3.0),
		})
		// The list converts the root, which writes into the directory of each channel.
		MustSucceed(run())
		index := filepath.Join(dir, "cesium", "12")
		Expect(os.Chmod(index, 0o500)).To(Succeed())
		DeferCleanup(func() {
			Expect(os.Chmod(index, 0o700)).To(Or(Succeed(), MatchError(fs.ErrNotExist)))
		})
		out, err := run("12", "13")
		Expect(err).To(SatisfyAll(
			Satisfy(func(err error) bool {
				return errors.Is(err, cesium.ErrRemoveFailed)
			}),
			MatchError(ContainSubstring("the data of channel 12 is still on disk")),
		))
		Expect(out).To(HavePrefix("Removed the data of channel 13.\n"))
		Expect(filepath.Join(dir, "cesium", "13")).ToNot(BeAnExistingFile())
		Expect(index).To(BeADirectory())
	})

	It("Should remove the data of a channel while storage fails to remove another "+
		"deleted channel, and report that failure", func() {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			Skip("only a user other than root on Unix cannot remove the files of a " +
				"directory with no write access")
		}
		writeOld(dir, 10, map[cesium.ChannelKey]telem.Series{
			12: telem.NewSeriesSecondsTSV(10, 11, 12),
			13: telem.NewSeriesV(1.0, 2.0, 3.0),
			14: telem.NewSeriesSecondsTSV(10, 11, 12),
			15: telem.NewSeriesV(1.0, 2.0, 3.0),
		})
		// The list converts the root, which writes into the directory of each channel.
		MustSucceed(run())
		failing := filepath.Join(dir, "cesium", "13")
		Expect(os.Chmod(failing, 0o500)).To(Succeed())
		DeferCleanup(func() {
			Expect(os.Chmod(failing, 0o700)).To(Succeed())
		})
		Expect(run("13")).Error().To(SatisfyAll(
			Satisfy(
				func(err error) bool { return errors.Is(err, cesium.ErrRemoveFailed) },
			),
			MatchError(
				ContainSubstring("the data of channels 12 and 13 is still on disk"),
			),
		))
		out := MustSucceed(run("15"))
		Expect(out).To(HavePrefix("Removed the data of channel 15.\n"))
		Expect(out).To(ContainSubstring("Storage reported:"))
		Expect(out).To(ContainSubstring("channel <13>"))
		Expect(filepath.Join(dir, "cesium", "15")).ToNot(BeAnExistingFile())
		// The purge of 15 ends 14, a clock with no record that 15 leaves with no user.
		Expect(filepath.Join(dir, "cesium", "14")).ToNot(BeAnExistingFile())
	})

	It("Should remove a channel whose index ends in a torn pointer", func() {
		f := MustSucceed(os.OpenFile(
			filepath.Clean(filepath.Join(dir, "cesium", "12", "index.domain")),
			os.O_WRONLY,
			0,
		))
		// The zero pointer that a torn truncate leaves after the written one.
		MustSucceed(f.WriteAt(make([]byte, 26), 26))
		Expect(f.Close()).To(Succeed())
		Expect(MustSucceed(run("12"))).To(Equal("Removed the data of channel 12.\n"))
		Expect(filepath.Join(dir, "cesium", "12")).ToNot(BeAnExistingFile())
	})

	It("Should remove nothing when storage cannot read which keys an index times",
		func(ctx SpecContext) {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				Skip("only a user other than root on Unix cannot read a file with no " +
					"read access")
			}
			l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.0.0",
				LogFileSize: LogFileSize,
				PartSize:    telem.Byte,
			}))
			stop := StartRun(l.Run)
			var parts []string
			Eventually(func(g Gomega) {
				parts = MustSucceed(
					filepath.Glob(filepath.Join(dir, "cesium", "*.part")),
				)
				g.Expect(parts).ToNot(BeEmpty())
			}).Should(Succeed())
			stop()
			Expect(l.Close(ctx)).To(Succeed())
			for _, part := range parts {
				Expect(os.Chmod(part, 0)).To(Succeed())
			}
			out, err := run("12")
			Expect(err).To(SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				MatchError(ContainSubstring("so the purge removes nothing")),
			))
			Expect(out).ToNot(ContainSubstring("Removed"))
			for _, part := range parts {
				Expect(os.Chmod(part, 0o600)).To(Succeed())
			}
			Expect(MustSucceed(run("12"))).
				To(Equal("Removed the data of channel 12.\n"))
		})

	It("Should name a key given twice once", func() {
		Expect(MustSucceed(run("12", "12"))).
			To(Equal("Removed the data of channel 12.\n"))
	})

	It("Should remove the data beside the directory of an old virtual channel", func() {
		virtual := filepath.Join(dir, "cesium", "88")
		Expect(os.Mkdir(virtual, 0o700)).To(Succeed())
		meta := MustSucceed(json.Marshal(map[string]any{
			"key":       88,
			"virtual":   true,
			"data_type": "float32",
		}))
		Expect(os.WriteFile(filepath.Join(virtual, "meta.json"), meta, 0o600)).
			To(Succeed())
		Expect(MustSucceed(run("12"))).To(Equal("Removed the data of channel 12.\n"))
	})

	It(
		"Should refuse a data directory that does not exist, and create nothing",
		func() {
			missing := filepath.Join(dir, "missing")
			Expect(runPurge(missing)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("found no data of a Core in "+missing)),
			))
			Expect(missing).ToNot(BeAnExistingFile())
		},
	)

	DescribeTable(
		"Should refuse an existing directory that holds no data of a Core, and "+
			"change nothing in it",
		func(pathOf func() string) {
			path := pathOf()
			before := entries(path)
			Expect(runPurge(path)).Error().To(MatchError(validate.ErrValidation))
			Expect(entries(path)).To(Equal(before))
		},
		Entry("an empty directory", func() string { return GinkgoT().TempDir() }),
		Entry(
			"the Cesium directory of a data directory",
			func() string { return filepath.Join(dir, "cesium") },
		),
	)

	It("Should not list the data of a Core whose metadata disk is missing", func() {
		kv := filepath.Join(dir, "kv")
		Expect(os.RemoveAll(kv)).To(Succeed())
		// The mount point of a disk that is not mounted.
		Expect(os.Mkdir(kv, 0o700)).To(Succeed())
		Expect(run()).Error().
			To(MatchError(ContainSubstring("no data at %s: mount its disk", kv)))
		Expect(os.ReadDir(kv)).To(BeEmpty())
	})

	It("Should compress no data of a channel that it keeps", func(ctx SpecContext) {
		dir := createClocked(ctx)
		// blockSamples is the number of 8-byte samples in a block of a segment file.
		const blockSamples = 1 << 13
		l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:             dir,
			Version:             "0.0.0",
			LogFileSize:         LogFileSize,
			CompressionDisabled: new(true),
		}))
		stop := StartRun(l.Run)
		keys := []cesium.ChannelKey{14, 15}
		write := func(start telem.TimeStamp, n int) {
			GinkgoHelper()
			w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Types: map[cesium.ChannelKey]telem.DataType{
					14: telem.TimestampT,
					15: telem.Float64T,
				},
				Clock: 14,
				Start: start,
			}))
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = start.Add(telem.TimeSpan(i) * telem.Millisecond)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps), telem.NewSeries(make([]float64, n)),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		write(telem.SecondTS, 3*blockSamples)
		// A write a year later ends the files of the first one.
		write(telem.SecondTS.Add(365*telem.Day), 1)
		stop()
		Expect(l.Close(ctx)).To(Succeed())
		segments := func() map[string]int64 {
			GinkgoHelper()
			sizes := make(map[string]int64)
			for _, key := range []string{"14", "15"} {
				for _, path := range MustSucceed(
					filepath.Glob(filepath.Join(dir, "cesium", key, "*.seg")),
				) {
					sizes[path] = MustSucceed(os.Stat(path)).Size()
				}
			}
			return sizes
		}
		before := segments()
		Expect(before).To(HaveLen(4))
		Expect(MustSucceed(runPurge(dir, "13"))).
			To(Equal("Removed the data of channel 13.\n"))
		Expect(segments()).To(Equal(before))
	})

	It("Should refuse an argument that is not a channel key", func() {
		Expect(run("pump")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`"pump" is not a channel key`)),
		))
	})
})
