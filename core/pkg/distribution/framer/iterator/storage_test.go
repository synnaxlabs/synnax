// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// sendFailContext cancels once for the first send that finds full true, and cancels
// nothing before or after that send. failed closes when the next send starts.
type sendFailContext struct {
	context.Context
	full     func() bool
	canceled atomic.Bool
	failed   chan struct{}
	report   sync.Once
}

// sendFailSignal runs each routine under a sendFailContext that wraps the routine's
// context.
type sendFailSignal struct {
	signal.Context
	full   func() bool
	failed chan struct{}
}

func (s sendFailSignal) Go(
	f func(ctx context.Context) error,
	opts ...signal.RoutineOption,
) {
	s.Context.Go(func(ctx context.Context) error {
		return f(&sendFailContext{Context: ctx, full: s.full, failed: s.failed})
	}, opts...)
}

func (c *sendFailContext) Done() <-chan struct{} {
	if c.canceled.Load() {
		c.report.Do(func() { close(c.failed) })
		return nil
	}
	if !c.full() {
		return nil
	}
	c.canceled.Store(true)
	done := make(chan struct{})
	close(done)
	return done
}

func (c *sendFailContext) Err() error {
	if c.canceled.Load() {
		return context.Canceled
	}
	return nil
}

var _ = Describe("Storage stream", func() {
	// writeStamps writes the samples 10 to 19 to the channel of keys at their seconds.
	writeStamps := func(ctx context.Context, dist testutil.Node, keys channel.Keys) {
		GinkgoHelper()
		values := []int64{10, 11, 12, 13, 14, 15, 16, 17, 18, 19}
		writeClocked(ctx, dist, keys, secondStamps(values...), telem.NewSeries(values))
	}
	openStream := func(
		ctx context.Context,
		dist testutil.Node,
		keys channel.Keys,
		chunkSize int64,
	) iterator.StreamIterator {
		GinkgoHelper()
		return MustSucceed(dist.Framer.NewStreamIterator(ctx, iterator.Config{
			Keys:      keys,
			Bounds:    telem.TimeRangeMax,
			ChunkSize: chunkSize,
		}))
	}

	It("Should send each automatic span of the chunk size as one data response, "+
		"then its ack", func(ctx SpecContext) {
		s := DeferClose(openScenario(ctx))
		writeStamps(ctx, s.dist, s.keys)
		stream := openStream(ctx, s.dist, s.keys, 3)
		sCtx, cancel := signal.Isolated()
		defer cancel()
		requests, responses := confluencetestutil.Attach(stream, 1)
		stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		requests.Inlet() <- iterator.Request{Command: iterator.CommandSeekFirst}
		Eventually(responses.Outlet()).Should(Receive(HaveField("Ack", true)))
		var lens []int64
		for seq := 1; ; seq++ {
			requests.Inlet() <- iterator.Request{
				Command: iterator.CommandNext,
				Span:    iterator.AutoSpan,
			}
			var res iterator.Response
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(res.SeqNum).To(Equal(seq))
			if res.Variant == iterator.ResponseVariantAck {
				Expect(res.Ack).To(BeFalse())
				break
			}
			lens = append(lens, res.Frame.Get(s.keys[0]).Len())
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(res.Variant).To(Equal(iterator.ResponseVariantAck))
			Expect(res.Ack).To(BeTrue())
		}
		Expect(lens).To(Equal([]int64{3, 3, 3, 1}))
		requests.Close()
		Expect(sCtx.Wait()).To(Succeed())
	})

	It("Should run until its input closes, then close its output", func(
		ctx SpecContext,
	) {
		s := openScenario(ctx)
		writeStamps(ctx, s.dist, s.keys)
		stream := openStream(ctx, s.dist, s.keys, 0)
		requests, responses := confluencetestutil.Attach(stream, 2)
		requests.Inlet() <- iterator.Request{Command: iterator.CommandSeekFirst}
		requests.Inlet() <- iterator.Request{Command: iterator.CommandValid}
		requests.Close()
		runner, ok := stream.(confluence.Runner)
		Expect(ok).To(BeTrue())
		Expect(runner.Run(ctx)).To(Succeed())
		for _, command := range []iterator.Command{
			iterator.CommandSeekFirst,
			iterator.CommandValid,
		} {
			Expect(responses.Outlet()).To(Receive(HaveField("Command", command)))
		}
		Expect(responses.Outlet()).To(BeClosed())
		By("Closing storage, which fails while an iterator is open")
		Expect(s.Close()).To(Succeed())
	})

	It("Should close its iterator when it runs in a canceled context", func(
		ctx SpecContext,
	) {
		s := openScenario(ctx)
		stream := openStream(ctx, s.dist, s.keys, 0)
		_, responses := confluencetestutil.Attach(stream)
		runner, ok := stream.(confluence.Runner)
		Expect(ok).To(BeTrue())
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(runner.Run(canceled)).To(MatchError(context.Canceled))
		Expect(responses.Outlet()).To(BeClosed())
		Expect(s.Close()).To(Succeed())
	})

	It("Should close its iterator when it flows in a canceled context", func(
		ctx SpecContext,
	) {
		s := openScenario(ctx)
		stream := openStream(ctx, s.dist, s.keys, 0)
		sCtx, cancel := signal.Isolated()
		cancel()
		stream.InFrom(confluence.NewStream[iterator.Request]())
		stream.OutTo(confluence.NewStream[iterator.Response]())
		stream.Flow(sCtx)
		Expect(sCtx.Wait()).To(MatchError(context.Canceled))
		Expect(s.Close()).To(Succeed())
	})

	It("Should exit on cancel when nothing reads its responses", func(
		ctx SpecContext,
	) {
		s := openScenario(ctx)
		writeStamps(ctx, s.dist, s.keys)
		stream := openStream(ctx, s.dist, s.keys, 0)
		var (
			sCtx, cancel = signal.Isolated()
			requests     = confluence.NewStream[iterator.Request]()
		)
		stream.InFrom(requests)
		stream.OutTo(confluence.NewStream[iterator.Response]())
		stream.Flow(sCtx)
		requests.Inlet() <- iterator.Request{Command: iterator.CommandSeekFirst}
		// The ack of the seek has no reader.
		cancel()
		Eventually(sCtx.Stopped()).Should(BeClosed())
		Expect(sCtx.Wait()).To(MatchError(context.Canceled))
		Expect(s.Close()).To(Succeed())
	})

	DescribeTable(
		"Should not acknowledge a read whose data it failed to send",
		func(ctx SpecContext, span telem.TimeSpan) {
			s := openScenario(ctx)
			writeStamps(ctx, s.dist, s.keys)
			stream := openStream(ctx, s.dist, s.keys, 0)
			var (
				requests  = confluence.NewStream[iterator.Request](2)
				responses = confluence.NewStream[iterator.Response](1)
			)
			requests.Inlet() <- iterator.Request{Command: iterator.CommandSeekFirst}
			requests.Inlet() <- iterator.Request{
				Command: iterator.CommandNext,
				Span:    span,
			}
			// The ack of the seek fills responses for the data of the read.
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			failed := make(chan struct{})
			stream.InFrom(requests)
			stream.OutTo(responses)
			stream.Flow(sendFailSignal{
				Context: sCtx,
				full: func() bool {
					return len(requests.Outlet()) == 0 &&
						len(responses.Outlet()) == cap(responses.Outlet())
				},
				failed: failed,
			}, confluence.CloseOutputInletsOnExit())
			Eventually(failed).Should(BeClosed())
			Eventually(responses.Outlet()).Should(Receive(
				HaveField("Command", iterator.CommandSeekFirst),
			))
			var ack iterator.Response
			Eventually(responses.Outlet()).Should(Receive(&ack))
			Expect(ack.Variant).To(Equal(iterator.ResponseVariantAck))
			Expect(ack.Error).To(MatchError(context.Canceled))
			Expect(ack.Ack).To(BeFalse())
			requests.Close()
			Eventually(sCtx.Stopped()).Should(BeClosed())
			Expect(sCtx.Wait()).To(Succeed())
			Expect(s.Close()).To(Succeed())
		},
		Entry("automatic span", iterator.AutoSpan),
		Entry("fixed span", telem.Second),
	)
})

var _ = Describe("Storage stream read failures", func() {
	var (
		dist      testutil.Node
		good, bad channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		if runtime.GOOS == "windows" {
			Skip("Windows does not remove a file that Cesium holds open")
		}
		dir := GinkgoT().TempDir()
		layer := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:   dir,
			Version:   "0.0.0",
			ClockKeys: newClockKeys,
		}))
		layer.TS.SetRecordedClocks(nil)
		stop := GoRun(GinkgoT().Context(), layer.Run)
		DeferCleanup(
			func(ctx SpecContext) { Expect(errors.Join(stop(), layer.Close(ctx))).To(Succeed()) },
		)
		dist = testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer})
		data := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{
			{Name: "good", DataType: telem.Int64T},
			{Name: "bad", DataType: telem.Int64T},
		}))
		good, bad = data[0].Key(), data[1].Key()
		writeClocked(
			ctx,
			dist,
			channel.Keys{good, bad},
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](1, 2, 3),
			telem.NewSeriesV[int64](4, 5, 6),
		)
		segments := MustSucceed(filepath.Glob(
			filepath.Join(dir, "cesium", bad.String(), "*.seg"),
		))
		Expect(segments).ToNot(BeEmpty())
		for _, segment := range segments {
			Expect(os.Remove(segment)).To(Succeed())
		}
	})

	DescribeTable("Should acknowledge a read where one channel fails, and send the "+
		"other channels whole",
		func(ctx SpecContext, span telem.TimeSpan) {
			stream := MustSucceed(dist.Framer.NewStreamIterator(ctx, iterator.Config{
				Keys:   channel.Keys{good, bad},
				Bounds: telem.TimeRangeMax,
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			requests, responses := confluencetestutil.Attach(stream, 1)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			requests.Inlet() <- iterator.Request{Command: iterator.CommandSeekFirst}
			Eventually(responses.Outlet()).Should(Receive(HaveField("Ack", true)))
			requests.Inlet() <- iterator.Request{
				Command: iterator.CommandNext,
				Span:    span,
			}
			var res iterator.Response
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(res.Variant).To(Equal(iterator.ResponseVariantData))
			Expect(res.Frame.Get(bad).Series).To(BeEmpty())
			Expect(res.Frame.Get(good).Series).To(HaveLen(1))
			Expect(res.Frame.Get(good).Series[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			Expect(timeOf(res.Frame, res.Frame.Get(good).Series[0])).
				To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(res.Variant).To(Equal(iterator.ResponseVariantAck))
			Expect(res.Ack).To(BeTrue())
			Expect(res.Error).ToNot(HaveOccurred())
			requests.Close()
			Expect(sCtx.Wait()).To(MatchError(ContainSubstring("no such file")))
		},
		Entry("of an automatic span", iterator.AutoSpan),
		Entry("of a fixed span", 10*telem.Second),
	)

	// runUntilRead runs an iterator until it answers a read that fails for bad. It
	// returns the channel with the error of the run.
	runUntilRead := func(ctx context.Context) (
		confluence.Inlet[iterator.Request],
		confluence.Outlet[iterator.Response],
		<-chan error,
	) {
		GinkgoHelper()
		stream := MustSucceed(dist.Framer.NewStreamIterator(ctx, iterator.Config{
			Keys:   channel.Keys{good, bad},
			Bounds: telem.TimeRangeMax,
		}))
		runner, ok := stream.(confluence.Runner)
		Expect(ok).To(BeTrue())
		requests, responses := confluencetestutil.Attach(stream, 3)
		ended := make(chan error, 1)
		go func() { ended <- runner.Run(ctx) }()
		requests.Inlet() <- iterator.Request{Command: iterator.CommandSeekFirst}
		requests.Inlet() <- iterator.Request{
			Command: iterator.CommandNext,
			Span:    iterator.AutoSpan,
		}
		for _, variant := range []iterator.ResponseVariant{
			iterator.ResponseVariantAck,
			iterator.ResponseVariantData,
			iterator.ResponseVariantAck,
		} {
			Eventually(responses.Outlet()).
				Should(Receive(HaveField("Variant", variant)))
		}
		return requests, responses, ended
	}

	It("Should return the error of a failed close from Run", func(ctx SpecContext) {
		requests, responses, ended := runUntilRead(ctx)
		requests.Close()
		Eventually(ended).Should(Receive(MatchError(ContainSubstring("no such file"))))
		Expect(responses.Outlet()).To(BeClosed())
	})

	It("Should return the error of a failed close before the end of the context",
		func(ctx SpecContext) {
			canceled, cancel := context.WithCancel(ctx)
			defer cancel()
			_, responses, ended := runUntilRead(canceled)
			cancel()
			Eventually(ended).Should(Receive(SatisfyAll(
				MatchError(ContainSubstring("no such file")),
				Not(MatchError(context.Canceled)),
			)))
			Expect(responses.Outlet()).To(BeClosed())
		})
})
