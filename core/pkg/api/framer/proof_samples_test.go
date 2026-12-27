// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type writerClient = freighter.ClientStream[
	apiframer.WriterRequest,
	apiframer.WriterResponse,
]

// serve calls handle as a transport does, so the client sees when the Core ends the
// stream. The channel gets what handle returned.
func serve[RQ, RS freighter.Payload](
	ctx SpecContext,
	handle func(context.Context, freighter.ServerStream[RQ, RS]) error,
) (freighter.ClientStream[RQ, RS], <-chan error) {
	GinkgoHelper()
	done := make(chan error, 1)
	server, client := freightertestutil.NewStreamPair[RQ, RS](64, 64)
	server.BindHandler(func(
		_ context.Context,
		stream freighter.ServerStream[RQ, RS],
	) error {
		err := handle(rootCtx(ctx), stream)
		done <- err
		return err
	})
	return MustSucceed(client.Stream(ctx, "")), done
}

// apiWriter is a writer that a client of the API holds open.
type apiWriter struct {
	client writerClient
	done   <-chan error
	clocks channel.Keys
	keys   channel.Keys
}

// openAPIWriter opens a writer through svc, or returns the error of the open.
func openAPIWriter(
	ctx SpecContext,
	api *apiframer.Service,
	cfg apiframer.WriterConfig,
) (*apiWriter, error) {
	GinkgoHelper()
	client, done := serve(ctx, api.Write)
	w := &apiWriter{client: client, done: done, keys: cfg.Keys}
	Expect(client.Send(apiframer.WriterRequest{
		Command: apiframer.WriterCommandOpen, Config: cfg,
	})).To(Succeed())
	opened := make(chan apiframer.WriterResponse, 1)
	go func() {
		if res, err := client.Receive(); err == nil {
			opened <- res
		}
	}()
	select {
	case res := <-opened:
		w.clocks = res.Clocks
		return w, nil
	case err := <-w.done:
		return nil, err
	}
}

// write sends one sample of each channel for each of seconds, and the value is the
// second.
func (w *apiWriter) write(seconds ...float64) {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, len(seconds))
	for i, s := range seconds {
		stamps[i] = telem.TimeStamp(s * float64(telem.SecondTS))
	}
	var (
		keys   = channel.Keys{w.clocks[0]}
		series = []telem.Series{telem.NewSeries(stamps)}
	)
	for _, key := range w.keys {
		keys = append(keys, key)
		series = append(series, telem.NewSeries(seconds))
	}
	Expect(w.client.Send(apiframer.WriterRequest{
		Command: apiframer.WriterCommandWrite, Frame: frame.NewMulti(keys, series),
	})).To(Succeed())
}

// commit commits and returns what the Core answered: the error, or any warning that a
// response held.
func (w *apiWriter) commit() (string, bool) {
	GinkgoHelper()
	Expect(w.client.Send(apiframer.WriterRequest{
		Command: apiframer.WriterCommandCommit,
	})).To(Succeed())
	var notes []string
	for {
		res, err := w.client.Receive()
		if err != nil {
			return strings.Join(
				append(notes, "stream ended: "+err.Error()),
				"; ",
			), false
		}
		if len(res.Late) > 0 {
			notes = append(notes, fmt.Sprintf("late %+v", res.Late))
		}
		if res.Err.Data != "" {
			return strings.Join(append(notes, res.Err.Data), "; "), false
		}
		if res.Command == apiframer.WriterCommandCommit {
			if !res.Authorized {
				notes = append(notes, "not authorized")
			}
			return strings.Join(notes, "; "), res.Authorized
		}
	}
}

// end closes the writer and returns the error that the API ended it with.
func (w *apiWriter) end() (err error) {
	GinkgoHelper()
	Expect(w.client.CloseSend()).To(Succeed())
	for {
		if _, err := w.client.Receive(); err != nil {
			break
		}
	}
	Eventually(w.done).WithTimeout(5 * time.Second).Should(Receive(&err))
	return err
}

// storedSeconds reads ch from storage through the API, within bounds and every
// factor-th sample.
func storedSeconds(
	ctx SpecContext,
	api *apiframer.Service,
	ch channel.Key,
	bounds telem.TimeRange,
	factor uint32,
) []float64 {
	GinkgoHelper()
	at, _ := storedSamples(ctx, api, ch, bounds, factor)
	return at
}

// storedSamples is storedSeconds with the value of each sample.
func storedSamples(
	ctx SpecContext,
	api *apiframer.Service,
	ch channel.Key,
	bounds telem.TimeRange,
	factor uint32,
) (out, values []float64) {
	GinkgoHelper()
	return storedSteps(ctx, api, ch, bounds, factor, telem.TimeSpanMax)
}

// storedSteps is storedSamples in steps of span.
func storedSteps(
	ctx SpecContext,
	api *apiframer.Service,
	ch channel.Key,
	bounds telem.TimeRange,
	factor uint32,
	span telem.TimeSpan,
) (out, values []float64) {
	GinkgoHelper()
	client, done := serve(ctx, api.Iterate)
	req := apiframer.IteratorRequest{Keys: channel.Keys{ch}, Bounds: bounds}
	if factor > 1 {
		req.Reduction = telem.Reduction{Variant: telem.StrideReduction{Factor: factor}}
	}
	Expect(client.Send(req)).To(Succeed())
	Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
	do := func(req apiframer.IteratorRequest) bool {
		GinkgoHelper()
		Expect(client.Send(req)).To(Succeed())
		for {
			res := MustSucceed(client.Receive())
			if res.Variant == apiframer.IteratorResponseVariantAck {
				return res.Ack
			}
			at, vals := secondsOf(res.Frame, ch)
			out, values = append(out, at...), append(values, vals...)
		}
	}
	if do(apiframer.IteratorRequest{Command: apiframer.IteratorCommandSeekFirst}) {
		for do(apiframer.IteratorRequest{
			Command: apiframer.IteratorCommandNext, Span: span,
		}) {
			continue
		}
	}
	Expect(client.CloseSend()).To(Succeed())
	Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
	return out, values
}

// secondsOf returns the time of each sample of ch in fr, in seconds, and its value. The
// clock of a series that a factor thinned is in the frame with the same samples kept. A
// time of -1 marks a sample whose time the frame does not hold.
func secondsOf(fr apiframer.Frame, ch channel.Key) (at, values []float64) {
	keys := fr.RawKeys()
	for i, key := range keys {
		if key != ch {
			continue
		}
		s := fr.RawSeriesAt(i)
		clock := -1
		for j, k := range keys {
			c := fr.RawSeriesAt(j)
			if uint32(k) == uint32(s.Clock) && c.Alignment == s.Alignment &&
				c.Multiple() == s.Multiple() && c.Len() == s.Len() {
				clock = j
			}
		}
		values = append(values, s.Unmarshal[float64]()...)
		if clock < 0 {
			for range s.Len() {
				at = append(at, -1)
			}
			continue
		}
		for _, t := range fr.RawSeriesAt(clock).Unmarshal[telem.TimeStamp]() {
			at = append(at, float64(t)/float64(telem.SecondTS))
		}
	}
	return at, values
}

// liveReader collects the times of the samples that a stream delivers.
type liveReader struct {
	mu     sync.Mutex
	got    []float64
	values []float64
}

func (r *liveReader) seconds() []float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

func follow(
	ctx SpecContext,
	api *apiframer.Service,
	ch channel.Key,
	factor uint32,
) *liveReader {
	GinkgoHelper()
	client, done := serve(ctx, api.Stream)
	Expect(client.Send(apiframer.StreamerRequest{
		Keys: channel.Keys{ch}, DownsampleFactor: factor,
	})).To(Succeed())
	MustSucceed(client.Receive())
	r, ended := &liveReader{}, make(chan struct{})
	go func() {
		defer close(ended)
		for {
			res, err := client.Receive()
			if err != nil {
				return
			}
			r.mu.Lock()
			at, values := secondsOf(res.Frame, ch)
			r.got, r.values = append(r.got, at...), append(r.values, values...)
			r.mu.Unlock()
		}
	}()
	DeferCleanup(func() {
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
		Eventually(ended).WithTimeout(5 * time.Second).Should(BeClosed())
	})
	return r
}

// settled waits until r gets no more samples and returns what it got.
func (r *liveReader) settled() []float64 {
	GinkgoHelper()
	n, quiet := -1, 0
	Eventually(func() bool {
		if got := len(r.seconds()); got != n {
			n, quiet = got, 0
		} else {
			quiet++
		}
		return quiet >= 5
	}).WithTimeout(20 * time.Second).WithPolling(100 * time.Millisecond).Should(BeTrue())
	return r.seconds()
}

func since(all []float64, start float64) (out []float64) {
	for _, s := range all {
		if s >= start {
			out = append(out, s)
		}
	}
	return out
}

// cpuTime returns the CPU time that this process has used.
func cpuTime() time.Duration {
	GinkgoHelper()
	var u syscall.Rusage
	Expect(syscall.Getrusage(syscall.RUSAGE_SELF, &u)).To(Succeed())
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

func boundsFrom(start float64) telem.TimeRange {
	return telem.TimeStamp(start * float64(telem.SecondTS)).
		Range(telem.TimeRangeMax.End)
}

// readAll reads what keys hold in bounds from storage in one step, and returns the sum
// of the lengths of its frames.
func readAll(ctx context.Context, keys channel.Keys, bounds telem.TimeRange) int {
	GinkgoHelper()
	client, done := serve(ctx, apiSvc.Iterate)
	Expect(client.Send(apiframer.IteratorRequest{
		Keys: keys, Bounds: bounds,
	})).To(Succeed())
	Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
	samples := 0
	do := func(req apiframer.IteratorRequest) bool {
		Expect(client.Send(req)).To(Succeed())
		for {
			res := MustSucceed(client.Receive())
			if res.Variant == apiframer.IteratorResponseVariantAck {
				return res.Ack
			}
			samples += int(res.Frame.Len())
		}
	}
	do(apiframer.IteratorRequest{Command: apiframer.IteratorCommandSeekFirst})
	for do(apiframer.IteratorRequest{
		Command: apiframer.IteratorCommandNext, Span: telem.TimeSpanMax,
	}) {
		continue
	}
	Expect(client.CloseSend()).To(Succeed())
	Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
	return samples
}

var _ = Describe("Proof 3: samples", func() {
	writer := func(keys ...channel.Key) apiframer.WriterConfig {
		return apiframer.WriterConfig{
			ControlSubject: control.WriterSubject{Name: "proof"},
			Keys:           keys,
			Authorities:    []uint32{uint32(control.AuthorityAbsolute)},
		}
	}

	// sizes are the lengths of the frames of each writer. Each writer starts a domain.
	sizes := [][]int{{1, 5, 2, 9, 4, 1, 13, 3}, {4, 1, 1, 8, 2, 11, 6}, {7, 3, 5, 2}}

	// record writes frames of uneven size with a new writer for each list of sizes, and
	// calls middle in the first and the second one. It returns every second written.
	record := func(
		ctx SpecContext,
		api *apiframer.Service,
		auto bool,
		middle func(domain int),
		keys ...channel.Key,
	) (all []float64) {
		GinkgoHelper()
		next := 100.0
		for d, frames := range sizes {
			cfg := writer(keys...)
			cfg.EnableAutoCommit = auto
			w := MustSucceed(openAPIWriter(ctx, api, cfg))
			for i, n := range frames {
				if i == 3 {
					middle(d)
				}
				seconds := make([]float64, n)
				for j := range seconds {
					seconds[j] = next
					next++
				}
				all = append(all, seconds...)
				w.write(seconds...)
			}
			if !auto {
				note, ok := w.commit()
				Expect(ok).To(BeTrue(), note)
			}
			Expect(w.end()).To(Succeed())
			next += 50
		}
		return all
	}

	// compare reads ch live from the start and from the middle of the first and second
	// domain, and then from storage from the same starts.
	compare := func(
		ctx SpecContext,
		api *apiframer.Service,
		title string,
		ch channel.Key,
		factor uint32,
		auto bool,
		keys ...channel.Key,
	) (isSame bool) {
		GinkgoHelper()
		var (
			live = follow(ctx, api, ch, factor)
			mids []*liveReader
		)
		all := record(ctx, api, auto, func(d int) {
			if d < 2 {
				// The stream is open before the write that follows.
				mids = append(mids, follow(ctx, api, ch, factor))
			}
		}, keys...)
		// The first second that each stream in the middle could see.
		starts := []float64{
			100 + 8, all[38+6],
		}
		whole, values := storedSamples(ctx, api, ch, telem.TimeRangeMax, factor)
		got := live.settled()
		Expect(whole).ToNot(BeEmpty())
		Expect(append(slices.Clone(whole), got...)).ToNot(ContainElement(-1.0))
		GinkgoWriter.Printf(
			"RESULT %s, factor %d\n  live from the start   %v\n  stored from the start %v\n",
			title,
			factor,
			got,
			whole,
		)
		isSame = slices.Equal(got, whole)
		GinkgoWriter.Printf(
			"  the same values: %v\n", slices.Equal(live.values, values),
		)
		if !slices.Equal(live.values, values) {
			GinkgoWriter.Printf(
				"  values live   %v\n  values stored %v\n", live.values, values,
			)
		}
		for i, start := range starts {
			// A calculation can still deliver older results when a stream opens.
			midLive := since(mids[i].settled(), start)
			midStored := storedSeconds(ctx, api, ch, boundsFrom(start), factor)
			GinkgoWriter.Printf(
				"  from %v: live   %v\n  from %v: stored %v\n",
				start, midLive, start, midStored,
			)
			isSame = isSame && slices.Equal(midLive, midStored) &&
				slices.Equal(midStored, since(whole, start))
		}
		GinkgoWriter.Printf("  the same samples everywhere: %v\n", isSame)
		return isSame
	}

	DescribeTable("a stored channel, live and later",
		func(ctx SpecContext, factor uint32, auto bool) {
			ch := createStored(ctx, telem.Float64T).Key()
			Expect(compare(
				ctx, apiSvc, fmt.Sprintf("stored channel, auto commit %v", auto),
				ch, factor, auto, ch,
			)).To(BeTrue())
		},
		Entry("factor 2", uint32(2), true),
		Entry("factor 3", uint32(3), true),
		Entry("factor 7", uint32(7), true),
		Entry("factor 7, commit at the end", uint32(7), false),
		Entry("factor 50, above a frame", uint32(50), true),
	)

	It("a channel whose file rolls over while a writer is open", func(ctx SpecContext) {
		kv := DeferClose(memkv.New())
		store := &storage.Layer{
			KV:   kv,
			Gorp: gorp.Wrap(kv),
			TS: DeferCloseContext(MustSucceed(cesium.Open(
				ctx, "", cesium.WithFS(xfs.NewMem()),
				cesium.WithClockKeys(countingClockKeys()),
				cesium.WithFileSizeCap(10*8*telem.Byte),
			))),
		}
		StartRun(store.Run)
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		l := layer.Start(ctx, node, service.LayerConfig{
			Storage:         store,
			RootCredentials: auth.Credentials{Username: rootUsername, Password: "p"},
			SecretsKey:      secret.NewEncryptionKey(),
		})
		suiteRoot := root
		DeferCleanup(func() { root = suiteRoot })
		root = user.User{}
		Expect(l.User.NewRetrieve().Where(user.MatchRootUser(true)).Entry(&root).
			Exec(ctx, node.DB)).To(Succeed())
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float64T}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		// The report says what this gives, and no assertion says what it should give.
		compare(
			ctx,
			openService(l, node.DB),
			"file cap of 10 samples",
			ch.Key(),
			7,
			true,
			ch.Key(),
		)
	})

	It("a stored channel after a person deletes a span from it", func(ctx SpecContext) {
		ch := createStored(ctx, telem.Float64T).Key()
		live := follow(ctx, apiSvc, ch, 7)
		record(ctx, apiSvc, true, func(int) {}, ch)
		got := live.settled()
		MustSucceed(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
			Keys:   []channel.Key{ch},
			Bounds: (110 * telem.SecondTS).Range(115 * telem.SecondTS),
		}))
		stored := storedSeconds(ctx, apiSvc, ch, telem.TimeRangeMax, 7)
		var want []float64
		for _, s := range got {
			if s < 110 || s >= 115 {
				want = append(want, s)
			}
		}
		GinkgoWriter.Printf(
			"RESULT delete of 110 to 115 s, factor 7\n  live before %v\n  stored after %v\n"+
				"  the same but for the span: %v\n",
			got,
			stored,
			slices.Equal(want, stored),
		)
	})

	DescribeTable(
		"a calculated channel, live and later",
		func(ctx SpecContext, title, expression string, ops []calculation.Operation) {
			// A calculation keeps its last time, so each factor gets channels of its
			// own.
			for _, factor := range []uint32{1, 3} {
				a := createStored(ctx, telem.Float64T)
				b := createStored(ctx, telem.Float64T)
				out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: UniqueChannelName(),
					Expression: strings.NewReplacer("$a", a.Name, "$b", b.Name).
						Replace(expression),
					Operations: ops,
				})).Key()
				compare(ctx, apiSvc, title, out, factor, true, a.Key(), b.Key())
			}
		},
		Entry("of one input", "one input", "return $a * 2", nil),
		Entry(
			"of two inputs, on a clock of its own",
			"two inputs",
			"return $a + $b",
			nil,
		),
		Entry("average of 4 s", "average of 4 s", "return $a", []calculation.Operation{{
			Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(4 * telem.Second)},
			},
		}}),
		Entry("peak of 4 s", "peak of 4 s", "return $a", []calculation.Operation{{
			Variant: calculation.MaxOperation{
				Window: calculation.Window{Duration: new(4 * telem.Second)},
			},
		}}),
	)

	Describe("an average of 4 s from storage", func() {
		average := func(
			ctx SpecContext,
			in channel.Channel,
			seconds telem.TimeSpan,
		) channel.Channel {
			GinkgoHelper()
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return " + in.Name,
				Operations: []calculation.Operation{{Variant: calculation.AvgOperation{
					Window: calculation.Window{Duration: new(seconds * telem.Second)},
				}}},
			}))
		}
		store := func(ctx SpecContext, ch channel.Key, seconds ...float64) {
			GinkgoHelper()
			cfg := writer(ch)
			cfg.Mode = svcframer.WriterModePersistOnly
			w := MustSucceed(openAPIWriter(ctx, apiSvc, cfg))
			w.write(seconds...)
			note, ok := w.commit()
			Expect(ok).To(BeTrue(), note)
			Expect(w.end()).To(Succeed())
		}
		span := func(from, to, step float64) (out []float64) {
			for i := 0; from+float64(i)*step < to; i++ {
				out = append(out, from+float64(i)*step)
			}
			return out
		}
		between := func(from, to float64) telem.TimeRange {
			return telem.TimeStamp(from * float64(telem.SecondTS)).
				Range(telem.TimeStamp(to * float64(telem.SecondTS)))
		}
		show := func(title string, at, values []float64) {
			GinkgoWriter.Printf(
				"RESULT %s\n  times  %v\n  values %v\n",
				title,
				at,
				values,
			)
		}

		It("read from inside a window, and up to a time inside one", func(
			ctx SpecContext,
		) {
			in := createStored(ctx, telem.Float64T)
			out := average(ctx, in, 4).Key()
			store(ctx, in.Key(), span(100, 124, 1)...)
			for _, b := range [][2]float64{
				{100, 124}, {102, 124}, {104, 124}, {100, 122}, {100, 120}, {104, 116},
			} {
				at, values := storedSamples(ctx, apiSvc, out, between(b[0], b[1]), 1)
				show(fmt.Sprintf("read of %v to %v s", b[0], b[1]), at, values)
			}
		})

		DescribeTable("read in many parts",
			func(ctx SpecContext, title string, step float64, part telem.TimeSpan) {
				in := createStored(ctx, telem.Float64T)
				out := average(ctx, in, 4).Key()
				store(ctx, in.Key(), span(100, 140, step)...)
				whole, _ := storedSamples(ctx, apiSvc, out, telem.TimeRangeMax, 1)
				at, values := storedSteps(ctx, apiSvc, out, between(100, 140), 1, part)
				show(title, at, values)
				GinkgoWriter.Printf("  the read in one step has the times %v\n", whole)
			},
			Entry("steps of 3 s", "steps of 3 s", 1.0, 3*telem.Second),
			Entry("steps of 8 s", "steps of 8 s", 1.0, 8*telem.Second),
			Entry("one step over 400,000 samples", "one step over 400,000 samples",
				0.0001, telem.TimeSpanMax),
		)

		It("while samples still come, also of an average of it", func(
			ctx SpecContext,
		) {
			in := createStored(ctx, telem.Float64T)
			inner := average(ctx, in, 4)
			outer := average(ctx, inner, 12).Key()
			cfg := writer(in.Key())
			cfg.EnableAutoCommit = true
			w := MustSucceed(openAPIWriter(ctx, apiSvc, cfg))
			first := 96.0
			for _, end := range []float64{98, 100, 102, 104, 108, 110} {
				w.write(span(first, end, 1)...)
				first = end
				Eventually(func() []float64 {
					return storedSeconds(ctx, apiSvc, in.Key(), telem.TimeRangeMax, 1)
				}).Should(ContainElement(end - 1))
				for _, c := range []struct {
					name string
					key  channel.Key
				}{{"average of 4 s", inner.Key()}, {"average of 12 s of it", outer}} {
					at, values := storedSamples(
						ctx, apiSvc, c.key, telem.TimeRangeMax, 1,
					)
					show(
						fmt.Sprintf("%s, samples up to %v s", c.name, end-1),
						at,
						values,
					)
				}
			}
			Expect(w.end()).To(Succeed())
		})

		It("before and after a late sample in a window that has ended", func(
			ctx SpecContext,
		) {
			in := createStored(ctx, telem.Float64T)
			out := average(ctx, in, 4).Key()
			store(ctx, in.Key(), 100, 101)
			store(ctx, in.Key(), 103, 104, 105, 106)
			store(ctx, in.Key(), 108, 109, 110, 111)
			at, values := storedSamples(ctx, apiSvc, out, telem.TimeRangeMax, 1)
			show("before the late samples", at, values)
			store(ctx, in.Key(), 102)
			at, values = storedSamples(ctx, apiSvc, out, telem.TimeRangeMax, 1)
			show("after a late sample at 102 s, in the middle", at, values)
			store(ctx, in.Key(), 107)
			at, values = storedSamples(ctx, apiSvc, out, telem.TimeRangeMax, 1)
			show("after a late sample at 107 s, at the end", at, values)
		})
	})

	It("the cost of one read of 1,000 calculated channels, by its length", func(
		ctx SpecContext,
	) {
		in := createStored(ctx, telem.Float64T)
		outs := make(channel.Keys, 1000)
		for i := range outs {
			outs[i] = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return " + in.Name + " * 2",
			})).Key()
		}
		stamps := make([]float64, 300*100)
		for i := range stamps {
			stamps[i] = 1000 + float64(i)/100
		}
		w := MustSucceed(openAPIWriter(ctx, apiSvc, writer(in.Key())))
		w.write(stamps...)
		note, ok := w.commit()
		Expect(ok).To(BeTrue(), note)
		Expect(w.end()).To(Succeed())
		for _, seconds := range []int64{1, 10, 60, 300} {
			for range 3 {
				before, start := cpuTime(), time.Now()
				samples := readAll(ctx, outs, telem.TimeStamp(1000*telem.SecondTS).
					Range(telem.TimeStamp((1000+seconds)*int64(telem.SecondTS))))
				GinkgoWriter.Printf(
					"RESULT %v s of data in one read: %v of CPU, %v, length %d\n",
					seconds, cpuTime()-before, time.Since(start), samples,
				)
			}
		}
	})

	It("the cost of 1,000 calculated channels, read once a second and live", func(
		ctx SpecContext,
	) {
		in := createStored(ctx, telem.Float64T)
		outs := make(channel.Keys, 1000)
		for i := range outs {
			outs[i] = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return " + in.Name + " * 2",
			})).Key()
		}
		cfg := writer(in.Key())
		cfg.EnableAutoCommit = true
		w := MustSucceed(openAPIWriter(ctx, apiSvc, cfg))
		// next holds the second of the next sample. The channel gets 100 a second.
		next := 1000.0
		turn := func() (from float64) {
			from = next
			stamps := make([]float64, 100)
			for i := range stamps {
				stamps[i] = from + float64(i)/100
			}
			next++
			w.write(stamps...)
			return from
		}
		const turns = 10
		measure := func(title string, step func()) {
			GinkgoHelper()
			before, start := cpuTime(), time.Now()
			for i := range turns {
				step()
				time.Sleep(time.Until(start.Add(time.Duration(i+1) * time.Second)))
			}
			GinkgoWriter.Printf(
				"RESULT %s: %v of CPU for each second of data\n",
				title, (cpuTime()-before)/turns,
			)
		}
		measure("nobody reads", func() { turn() })
		measure("1,000 channels read once a second", func() {
			from := turn()
			Eventually(func() int {
				return len(storedSeconds(ctx, apiSvc, in.Key(), boundsFrom(from), 1))
			}).Should(Equal(100))
			start := time.Now()
			samples := readAll(ctx, outs, boundsFrom(from))
			GinkgoWriter.Printf(
				"  one read: %v, length %d\n",
				time.Since(start),
				samples,
			)
		})
		client, done := serve(ctx, apiSvc.Stream)
		Expect(client.Send(apiframer.StreamerRequest{Keys: outs})).To(Succeed())
		MustSucceed(client.Receive())
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			for {
				if _, err := client.Receive(); err != nil {
					return
				}
			}
		}()
		measure("1,000 channels live", func() { turn() })
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
		Eventually(ended).WithTimeout(5 * time.Second).Should(BeClosed())
		Expect(w.end()).To(Succeed())
	})

	Describe("a second writer behind a live one", func() {
		// attempt sends seconds with a new writer that only persists, and says what
		// happened at each step.
		attempt := func(
			ctx SpecContext,
			ch channel.Key,
			withStart bool,
			frames ...[]float64,
		) string {
			GinkgoHelper()
			cfg := writer(ch)
			cfg.Mode = svcframer.WriterModePersistOnly
			if withStart {
				cfg.Start = telem.TimeStamp(frames[0][0] * float64(telem.SecondTS))
			}
			w, err := openAPIWriter(ctx, apiSvc, cfg)
			if err != nil {
				return "REFUSED at open: " + err.Error()
			}
			for _, f := range frames {
				w.write(f...)
			}
			note, ok := w.commit()
			ended := w.end()
			if !ok {
				return fmt.Sprintf("REFUSED at commit: %s (close: %v)", note, ended)
			}
			return fmt.Sprintf("STORED %s (close: %v)", note, ended)
		}
		span := func(from, to float64) (out []float64) {
			for s := from; s < to; s++ {
				out = append(out, s)
			}
			return out
		}
		DescribeTable(
			"fills a gap, and then sends a span that meets stored samples",
			func(ctx SpecContext, title string, withStart bool, frames ...[]float64) {
				ch := createStored(ctx, telem.Float64T).Key()
				// Stored before the cut: 400 to 409 s. The live writer goes on at 1000
				// s.
				old := MustSucceed(openAPIWriter(ctx, apiSvc, writer(ch)))
				old.write(span(400, 410)...)
				note, ok := old.commit()
				Expect(ok).To(BeTrue(), note)
				Expect(old.end()).To(Succeed())
				cfg := writer(ch)
				cfg.EnableAutoCommit = true
				reader := follow(ctx, apiSvc, ch, 1)
				live := MustSucceed(openAPIWriter(ctx, apiSvc, cfg))
				live.write(span(1000, 1010)...)

				fill := attempt(ctx, ch, withStart, span(450, 455), span(455, 460))
				Expect(fill).To(HavePrefix("STORED"))
				// The live writer commits in the background.
				before := slices.Concat(
					span(400, 410), span(450, 460), span(1000, 1010),
				)
				Eventually(func() []float64 {
					return storedSeconds(ctx, apiSvc, ch, telem.TimeRangeMax, 1)
				}).Should(Equal(before))

				what := attempt(ctx, ch, withStart, frames...)
				after := storedSeconds(ctx, apiSvc, ch, telem.TimeRangeMax, 1)
				var added []float64
				counts := map[float64]int{}
				for _, s := range after {
					if counts[s]++; !slices.Contains(before, s) {
						added = append(added, s)
					}
				}
				twice := 0
				for _, n := range counts {
					if n > 1 {
						twice++
					}
				}
				live.write(span(1010, 1015)...)
				note, ok = live.commit()
				GinkgoWriter.Printf(
					"RESULT %s, writer start set: %v\n  sent   %v\n  answer %s\n"+
						"  added %v, stored twice: %d, in order: %v, the live writer goes on: %v %s\n",
					title, withStart, frames, what, added, twice,
					slices.IsSorted(after), ok, note,
				)
				Expect(live.end()).To(Succeed())
				Expect(twice).To(BeZero())
				Expect(ok).To(BeTrue())
				Expect(storedSeconds(ctx, apiSvc, ch, boundsFrom(1000), 1)).
					To(ContainElements(span(1000, 1015)))
				Expect(reader.settled()).To(Equal(span(1000, 1015)))
			},
			func(title string, withStart bool, _ ...[]float64) string {
				return fmt.Sprintf("%s, start set %v", title, withStart)
			},
			Entry(nil, "the same span again", true, span(450, 460)),
			Entry(nil, "the same span again", false, span(450, 460)),
			Entry(
				nil,
				"starts in the stored span and ends past it",
				true,
				span(455, 465),
			),
			Entry(
				nil,
				"starts in the stored span and ends past it",
				false,
				span(455, 465),
			),
			Entry(
				nil,
				"starts before the stored span and ends in it",
				true,
				span(445, 455),
			),
			Entry(
				nil,
				"starts before the stored span and ends in it",
				false,
				span(445, 455),
			),
			Entry(nil, "first frame free, second one stored", true,
				span(445, 450), span(450, 455)),
			Entry(nil, "contains the stored span", true, span(440, 470)),
			Entry(nil, "new times between the stored ones", true,
				[]float64{452.25, 452.5, 452.75}),
			Entry(nil, "new times between the stored ones", false,
				[]float64{452.25, 452.5, 452.75}),
			Entry(nil, "runs into the live writer", true, span(995, 1005)),
			Entry(nil, "runs into the live writer", false, span(995, 1005)),
			Entry(nil, "right up to the live writer", true, span(990, 1000)),
			Entry(nil, "past the live writer", true, span(1100, 1105)),
		)

		It("a live writer that skips late samples", func(ctx SpecContext) {
			ch := createStored(ctx, telem.Float64T).Key()
			old := MustSucceed(openAPIWriter(ctx, apiSvc, writer(ch)))
			old.write(span(400, 410)...)
			note, ok := old.commit()
			Expect(ok).To(BeTrue(), note)
			Expect(old.end()).To(Succeed())
			cfg := writer(ch)
			cfg.SkipsLate = true
			live, err := openAPIWriter(ctx, apiSvc, cfg)
			Expect(err).ToNot(HaveOccurred())
			live.write(span(405, 415)...)
			note, ok = live.commit()
			GinkgoWriter.Printf(
				"RESULT live writer with skips_late sent 405 to 414 over 400 to 409\n"+
					"  committed %v, answer %q, close: %v\n  stored %v\n", ok, note, live.end(),
				storedSeconds(ctx, apiSvc, ch, telem.TimeRangeMax, 1),
			)
		})

		It("takes no skips_late", func(ctx SpecContext) {
			ch := createStored(ctx, telem.Float64T).Key()
			cfg := writer(ch)
			cfg.Mode = svcframer.WriterModePersistOnly
			cfg.SkipsLate = true
			Expect(openAPIWriter(ctx, apiSvc, cfg)).Error().
				To(MatchError(ContainSubstring("skips_late")))
		})
	})
})
