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
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// sourceStore is a store of v0.62 with time channels that a log shows.
type sourceStore struct {
	disk         *fs.MemFS
	kv           *vfs.MemFS
	times, datas []channel.Channel
	log          log.Key
}

// writeSourceStore writes a store with a time channel and a data channel for each of
// stamps. When moved is true, the record of the first data channel names the second
// time channel, and its samples name the first one.
func writeSourceStore(
	ctx context.Context,
	moved bool,
	stamps ...[]telem.TimeStamp,
) sourceStore {
	GinkgoHelper()
	s := sourceStore{
		disk:  fs.NewMem(),
		kv:    vfs.NewCrashableMem(),
		times: make([]channel.Channel, len(stamps)),
		datas: make([]channel.Channel, len(stamps)),
	}
	first := testutil.NewNode(ctx, distribution.LayerConfig{
		Storage: DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(), storage.LayerConfig{KVFS: s.kv},
		)).Layer,
	})
	old := MustSucceed(layer.Open(ctx, first))
	Expect(first.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return errors.Join(
			s.createChannels(ctx, old, tx, moved),
			s.createLog(ctx, old, tx),
		)
	})).To(Succeed())
	Expect(old.Close(ctx)).To(Succeed())
	forgetRetirement(ctx, first.Storage)
	cesiumFS := MustSucceed(s.disk.Sub("cesium"))
	for g, at := range stamps {
		Expect(oldlayout.Write(
			cesiumFS,
			oldDirectory(s.times[g], s.times[g].Key(), at),
			oldDirectory(s.datas[g], s.times[g].Key(), at),
		)).To(Succeed())
	}
	return s
}

// createChannels creates the channels of s, with moved as writeSourceStore takes it.
func (s *sourceStore) createChannels(
	ctx context.Context,
	old *service.Layer,
	tx gorp.Tx,
	moved bool,
) error {
	w := old.Channel.NewWriter(tx)
	for g := range s.times {
		s.times[g] = channel.Channel{
			Handle:     fmt.Sprintf("time_%d", g),
			DataType: telem.TimestampT,
		}
		if err := w.Create(ctx, &s.times[g]); err != nil {
			return err
		}
	}
	for g := range s.datas {
		index := s.times[g].Key()
		if moved && g == 0 {
			index = s.times[1].Key()
		}
		s.datas[g] = channel.Channel{
			Handle:     fmt.Sprintf("data_%d", g),
			DataType: telem.Float32T,
		}
		if err := w.Create(ctx, &s.datas[g]); err != nil {
			return err
		}
		channeltestutil.StageIndexFacts(ctx, tx, s.times[g].Key())
		channeltestutil.StageIndexFacts(ctx, tx, index, s.datas[g].Key())
	}
	return nil
}

// createLog creates the log of s, which shows each of its time channels.
func (s *sourceStore) createLog(
	ctx context.Context,
	old *service.Layer,
	tx gorp.Tx,
) error {
	proj := project.Project{Name: "Upgraded"}
	if err := old.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
		return err
	}
	lg := defaults.Fill(log.Log{
		Name:    "log",
		Project: &proj.Key,
		Channels: lo.Map(s.times, func(ch channel.Channel, _ int) log.ChannelEntry {
			return log.ChannelEntry{Channel: ch.Key()}
		}),
	})
	if err := old.Log.NewWriter(tx).Create(ctx, &lg); err != nil {
		return err
	}
	s.log = lg.Key
	return nil
}

// forgetRetirement makes l the storage of a Core before v0.63: one that did not retire
// its indexes, and that records no identity of its Cesium database.
func forgetRetirement(ctx context.Context, l *storage.Layer) {
	GinkgoHelper()
	const step = "v63_retire_indexes"
	record := []byte("gorp.migration.Composition")
	b, closer := MustSucceed2(l.KV.Get(record))
	var applied []string
	Expect(json.Unmarshal(b, &applied)).To(Succeed())
	Expect(closer.Close()).To(Succeed())
	Expect(applied).To(ContainElement(step))
	Expect(l.KV.Set(
		ctx, record, MustSucceed(json.Marshal(lo.Without(applied, step))),
	)).To(Succeed())
	Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
}

// open starts a Core of this version on s, and returns its service layer and node.
func (s *sourceStore) open(ctx context.Context) (*service.Layer, testutil.Node) {
	GinkgoHelper()
	store := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{TSFS: s.disk, KVFS: s.kv.CrashClone(vfs.CrashCloneCfg{
			UnsyncedDataPercent: 100,
			RNG:                 rand.New(rand.NewPCG(1, 2)),
		})},
	))
	Expect(store.TS.Identity().Converted).To(BeTrue())
	n := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	return MustOpenContext(layer.Open(ctx, n)), n
}

// longestPart returns the size of the longest part of s.
func (s *sourceStore) longestPart() int64 {
	GinkgoHelper()
	var longest int64
	for _, f := range MustSucceed(MustSucceed(s.disk.Sub("cesium")).List("")) {
		if strings.HasSuffix(f.Name(), ".part") {
			longest = max(longest, f.Size())
		}
	}
	return longest
}

// readFrames calls f with each frame of a read of all samples of the channel with key.
func readFrames(
	ctx context.Context,
	l *service.Layer,
	key channel.Key,
	f func(fr framer.Frame),
) {
	GinkgoHelper()
	it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: channel.Keys{key}, Bounds: telem.TimeRangeMax,
	}))
	for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
		telem.TimeSpanMax,
	) {
		f(it.Value())
	}
	Expect(it.Close()).To(Succeed())
}

// readTimes returns the samples of a channel of timestamps.
func readTimes(
	ctx context.Context,
	l *service.Layer,
	key channel.Key,
) (read []telem.TimeStamp) {
	GinkgoHelper()
	readFrames(ctx, l, key, func(fr framer.Frame) {
		for _, s := range fr.Get(key).Series {
			read = append(read, s.Unmarshal[telem.TimeStamp]()...)
		}
	})
	return read
}

// timesOf returns the times of the samples of a channel.
func timesOf(
	ctx context.Context,
	l *service.Layer,
	key channel.Key,
) (times []telem.TimeStamp) {
	GinkgoHelper()
	readFrames(ctx, l, key, func(fr framer.Frame) {
		for i, s := range fr.Times() {
			// The frame can hold the time series beside the data.
			if fr.RawKeyAt(i) == key {
				times = append(times, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
	})
	return times
}

// The first start puts the segment records of all channels in parts. A part that is
// not packed, one with more than 64 KiB of records, names its clocks for all its
// channels together.
var _ = Describe("Check: the source of each kept time channel", func() {
	// stampsOf returns count times of group g. A later group has the newer ones.
	stampsOf := func(g, count int) []telem.TimeStamp {
		return lo.Times(count, func(i int) telem.TimeStamp {
			return telem.TimeStamp(g*100_000+i+1) * telem.SecondTS
		})
	}
	// at returns the channel at path.
	at := func(
		ctx SpecContext,
		l *service.Layer,
		n testutil.Node,
		path string,
	) (ch channel.Channel) {
		GinkgoHelper()
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(path)).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		return ch
	}

	DescribeTable("Should take the times of its own data channel",
		func(ctx SpecContext, count int, size string) {
			const longestPacked = 4096 + 65_536 + 4
			stamps := lo.Times(4, func(g int) []telem.TimeStamp {
				return stampsOf(g, count)
			})
			s := writeSourceStore(ctx, false, stamps...)
			l, n := s.open(ctx)
			longest := s.longestPart()
			Expect(longest).To(BeNumerically(">", 4096))
			Expect(longest).To(BeNumerically(size, longestPacked))
			var got log.Log
			Expect(l.Log.NewRetrieve().
				Where(log.MatchKeys(s.log)).
				Entry(&got).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(got.Channels).To(HaveLen(len(stamps)))
			for g := range stamps {
				kept := at(ctx, l, n, s.times[g].Handle).Key()
				Expect(got.Channels[g].Channel).To(Equal(kept))
				Expect(calculationOf(ctx, n, l.Calculation, kept).Expression).
					To(Equal("return time.of(" + s.datas[g].Handle + ")"))
				Expect(readTimes(ctx, l, kept)).To(Equal(stamps[g]), s.times[g].Handle)
			}
		},
		Entry("in a packed part", 3, "<="),
		Entry("in a part that is not packed", 600, ">"),
	)

	It("Should stay with its samples when its data channel has moved away", func(
		ctx SpecContext,
	) {
		stamps := [][]telem.TimeStamp{stampsOf(0, 3), stampsOf(1, 3)}
		s := writeSourceStore(ctx, true, stamps...)
		l, n := s.open(ctx)
		stays := at(ctx, l, n, s.times[0].Handle)
		Expect(stays.Key()).To(Equal(s.times[0].Key()))
		Expect(readTimes(ctx, l, stays.Key())).To(Equal(stamps[0]))
		kept := at(ctx, l, n, s.times[1].Handle).Key()
		Expect(calculationOf(ctx, n, l.Calculation, kept).Expression).
			To(Equal("return time.of(data_1)"))
		Expect(readTimes(ctx, l, kept)).To(Equal(stamps[1]))
		Expect(timesOf(ctx, l, s.datas[0].Key())).To(Equal(stamps[0]))
	})
})

// oldDirectory returns the directory of ch in the layout of v0.62, with one domain of
// one sample at each of stamps, which index times.
func oldDirectory(
	ch channel.Channel,
	index channel.Key,
	stamps []telem.TimeStamp,
) oldlayout.Key {
	data := telem.NewSeries(stamps).Data
	isIndex := ch.Key() == index
	if !isIndex {
		data = telem.NewSeries(lo.Times(len(stamps), func(i int) float32 {
			return float32(i)
		})).Data
	}
	size := uint32(ch.DataType.Density())
	key := oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     ch.Handle,
			DataType: ch.DataType,
			Key:      uint32(ch.Key()),
			Index:    uint32(index),
			IsIndex:  isIndex,
			Version:  3,
		},
		Pointers: lo.Map(stamps, func(s telem.TimeStamp, i int) oldlayout.Pointer {
			return oldlayout.Pointer{
				Start:  s,
				End:    s + 1,
				File:   1,
				Offset: uint32(i) * size,
				Size:   size,
			}
		}),
	}
	// A channel that no writer opened has no data file, and its counter is empty.
	if len(stamps) > 0 {
		key.Counter, key.Files = 1, map[uint16][]byte{1: data}
	}
	return key
}
