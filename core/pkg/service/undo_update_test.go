// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Undo of the update of a v0.62 store", func() {
	const from, to = "0.62.1", "0.63.0"
	var (
		dir string
		// daqTime times ai0 at 1 to 3 s.
		daqTime, ai0 channelv1.Channel
	)
	// core is a start of a Core on dir.
	type core struct {
		testutil.Node
		stop func()
	}
	start := func(ctx SpecContext, version string) core {
		GinkgoHelper()
		life := context.WithoutCancel(ctx)
		clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
			ErrorHandler: func(err error) { panic(err) },
		}))
		st := MustSucceed(storage.OpenLayer(life, storage.LayerConfig{
			Dirname:     dir,
			Version:     version,
			LogFileSize: storagetestutil.LogFileSize,
			ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
				keys, err := clocks.Take(ctx, n)
				return keys.Uint32(), err
			},
		}))
		stopStorage := StartRun(st.Run)
		n := testutil.OpenNode(life, distribution.LayerConfig{Storage: st})
		clocks.Bind(n.Channel)
		return core{Node: n, stop: func() {
			GinkgoHelper()
			Expect(n.Close()).To(Succeed())
			stopStorage()
			Expect(st.Close(life)).To(Succeed())
		}}
	}
	// upgraded calls f on a start of the new version, and commits its update.
	upgraded := func(ctx SpecContext, f func(n testutil.Node, l *service.Layer)) {
		GinkgoHelper()
		c := start(ctx, to)
		l := MustSucceed(layer.Open(ctx, c.Node))
		if u := c.Storage.Update; u != nil {
			Expect(u.Commit()).To(Succeed())
		}
		f(c.Node, l)
		Expect(l.Close(ctx)).To(Succeed())
		c.stop()
	}
	// files returns the bytes of each time-series file by its path.
	files := func() map[string]string {
		GinkgoHelper()
		out := make(map[string]string)
		root := os.DirFS(filepath.Join(dir, "cesium"))
		Expect(fs.WalkDir(root, ".", func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			b, err := fs.ReadFile(root, p)
			out[p] = string(b)
			return err
		})).To(Succeed())
		return out
	}
	// read returns the samples of the channel at name and their times.
	read := func(
		ctx SpecContext,
		n testutil.Node,
		l *service.Layer,
		name string,
	) (samples []float32, times []telem.TimeStamp) {
		GinkgoHelper()
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().Where(channel.MatchPaths(name)).Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys: channel.Keys{ch.Key()}, Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(it.Close()).To(Succeed()) }()
		for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
			telem.TimeSpanMax,
		) {
			fr := it.Value()
			frTimes := fr.Times()
			for i, key := range fr.RawKeys() {
				if key == ch.Key() {
					samples = append(samples, fr.RawSeriesAt(i).Unmarshal[float32]()...)
					times = append(times, frTimes[i].Unmarshal[telem.TimeStamp]()...)
				}
			}
		}
		return samples, times
	}
	BeforeEach(func(ctx SpecContext) {
		root := MustSucceed(os.MkdirTemp("", "synnax-undo"))
		DeferCleanup(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
		dir = filepath.Join(root, "data")
		c := start(ctx, from)
		if u := c.Storage.Update; u != nil {
			Expect(u.Commit()).To(Succeed())
		}
		storeV062(ctx, c.Node, []string{"trig"}, func([]channelv1.Channel) {})
		daqTime, ai0 = storeV062Clock(ctx, c.Node)
		// A v0.62 Core stores no identity of its time-series files, and only files of
		// the old layout.
		Expect(c.Storage.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
		c.stop()
		ts := filepath.Join(dir, "cesium")
		Expect(os.RemoveAll(ts)).To(Succeed())
		Expect(os.Mkdir(ts, 0o700)).To(Succeed())
		writeV062Data(MustSucceed(xfs.Default.Sub(ts)), daqTime, ai0)
	})

	It(
		"Should put back the records and samples, and move the samples of a channel made "+
			"after the update aside",
		func(ctx SpecContext) {
			oldRecords, oldFiles := kvRecords(filepath.Join(dir, "kv"), nil), files()
			expectOld := func(n testutil.Node, l *service.Layer) {
				GinkgoHelper()
				samples, times := read(ctx, n, l, "ai_0")
				Expect(samples).To(Equal([]float32{10, 20, 30}))
				Expect(times).To(Equal([]telem.TimeStamp{
					telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
				}))
			}
			made := []channel.Channel{
				{Handle: "alone", DataType: telem.Float32T},
				{Handle: "shared_0", DataType: telem.Float32T},
				{Handle: "shared_1", DataType: telem.Float32T},
			}
			written := [][]float32{{1.25, 2.25}, {3.25, 4.25}, {5.25, 6.25}}
			upgraded(ctx, func(n testutil.Node, l *service.Layer) {
				expectOld(n, l)
				keys := make(channel.Keys, len(made))
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					for i := range made {
						if err := l.Channel.NewWriter(tx).
							Create(ctx, &made[i]); err != nil {
							return err
						}
						keys[i] = made[i].Key()
					}
					return nil
				})).To(Succeed())
				w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					TimeGroups:     []channel.Keys{{keys[0]}, {keys[1], keys[2]}},
					ControlSubject: control.Subject{Name: "after"},
				}))
				clocks := w.Clocks()
				Expect(clocks[keys[0]]).ToNot(Equal(clocks[keys[1]]))
				Expect(clocks[keys[1]]).To(Equal(clocks[keys[2]]))
				Expect(w.Write(frame.NewMulti(
					append(slices.Clone(keys), clocks[keys[0]], clocks[keys[1]]),
					[]telem.Series{
						telem.NewSeries(written[0]),
						telem.NewSeries(written[1]),
						telem.NewSeries(written[2]),
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesSecondsTSV(20, 21),
					},
				))).To(BeTrue())
				_, ok := MustSucceed2(w.Commit())
				Expect(ok).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			})
			upgraded(ctx, func(n testutil.Node, l *service.Layer) {
				Expect(n.Storage.Update).To(BeNil())
				expectOld(n, l)
				for i, ch := range made {
					samples, times := read(ctx, n, l, ch.Handle)
					Expect(samples).To(Equal(written[i]))
					at := telem.TimeStamp(10)
					if i > 0 {
						at = 20
					}
					Expect(times).To(Equal([]telem.TimeStamp{
						at * telem.SecondTS, (at + 1) * telem.SecondTS,
					}))
				}
			})

			backups := MustSucceed(
				storage.NewBackups(storage.BackupsConfig{Dirname: dir}),
			)
			// This makes the command tell of the loss, and ask before it undoes.
			Expect(backups.LosesTelemetry(MustSucceed(backups.NextUndo()))).To(BeTrue())
			res := MustSucceed(backups.Undo())
			Expect(res.Backup.Version).To(Equal(from))
			Expect(kvRecords(filepath.Join(dir, "kv"), nil)).To(Equal(oldRecords))
			after := files()
			for name, data := range oldFiles {
				Expect(after).To(HaveKeyWithValue(name, data))
			}
			aside := MustSucceed(
				filepath.Rel(filepath.Join(dir, "cesium"), res.OrphanedDir),
			)
			// The undo leaves this file empty, and v0.62 skips it.
			Expect(after).To(HaveKeyWithValue("delete-intents", ""))
			delete(after, "delete-intents")
			for name := range after {
				if _, ok := oldFiles[name]; !ok {
					Expect(name).To(HaveSuffix(".undone"))
				}
			}
			for i, ch := range made {
				held := lo.PickBy(after, func(name, data string) bool {
					return strings.HasPrefix(
						filepath.ToSlash(name),
						fmt.Sprintf(
							"%s/%d/",
							filepath.ToSlash(aside),
							uint32(ch.Key()),
						),
					) && strings.Contains(data, string(telem.NewSeries(written[i]).Data))
				})
				Expect(held).ToNot(BeEmpty(), "the samples of %s", ch.Handle)
			}

			upgraded(ctx, func(n testutil.Node, l *service.Layer) {
				expectOld(n, l)
				for _, ch := range made {
					Expect(l.Channel.NewRetrieve().Where(channel.MatchPaths(ch.Handle)).
						Exists(ctx, n.DB)).To(BeFalse())
				}
			})
		},
		SpecTimeout(time.Minute),
	)
})

// storeV062Clock stores, as a v0.62 Core on n does, the index daq_time and the channel
// ai_0 that it times, and returns both.
func storeV062Clock(
	ctx context.Context,
	n testutil.Node,
) (daqTime, ai0 channelv1.Channel) {
	GinkgoHelper()
	clockKey, dataKey := hostKeyV062(n, 1), hostKeyV062(n, 2)
	daqTime = channelv1.Channel{
		Name: "daq_time", Leaseholder: clockKey.Lease(),
		LocalKey: clockKey.LocalKey(), LocalIndex: clockKey.LocalKey(),
		DataType: telem.TimestampT, IsIndex: true,
	}
	ai0 = channelv1.Channel{
		Name: "ai_0", Leaseholder: dataKey.Lease(),
		LocalKey: dataKey.LocalKey(), LocalIndex: clockKey.LocalKey(),
		DataType: telem.Float32T,
	}
	Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
		Set(ctx, &daqTime, &ai0)).To(Succeed())
	return daqTime, ai0
}

// writeV062Data writes daqTime and ai0 at 1 to 3 s to ts, in the file layout of a v0.62
// Core.
func writeV062Data(ts xfs.FS, daqTime, ai0 channelv1.Channel) {
	GinkgoHelper()
	oldKey := func(ch channelv1.Channel, data []byte) oldlayout.Key {
		return oldlayout.Key{
			Channel: oldlayout.Channel{
				Name: ch.Name, DataType: ch.DataType, IsIndex: ch.IsIndex,
				Key: uint32(ch.Key()), Index: uint32(daqTime.Key()), Version: 3,
			},
			Counter: 1,
			Files:   map[uint16][]byte{1: data},
			Pointers: []oldlayout.Pointer{{
				TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
				File:      1,
				Size:      uint32(len(data)),
			}},
		}
	}
	Expect(oldlayout.Write(
		ts,
		oldKey(daqTime, telem.NewSeriesSecondsTSV(1, 2, 3).Data),
		oldKey(ai0, telem.NewSeriesV[float32](10, 20, 30).Data),
	)).To(Succeed())
}

// kvRecords returns each pair of the key-value store at dir on fs, or on the OS when fs
// is nil. No Core may have the store open.
func kvRecords(dir string, fs vfs.FS) map[string]string {
	GinkgoHelper()
	db := MustSucceed(pebble.Open(dir, &pebble.Options{
		FS: fs, Logger: NewNoopLogger(),
	}))
	defer func() { Expect(db.Close()).To(Succeed()) }()
	it := MustSucceed(db.NewIter(nil))
	defer func() { Expect(it.Close()).To(Succeed()) }()
	out := make(map[string]string)
	for ok := it.First(); ok; ok = it.Next() {
		out[string(it.Key())] = string(it.Value())
	}
	Expect(it.Error()).To(Succeed())
	return out
}
