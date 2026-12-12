// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Clock step sync", func() {
	It("Should not sync a clock's writer at a handoff while an earlier commit waits "+
		"for a sync", func(ctx SpecContext) {
		tsFS := xfs.NewMem()
		st := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			InMemory:          new(true),
			TSFS:              tsFS,
			PointerLogEnabled: new(true),
			Random:            rand.NewPCG(1, 2),
		}))
		DeferCleanup(func(ctx SpecContext) { Expect(st.Close(ctx)).To(Succeed()) })
		DeferCleanup(StartRun(st.Run))
		host := testutil.NewNode(ctx, distribution.LayerConfig{
			Storage:         st,
			Instrumentation: alamos.Instrumentation{},
		})
		idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:     "step_time",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))[0]
		data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:       "step_data",
			DataType:   telem.Int64T,
			LocalIndex: idx.LocalKey,
		}}))[0]
		keys := channel.Keys{idx.Key(), data.Key()}
		open := func(
			key string,
			authority control.Authority,
			lazy bool,
		) *writer.Writer {
			GinkgoHelper()
			cfg := writer.Config{
				ControlSubject:   control.Subject{Key: key, Name: key},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      []control.Authority{authority},
				EnableAutoCommit: new(lazy),
				Sync:             new(true),
			}
			if lazy {
				cfg.AutoIndexPersistInterval = telem.Hour
			}
			return MustSucceed(host.Framer.OpenWriter(ctx, cfg))
		}
		write := func(w *writer.Writer, at ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(at...),
				telem.NewSeries(make([]int64, len(at))),
			}))).To(BeTrue())
		}
		stored := func() []int64 {
			GinkgoHelper()
			image := xfs.NewMem()
			Expect(xfs.CopyDir(tsFS, image, "")).To(Succeed())
			db := MustSucceed(cesium.Open(
				ctx,
				"cesium",
				cesium.WithFS(image),
				cesium.WithPointerLog(),
			))
			stop := StartRun(db.Run)
			fr := MustSucceed(db.Read(
				ctx,
				telem.TimeRangeMax,
				cesium.ChannelKey(idx.Key()),
				cesium.ChannelKey(data.Key()),
			))
			stop()
			Expect(db.Close()).To(Succeed())
			return []int64{
				fr.Get(cesium.ChannelKey(idx.Key())).Len(),
				fr.Get(cesium.ChannelKey(data.Key())).Len(),
			}
		}
		// The first holder commits each write and syncs at most once an hour, so its
		// commit waits in memory for the next sync of the writer. The handoff at the
		// first write of taker commits the samples of holder, and makes none of them
		// durable.
		early := open("early", 50, true)
		write(early, 10, 11)
		holder := open("holder", 100, false)
		write(holder, 12, 13)
		taker := open("taker", 200, false)
		Expect(stored()).To(Equal([]int64{0, 0}))
		write(taker, 14)
		Expect(stored()).To(Equal([]int64{0, 0}))
		Expect(taker.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
		Expect(early.Close()).To(Succeed())
	})
})
