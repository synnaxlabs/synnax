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
	"encoding/json"
	"fmt"
	"math/rand/v2"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The first start puts the segment records of all channels in parts. A part that is
// not packed, one with more than about 64 KB of records, names its clocks for all its
// channels together.
var _ = Describe("Check: the source of each kept time channel", func() {
	const step, groups = "v63_retire_indexes", 4
	DescribeTable("Should take the times of its own data channel",
		func(ctx SpecContext, domains int, packed bool) {
			var (
				kv           = vfs.NewCrashableMem()
				disk         = fs.NewMem()
				times, datas [groups]channel.Channel
				lg           log.Log
			)
			// stamps returns the times of group g. A later group has the newer ones.
			stamps := func(g int) []telem.TimeStamp {
				return lo.Times(domains, func(i int) telem.TimeStamp {
					return telem.TimeStamp(g*100_000+i+1) * telem.SecondTS
				})
			}
			first := testutil.NewNode(ctx, distribution.LayerConfig{
				Storage: DeferClose(storagetestutil.OpenLayer(
					GinkgoT().Context(), storage.LayerConfig{KVFS: kv},
				)).Layer,
			})
			old := MustSucceed(layer.Open(ctx, first))
			Expect(first.DB.WithTx(ctx, func(tx gorp.Tx) error {
				proj := project.Project{Name: "Upgraded"}
				if err := old.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				lg = defaults.Fill(log.Log{Name: "log", Project: &proj.Key})
				w := old.Channel.NewWriter(tx)
				for g := range groups {
					times[g] = channel.Channel{
						Name:     fmt.Sprintf("time_%d", g),
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
					if err := w.Create(ctx, &times[g]); err != nil {
						return err
					}
					datas[g] = channel.Channel{
						Name:       fmt.Sprintf("data_%d", g),
						DataType:   telem.Float32T,
						LocalIndex: times[g].LocalKey,
					}
					if err := w.Create(ctx, &datas[g]); err != nil {
						return err
					}
					lg.Channels = append(
						lg.Channels, log.ChannelEntry{Channel: times[g].Key()},
					)
				}
				return old.Log.NewWriter(tx).Create(ctx, &lg)
			})).To(Succeed())
			Expect(old.Close(ctx)).To(Succeed())
			record := []byte("gorp.migration.Composition")
			b, closer := MustSucceed2(first.Storage.KV.Get(record))
			var applied []string
			Expect(json.Unmarshal(b, &applied)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(applied).To(ContainElement(step))
			Expect(first.Storage.KV.Set(
				ctx, record, MustSucceed(json.Marshal(lo.Without(applied, step))),
			)).To(Succeed())
			// A Core before v0.63 records no identity of its Cesium database.
			Expect(first.Storage.KV.Delete(ctx, []byte("cesium.identity"))).
				To(Succeed())

			cesiumFS := MustSucceed(disk.Sub("cesium"))
			for g := range groups {
				at := stamps(g)
				for _, ch := range []channel.Channel{times[g], datas[g]} {
					Expect(oldlayout.Write(cesiumFS, oldDirectory(ch, at))).
						To(Succeed())
				}
			}
			store := DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(),
				storage.LayerConfig{TSFS: disk, KVFS: kv.CrashClone(vfs.CrashCloneCfg{
					UnsyncedDataPercent: 100,
					RNG:                 rand.New(rand.NewPCG(1, 2)),
				})},
			))
			Expect(store.TS.Identity().Converted).To(BeTrue())
			// The spec needs parts that name the channels as told by packed.
			own := func(k cesium.StoredKey) bool {
				return lo.SomeBy(times[:], func(t channel.Channel) bool {
					return uint32(t.Key()) == k.Key
				})
			}
			stored := lo.Filter(MustSucceed(store.TS.Keys()), func(
				k cesium.StoredKey, _ int,
			) bool {
				return own(k)
			})
			Expect(stored).To(HaveLen(groups))
			if packed {
				Expect(stored).To(HaveEach(HaveField("Users", HaveLen(1))))
			} else {
				Expect(stored).
					To(ContainElement(HaveField("Users", ContainElements(
						lo.Map(datas[:], func(d channel.Channel, _ int) uint32 {
							return uint32(d.Key())
						}),
					))))
			}

			n := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
			l := MustOpenContext(layer.Open(ctx, n))
			var got log.Log
			Expect(l.Log.NewRetrieve().
				Where(log.MatchKeys(lg.Key)).
				Entry(&got).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(got.Channels).To(HaveLen(groups))
			for g := range groups {
				var kept channel.Channel
				Expect(l.Channel.NewRetrieve().
					Where(channel.MatchPaths(times[g].Name)).
					Entry(&kept).
					Exec(ctx, n.DB)).To(Succeed())
				Expect(got.Channels[g].Channel).To(Equal(kept.Key()))
				Expect(calculationOf(ctx, n, l.Calculation, kept.Key()).Expression).
					To(Equal("return time.of(" + datas[g].Name + ")"))
				it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
					Keys: channel.Keys{kept.Key()}, Bounds: telem.TimeRangeMax,
				}))
				var read []telem.TimeStamp
				for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
					telem.TimeSpanMax,
				) {
					for _, s := range it.Value().Get(kept.Key()).Series {
						read = append(read, s.Unmarshal[telem.TimeStamp]()...)
					}
				}
				Expect(it.Close()).To(Succeed())
				Expect(read).To(Equal(stamps(g)), times[g].Name)
			}
		},
		Entry("in a packed part", 3, true),
		Entry("in a part that is not packed", 600, false),
	)
})

// oldDirectory returns the directory of ch in the layout of v0.62, with one domain of
// one sample at each of stamps.
func oldDirectory(ch channel.Channel, stamps []telem.TimeStamp) oldlayout.Key {
	data := telem.NewSeries(stamps).Data
	if !ch.IsIndex {
		data = telem.NewSeries(lo.Times(len(stamps), func(i int) float32 {
			return float32(i)
		})).Data
	}
	size := uint32(ch.DataType.Density())
	return oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     ch.Name,
			DataType: ch.DataType,
			Key:      uint32(ch.Key()),
			Index:    uint32(ch.Index()),
			IsIndex:  ch.IsIndex,
			Version:  3,
		},
		Counter: 1,
		Files:   map[uint16][]byte{1: data},
		Pointers: lo.Map(stamps, func(s telem.TimeStamp, i int) oldlayout.Pointer {
			return oldlayout.Pointer{
				TimeRange: telem.TimeRange{Start: s, End: s + 1},
				File:      1,
				Offset:    uint32(i) * size,
				Size:      size,
			}
		}),
	}
}
