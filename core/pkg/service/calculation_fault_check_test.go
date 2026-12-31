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
	"sync"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation fault checks", func() {
	It(
		"Should hand a failed read of the upgrade to the error handler of the layer",
		func(
			ctx SpecContext,
		) {
			faulty := fstestutil.WrapFaultyFS(xfs.NewMem())
			store := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname: "data",
				Version: "0.0.0",
				KVFS:    vfs.NewMem(),
				TSFS:    faulty,
			}))
			StartRun(store.Run)
			open := func(cfg service.LayerConfig) (testutil.Node, *service.Layer) {
				GinkgoHelper()
				n := testutil.OpenNode(
					GinkgoT().Context(),
					distribution.LayerConfig{Storage: store},
				)
				return n, MustSucceed(layer.Open(ctx, n, cfg))
			}
			stop := func(ctx SpecContext, n testutil.Node, l *service.Layer) {
				GinkgoHelper()
				Expect(l.Close(ctx)).To(Succeed())
				Expect(n.Close()).To(Succeed())
			}
			n, l := open(service.LayerConfig{})
			create := func(chs ...*channel.Channel) {
				GinkgoHelper()
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					for _, ch := range chs {
						if err := l.Channel.NewWriter(tx).Create(ctx, ch); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
			}
			start := 10 * telem.SecondTS
			// stored creates a channel that has an index and holds 3 samples.
			stored := func(name string) {
				GinkgoHelper()
				index := channel.Channel{
					Handle:     name + "_time",
					DataType: telem.TimestampT,
				}
				create(&index)
				data := channel.Channel{
					Handle:     name,
					DataType: telem.Float32T,
				}
				create(&data)
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					channeltestutil.StageIndexFacts(ctx, tx, index.Key(), data.Key())
					return nil
				})).To(Succeed())
				// A v0.62 Core stored the samples on the clock of their index.
				clock, key := uint32(index.Key()), uint32(data.Key())
				keys := []cesium.ChannelKey{clock, key}
				w := MustSucceed(store.TS.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Types: map[cesium.ChannelKey]telem.DataType{
						clock: telem.TimestampT,
						key:   telem.Float32T,
					},
					Clock: clock,
					Start: start,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(
						start, start.Add(telem.Second), start.Add(2*telem.Second),
					),
					telem.NewSeriesV[float32](1, 2, 3),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			stored("a")
			stored("b")
			// A v0.62 Core gave the output an index, a free virtual channel.
			index := channel.Channel{
				Handle:     "out_time",
				DataType: telem.Float32T,
				Virtual:  true,
				RawKey:   channel.FreeKey,
			}
			create(&index)
			c := calculation.Calculation{Expression: "return a + b"}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				outs, err := l.Calculation.NewWriter(tx).
					CreateOutput(ctx, &c, channel.Channel{Handle: "out"})
				if err != nil {
					return err
				}
				channeltestutil.StageIndexFacts(ctx, tx, index.Key(), outs[0].Key())
				index.DataType = telem.TimestampT
				return gorp.WrapWriter[channel.Key, *channel.Channel](tx).
					Set(ctx, &index)
			})).To(Succeed())
			stop(ctx, n, l)

			const step = "v63_retire_calculation_indexes"
			record := []byte("gorp.migration.Composition")
			b, closer := MustSucceed2(store.KV.Get(record))
			var applied []string
			Expect(json.Unmarshal(b, &applied)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(applied).To(ContainElement(step))
			Expect(store.KV.Set(
				ctx,
				record,
				MustSucceed(json.Marshal(lo.Without(applied, step))),
			)).To(Succeed())

			var (
				mu      sync.Mutex
				handled []error
			)
			faulty.SetOptions(fstestutil.WithFailReadAt())
			n, l = open(service.LayerConfig{ErrorHandler: func(err error) {
				mu.Lock()
				defer mu.Unlock()
				handled = append(handled, err)
			}})
			faulty.SetOptions()
			DeferCleanup(func(ctx SpecContext) { stop(ctx, n, l) })
			Expect(calculationOf(ctx, n, l.Calculation, c.Output).Primary).To(BeNil())
			mu.Lock()
			defer mu.Unlock()
			Expect(handled).To(ConsistOf(
				SatisfyAll(
					MatchError(fstestutil.ErrFault),
					MatchError(ContainSubstring("channel a ")),
				),
				SatisfyAll(
					MatchError(fstestutil.ErrFault),
					MatchError(ContainSubstring("channel b ")),
				),
			))
		},
	)
})
