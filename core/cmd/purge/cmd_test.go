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
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/cmd/purge"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createKept makes a data directory in a new temporary directory that holds channel 12
// with data and no channel record, and returns it.
func createKept(ctx SpecContext) string {
	GinkgoHelper()
	dir := MustSucceed(os.MkdirTemp("", "synnax-purge"))
	DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: "0.0.0"},
	))
	Expect(l.TS.CreateChannel(ctx, cesium.Channel{
		Key:      12,
		IsIndex:  true,
		DataType: telem.TimestampT,
	})).To(Succeed())
	write(ctx, l, telem.SecondTS, telem.UnaryFrame(
		cesium.ChannelKey(12),
		telem.NewSeriesSecondsTSV(1, 2, 3),
	))
	Expect(l.Close(ctx)).To(Succeed())
	return dir
}

// write writes fr to the Cesium DB of l from start through one writer on the clock of
// channel 12, and commits it.
func write(ctx SpecContext, l *storage.Layer, start telem.TimeStamp, fr cesium.Frame) {
	GinkgoHelper()
	w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
		Channels: fr.KeysSlice(),
		Clock:    12,
		Start:    start,
	}))
	MustSucceed2(w.Write(ctx, fr, nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close()).To(Succeed())
}

// holdInDrop writes a pending drop of key to the data directory dir, as a channel
// delete whose storage delete has not finished leaves it.
func holdInDrop(ctx SpecContext, dir string, key channel.Key) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: "0.0.0"},
	))
	Expect(gorp.NewCreate[uuid.UUID, channel.PendingDrop]().
		Entry(&channel.PendingDrop{Key: uuid.New(), Keys: channel.Keys{key}}).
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
		Expect(MustSucceed(run())).
			To(Equal("No channel holds data without a channel record.\n"))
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
		Expect(os.Mkdir(filepath.Join(dir, "cesium", "77"), 0o700)).To(Succeed())
		Expect(MustSucceed(run())).To(SatisfyAll(
			MatchRegexp(`(?m)^12 +\d+$`),
			ContainSubstring("Storage reported: channel <77>"),
		))
	})

	It("Should remove the data beside a channel directory that the open skips, and "+
		"print the directory", func() {
		Expect(os.Mkdir(filepath.Join(dir, "cesium", "77"), 0o700)).To(Succeed())
		Expect(MustSucceed(run("12"))).To(SatisfyAll(
			HavePrefix("Removed the data of channel 12.\n"),
			ContainSubstring("Storage reported: channel <77>"),
		))
	})

	It("Should print the reports of the open when it refuses a purge", func(
		ctx SpecContext,
	) {
		holdInDrop(ctx, dir, 12)
		Expect(os.Mkdir(filepath.Join(dir, "cesium", "77"), 0o700)).To(Succeed())
		out, err := run("12")
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel 12 has a delete in progress")),
		))
		Expect(out).To(ContainSubstring("Storage reported: channel <77>"))
	})

	It("Should remove the files of an index purged with its data channel", func(
		ctx SpecContext,
	) {
		l := MustSucceed(storage.OpenLayer(
			ctx,
			storage.LayerConfig{Dirname: dir, Version: "0.0.0"},
		))
		Expect(l.TS.CreateChannel(ctx, cesium.Channel{
			Key:      13,
			Index:    12,
			DataType: telem.Float64T,
		})).To(Succeed())
		write(ctx, l, 10*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{12, 13},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV(1.0, 2.0, 3.0),
			},
		))
		Expect(l.Close(ctx)).To(Succeed())
		Expect(MustSucceed(run("12", "13"))).
			To(Equal("Removed the data of channels 12 and 13.\n"))
		for _, key := range []string{"12", "13"} {
			Expect(filepath.Join(dir, "cesium", key)).ToNot(BeAnExistingFile())
		}
	})

	It("Should remove a channel whose torn domains the open drops, and print the "+
		"drop", func() {
		f := MustSucceed(os.OpenFile(
			filepath.Clean(filepath.Join(dir, "cesium", "12", "index.domain")),
			os.O_WRONLY,
			0,
		))
		// The zero pointer that a torn truncate leaves after the written one.
		MustSucceed(f.WriteAt(make([]byte, 26), 26))
		Expect(f.Close()).To(Succeed())
		Expect(MustSucceed(run("12"))).To(SatisfyAll(
			HavePrefix("Removed the data of channel 12.\n"),
			ContainSubstring("Storage reported: channel <12>: dropped 1 of 2 domain"),
		))
		Expect(filepath.Join(dir, "cesium", "12")).ToNot(BeAnExistingFile())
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

	It("Should not list the data of a Core whose metadata disk is missing", func(
		ctx SpecContext,
	) {
		dir := createKept(ctx)
		kv := filepath.Join(dir, "kv")
		Expect(os.RemoveAll(kv)).To(Succeed())
		// The mount point of a disk that is not mounted.
		Expect(os.Mkdir(kv, 0o700)).To(Succeed())
		Expect(runPurge(dir)).Error().
			To(MatchError(ContainSubstring("no data at %s: mount its disk", kv)))
		Expect(entries(kv)).To(BeEmpty())
	})

	It("Should refuse an argument that is not a channel key", func() {
		Expect(run("pump")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`"pump" is not a channel key`)),
		))
	})
})
