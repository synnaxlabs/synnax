//go:build zzprobe

package iterator_test

import (
	"fmt"
	"os"
	"slices"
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
		create("live_fast", 1_000_000, telem.Millisecond)
		create("live_slow", 10_000, 100*telem.Millisecond)
		calc := func(name, expression string) channel.Key {
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: name, Expression: "return " + expression,
			})).Key()
		}
		double := calc("live_double", "live_fast * 2")
		join := calc("live_join", "live_fast + live_slow")
		var many []channel.Key
		for i := range 20 {
			many = append(many, calc(
				fmt.Sprintf("live_many_%d", i), fmt.Sprintf("live_fast * %d", i+3),
			))
		}
		measure := func(name string, loops int, f func() int) {
			var took []time.Duration
			var given int
			for range loops {
				start := time.Now()
				given = f()
				took = append(took, time.Since(start))
			}
			slices.Sort(took)
			fmt.Fprintf(GinkgoWriter, "PROBE %-30s given=%-8d min=%-12v median=%v\n",
				name, given, took[0], took[len(took)/2])
		}
		count := func(iter *iterator.Iterator, keys []channel.Key) (n int) {
			for _, k := range keys {
				n += int(iter.Value().Get(k).Len())
			}
			return n
		}
		create("live_rare", 10, 100*telem.Second)
		pair := []channel.Key{double, calc("live_rare_double", "live_rare * 2")}
		sizes := []int{4_000_000}
		if os.Getenv("PROBE_DAY") != "" {
			sizes = append(sizes, 86_400_000)
		}
		latest := func(name string, loops int, n int64, keys []channel.Key) {
			measure(name, loops, func() int {
				iter := MustSucceed(svc.Open(ctx, iterator.Config{
					Keys: keys, Bounds: telem.TimeRangeMax, ChunkSize: n,
				}))
				iter.SeekLast()
				iter.Prev(iterator.AutoSpan)
				got := count(iter, keys)
				Expect(iter.Close()).To(Succeed())
				return got
			})
		}
		latest("1 kHz and 0.01 Hz, latest 1", 20, 1, pair)
		latest("1 kHz and 0.01 Hz, latest 1000", 20, 1000, pair)
		for _, size := range sizes {
			name := fmt.Sprintf("live_never_%d", size)
			create(name, size, telem.Millisecond)
			never := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       name + "_if",
				Expression: "if " + name + " < 0.0 { return " + name + " }",
			})).Key()
			latest(fmt.Sprintf("never true, %d", size), 1, 1, []channel.Key{never})
		}
		for _, c := range []struct {
			name string
			keys []channel.Key
		}{{"one", []channel.Key{double}}, {"join", []channel.Key{join}}, {"twenty", many}} {
			for _, n := range []int64{1, 1000} {
				cfg := iterator.Config{
					Keys: c.keys, Bounds: telem.TimeRangeMax, ChunkSize: n,
				}
				measure(fmt.Sprintf("%s latest %d", c.name, n), 200, func() int {
					iter := MustSucceed(svc.Open(ctx, cfg))
					Expect(iter.SeekLast()).To(BeTrue())
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					got := count(iter, c.keys)
					Expect(iter.Close()).To(Succeed())
					return got
				})
			}
		}
		for _, keys := range [][]channel.Key{{double}, {join}} {
			measure("whole read forward", 5, func() (got int) {
				iter := MustSucceed(svc.Open(ctx, iterator.Config{
					Keys: keys, Bounds: telem.TimeRangeMax, ChunkSize: 1000,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(iterator.AutoSpan) {
					got += count(iter, keys)
				}
				Expect(iter.Close()).To(Succeed())
				return got
			})
			measure("whole read back", 3, func() (got int) {
				iter := MustSucceed(svc.Open(ctx, iterator.Config{
					Keys: keys, Bounds: telem.TimeRangeMax, ChunkSize: 1000,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				for iter.Prev(iterator.AutoSpan) {
					got += count(iter, keys)
				}
				Expect(iter.Close()).To(Succeed())
				return got
			})
		}
	})
})
