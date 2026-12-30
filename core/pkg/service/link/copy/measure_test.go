// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func load() string { return string(lo.Must(os.ReadFile("/proc/loadavg"))) }

var _ = Describe("Measure", func() {
	DescribeTable("The live gap", func(ctx SpecContext, trip time.Duration) {
		here := serveSender(ctx, "Core A")
		here.followInterval = 5 * telem.Second
		here.saveInterval = 10 * telem.Second
		here.reopen(ctx)
		other := testutil.ServeFar(ctx, "Core B", trip)
		line := here.LinkTo(ctx, other, "Core B")
		keys := here.channels(ctx, nil, lo.Times(1000, func(i int) string {
			return fmt.Sprintf("p_%04d", i)
		})...)
		w := MustSucceed(here.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys: keys, TimeGroups: []channel.Keys{keys},
			ControlSubject: control.Subject{Name: "Recorder"},
		}))
		clock := w.Clocks()[keys[0]]
		stopped, ended := make(chan struct{}), make(chan struct{})
		var written atomic.Int64
		go func() {
			defer GinkgoRecover()
			defer close(ended)
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for i := int64(0); ; i++ {
				written.Store(i)
				select {
				case <-stopped:
					return
				case <-ticker.C:
				}
				fr := framer.Frame{}.Append(clock, telem.NewSeriesV(telem.Now()))
				for _, key := range keys {
					fr = fr.Append(key, telem.NewSeriesV(i))
				}
				MustSucceed(w.Write(fr))
			}
		}()
		DeferCleanup(func() {
			close(stopped)
			Eventually(ended).WithTimeout(10 * time.Second).Should(BeClosed())
			Expect(w.Close()).To(Succeed())
		})
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", wholeCore(line))))
		Eventually(here.copyOf).WithArguments(ctx, other, keys[999]).
			WithTimeout(time.Minute).ShouldNot(BeZero())
		held := MustSucceed(here.copyOf(ctx, other, keys[999]))
		s := MustSucceed(other.Framer.NewStreamer(ctx, framer.StreamerConfig{
			Keys: channel.Keys{held.Key()}, SendOpenAck: true,
		}))
		sCtx, cancel := signal.WithCancel(context.WithoutCancel(ctx))
		in, out := confluencetestutil.Attach(s, 1000)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		var (
			mu       sync.Mutex
			arrivals []time.Time
			heard    = make(chan struct{})
		)
		go func() {
			defer close(heard)
			for range out.Outlet() {
				mu.Lock()
				arrivals = append(arrivals, time.Now())
				mu.Unlock()
			}
		}()
		DeferCleanup(func() {
			in.Close()
			Eventually(heard).WithTimeout(10 * time.Second).Should(BeClosed())
			cancel()
		})
		longest := func(from time.Time) time.Duration {
			mu.Lock()
			defer mu.Unlock()
			last, gap := from, time.Duration(0)
			for _, at := range arrivals {
				if at.Before(from) {
					last = at
					continue
				}
				gap, last = max(gap, at.Sub(last)), at
			}
			return max(gap, time.Since(last)).Round(time.Millisecond)
		}
		time.Sleep(20 * time.Second)
		look := func(what string, change func(i int)) {
			gaps := make([]time.Duration, 0, 5)
			for i := range 5 {
				fmt.Printf(
					"MEASURE step %s change %d\n",
					time.Now().Format("05.000"),
					i,
				)
				from := time.Now()
				change(i)
				time.Sleep(6 * time.Second)
				gaps = append(gaps, longest(from))
			}
			sorted := slices.Sorted(slices.Values(gaps))
			fmt.Printf("MEASURE gap trip=%s %s median=%s max=%s all=%v load=%s\n",
				trip, what, sorted[2], sorted[4], gaps, load())
		}
		first := written.Load()
		look("new", func(i int) { here.channels(ctx, nil, fmt.Sprintf("n_%d", i)) })
		last := written.Load()
		Eventually(func(g Gomega) {
			got := set.New(other.Stored(ctx, held.Key())...)
			lost := lo.Reject(lo.RangeFrom(first, int(last-first)),
				func(v int64, _ int) bool { return got.Contains(v) })
			fmt.Printf(
				"MEASURE values trip=%s of %d lost=%d\n",
				trip,
				last-first,
				len(lost),
			)
			g.Expect(lost).To(BeEmpty())
		}).WithTimeout(30 * time.Second).WithPolling(time.Second).Should(Succeed())
		Eventually(func(g Gomega) {
			var copies []channel.Channel
			g.Expect(other.Channel.NewRetrieve().
				Where(channel.MatchOriginCore(here.ClusterKey)).
				Entries(&copies).
				Exec(ctx, other.DB)).To(Succeed())
			g.Expect(copies).To(HaveLen(1005))
		}).WithTimeout(time.Minute).Should(Succeed())
	},
		Entry("at 1 ms", time.Millisecond),
		Entry("at 100 ms", 100*time.Millisecond),
	)

	DescribeTable("The time of one look", func(ctx SpecContext, n int) {
		here := serveSender(ctx, "Core A")
		tanks := newFolder(ctx, here.Core, "Tanks", nil)
		for part := range slices.Chunk(lo.Range(n), 5000) {
			here.channels(ctx, &tanks, lo.Map(part, func(i, _ int) string {
				return fmt.Sprintf("p_%06d", i)
			})...)
		}
		write := func() time.Duration {
			from := time.Now()
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Status.NewWriter(tx).SetMany(ctx, &[]status.Status[any]{{
					Key: "measure", Variant: status.VariantInfo, Time: telem.Now(),
				}})
			})).To(Succeed())
			return time.Since(from)
		}
		cfg := wholeCore(here.LinkDown(ctx, "Core C"))
		var looks, alone, beside []time.Duration
		for range 10 {
			alone = append(alone, write())
		}
		for range 10 {
			from, done := time.Now(), make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				Expect(here.factory.Look(ctx, cfg)).To(BeNumerically(">=", n))
				looks = append(looks, time.Since(from))
			}()
			longest := time.Duration(0)
			for open := true; open; {
				longest = max(longest, write())
				select {
				case <-done:
					open = false
				default:
				}
			}
			beside = append(beside, longest)
		}
		for _, all := range [][]time.Duration{looks, alone, beside} {
			slices.Sort(all)
		}
		fmt.Printf("MEASURE look n=%d median=%s max=%s; longest commit alone "+
			"median=%s max=%s, beside a look median=%s max=%s load=%s",
			n, looks[5], looks[9], alone[5], alone[9], beside[5], beside[9], load())
	},
		Entry("10,000", 10_000),
		Entry("100,000", 100_000),
	)
})
