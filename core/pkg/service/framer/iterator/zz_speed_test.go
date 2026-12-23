// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build zzprobe

package iterator_test

import (
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ZZ live probe", func() {
	It("measures", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(), storage.LayerConfig{TSFS: fs.NewMem()},
		))
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		svc, channelSvc, calcSvc := openServices(ctx, node)
		creator := calctestutil.Creator{
			DB: node.DB, Channel: channelSvc, Calculation: calcSvc,
		}
		create := func(name string, total int, step telem.TimeSpan) {
			index := &channel.Channel{
				Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, index)
			})).To(Succeed())
			data := &channel.Channel{
				Name: name, DataType: telem.Float32T, LocalIndex: index.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, data)
			})).To(Succeed())
			keys := []channel.Key{index.Key(), data.Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start: telem.SecondTS, Keys: keys,
				EnableAutoCommit: new(true), ControlSubject: testSubject,
			}))
			const block = 10_000
			for from := 0; from < total; from += block {
				n := min(block, total-from)
				stamps := make([]telem.TimeStamp, n)
				values := make([]float32, n)
				for i := range n {
					stamps[i] = telem.SecondTS.Add(telem.TimeSpan(from+i) * step)
					values[i] = float32(from + i)
				}
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries(stamps), telem.NewSeries(values),
				}))).To(BeTrue())
			}
			Expect(w.Close()).To(Succeed())
		}
		count := 1_000_000
		if os.Getenv("PROBE_TEN") != "" {
			count = 10_000_000
		}
		loops := 5
		if n := os.Getenv("PROBE_LOOPS"); n != "" {
			loops = MustSucceed(strconv.Atoi(n))
		}
		create("live_fast", count, telem.Millisecond)
		create("live_slow", count/100, 100*telem.Millisecond)
		create("live_mid", count/10, 10*telem.Millisecond)
		create("live_near", count/2, 2*telem.Millisecond)
		calc := func(name, expression string) channel.Key {
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: name, Expression: "return " + expression,
			})).Key()
		}
		read := func(key channel.Key, chunk int64) (got, pages, series int) {
			iter := MustSucceed(svc.Open(ctx, iterator.Config{
				Keys: []channel.Key{key}, Bounds: telem.TimeRangeMax, ChunkSize: chunk,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			for iter.Next(iterator.AutoSpan) {
				s := iter.Value().Get(key)
				got += int(s.Len())
				series += len(s.Series)
				pages++
			}
			Expect(iter.Close()).To(Succeed())
			return got, pages, series
		}
		for _, c := range []struct{ name, expression string }{
			{"one", "live_fast * 2"},
			{"two", "live_fast + live_slow"},
			{"ten to one", "live_fast + live_mid"},
			{"two to one", "live_fast + live_near"},
		} {
			key := calc("live_"+c.name, c.expression)
			if only := os.Getenv("PROBE_ONLY"); only != "" && only != c.name {
				continue
			}
			for _, chunk := range []int64{1000, 100_000} {
				if os.Getenv("PROBE_ONLY") != "" && chunk != 1000 {
					continue
				}
				read(key, chunk)
				var took []time.Duration
				var got, pages, series int
				if p := os.Getenv("PROBE_CPU"); p != "" {
					f := MustSucceed(os.Create(p))
					Expect(pprof.StartCPUProfile(f)).To(Succeed())
					defer pprof.StopCPUProfile()
				}
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				for range loops {
					start := time.Now()
					got, pages, series = read(key, chunk)
					took = append(took, time.Since(start))
				}
				runtime.ReadMemStats(&after)
				slices.Sort(took)
				fmt.Fprintf(
					GinkgoWriter,
					"SPEED %s clock n=%d page=%d given=%d pages=%d series=%d "+
						"min=%.1fms median=%.1fms ns=%.1f alloc=%.1fMB objects=%d\n",
					c.name, count, chunk, got, pages, series,
					float64(took[0])/1e6, float64(took[len(took)/2])/1e6,
					float64(took[len(took)/2])/float64(count),
					float64(after.TotalAlloc-before.TotalAlloc)/float64(loops)/1e6,
					(after.Mallocs-before.Mallocs)/uint64(loops),
				)
			}
		}
	})
})
