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
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// useOrigin is second 0 of each use case.
const useOrigin = 100_000 * telem.SecondTS

func useStamp(s float64) telem.TimeStamp {
	return useOrigin + telem.TimeStamp(math.Round(s*1e9))
}

func useSeconds(t telem.TimeStamp) float64 {
	return float64(t-useOrigin) / 1e9
}

// useEvery returns the seconds from from to to, step apart.
func useEvery(step, from, to float64) []float64 {
	n := int(math.Floor((to-from)/step + 1e-6))
	seconds := make([]float64, n+1)
	for i := range seconds {
		seconds[i] = math.Round((from+float64(i)*step)*1000) / 1000
	}
	return seconds
}

// useOutput is one sample of a calculation, with its stamp in seconds.
type useOutput struct{ stamp, value float64 }

// useCore is a Core with no API: its storage, its distribution layer, and the services
// that calculations need.
type useCore struct {
	svc     *framer.Service
	node    testutil.Node
	cfg     framer.ServiceConfig
	creator calctestutil.Creator
}

func openUseCore(ctx context.Context, overrides ...distribution.LayerConfig) *useCore {
	GinkgoHelper()
	n := testutil.NewNode(ctx, overrides...)
	cfg := newFramerConfig(ctx, n)
	c := &useCore{node: n, cfg: cfg, svc: MustOpen(framer.OpenService(ctx, cfg))}
	c.creator = calctestutil.Creator{
		DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
	}
	StartRun(c.svc.Run)
	return c
}

// stored creates a stored channel, and returns its key as a time group of its own.
func (c *useCore) stored(
	ctx context.Context,
	name string,
	dt telem.DataType,
) channel.Keys {
	GinkgoHelper()
	return channel.Keys{
		c.create(ctx, channel.Channel{Handle: name, DataType: dt}).Key(),
	}
}

func (c *useCore) create(ctx context.Context, ch channel.Channel) channel.Channel {
	GinkgoHelper()
	channeltestutil.Create(ctx, c.node.DB, c.cfg.Channel, &ch)
	return ch
}

func (c *useCore) calculation(
	ctx context.Context,
	name, expression string,
) channel.Channel {
	GinkgoHelper()
	return MustSucceed(c.creator.Create(ctx, calctestutil.Calculation{
		Handle: name, Expression: "return " + expression,
	}))
}

func (c *useCore) named(ctx context.Context, filter channel.Filter) channel.Channel {
	GinkgoHelper()
	var ch channel.Channel
	Expect(c.cfg.Channel.NewRetrieve().Where(filter).Entry(&ch).
		Exec(ctx, c.node.DB)).To(Succeed())
	return ch
}

func (c *useCore) openWriter(
	ctx context.Context,
	subject string,
	start float64,
	groups ...channel.Keys,
) *framer.Writer {
	GinkgoHelper()
	return MustSucceed(c.svc.OpenWriter(ctx, framer.WriterConfig{
		Start:          useStamp(start),
		Keys:           slices.Concat(groups...),
		TimeGroups:     groups,
		ControlSubject: control.Subject{Name: subject},
	}))
}

// framed returns a frame for w with series: for each of groups, its stamps and then the
// samples of each of its channels.
func framed(
	w *framer.Writer,
	series []telem.Series,
	groups ...channel.Keys,
) frame.Frame {
	var keys channel.Keys
	for _, group := range groups {
		keys = append(append(keys, w.Clocks()[group[0]]), group...)
	}
	return frame.NewMulti(keys, series)
}

// outputsOf appends the samples of ch in fr to outputs.
func outputsOf(fr framer.Frame, ch channel.Channel, outputs []useOutput) []useOutput {
	GinkgoHelper()
	for _, d := range fr.Get(ch.Key()).Series {
		// A read with a stride can keep no sample of a series.
		if d.Len() == 0 {
			continue
		}
		var (
			bounds = d.AlignmentBounds()
			stamps []telem.TimeStamp
		)
		for _, t := range fr.Get(channel.Key(d.Clock)).Series {
			held := t.AlignmentBounds()
			if held.Lower <= bounds.Lower && bounds.Upper <= held.Upper {
				from := int(bounds.Lower - held.Lower)
				stamps = t.Unmarshal[telem.TimeStamp]()[from : from+int(d.Len())]
				break
			}
		}
		Expect(stamps).To(HaveLen(int(d.Len())))
		for k, stamp := range stamps {
			var v float64
			if d.DataType == telem.Float32T {
				v = float64(d.ValueAt[float32](k))
			} else {
				v = d.ValueAt[float64](k)
			}
			outputs = append(outputs, useOutput{useSeconds(stamp), v})
		}
	}
	return outputs
}

func useRequest(calculations ...channel.Channel) channel.Keys {
	keys := make(channel.Keys, 0, len(calculations))
	for _, ch := range calculations {
		keys = append(keys, ch.Key())
	}
	return keys
}

// history reads the samples of ch from the second from to the second to.
func (c *useCore) history(
	ctx context.Context,
	ch channel.Channel,
	from, to float64,
) []useOutput {
	GinkgoHelper()
	var outputs []useOutput
	iter := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   useRequest(ch),
		Bounds: telem.TimeRange{Start: useStamp(from), End: useStamp(to) + 1},
	}))
	for ok := iter.SeekFirst() && iter.Next(framer.IteratorAutoSpan); ok; {
		outputs = outputsOf(iter.Value(), ch, outputs)
		ok = iter.Next(framer.IteratorAutoSpan)
	}
	Expect(iter.Error()).To(Succeed())
	Expect(iter.Close()).To(Succeed())
	return outputs
}

// useStream is a live read of calculations.
type useStream struct {
	responses <-chan framer.StreamerResponse
	close     func()
}

// next returns the next frame of s. It polls fast, as a use case reads thousands of
// frames one by one. It waits long, as a slow host can hold a frame for seconds.
func (s useStream) next(description ...any) framer.Frame {
	GinkgoHelper()
	var res framer.StreamerResponse
	Eventually(s.responses).WithTimeout(30*time.Second).
		WithPolling(20*time.Microsecond).Should(Receive(&res), description...)
	return res.Frame
}

// skip reads frames until they have given n samples of key. A write or a commit can
// return before its frames pass, and a read that opens then still gets them. A spec
// whose read must not get them skips them on another stream first.
func (s useStream) skip(key channel.Key, n int) {
	GinkgoHelper()
	for n > 0 {
		for _, d := range s.next("%d samples to go", n).Get(key).Series {
			n -= int(d.Len())
		}
	}
}

func (c *useCore) stream(
	ctx context.Context,
	calculations ...channel.Channel,
) useStream {
	GinkgoHelper()
	return c.streamKeys(ctx, useRequest(calculations...))
}

// streamKeys opens a stream of keys.
func (c *useCore) streamKeys(ctx context.Context, keys channel.Keys) useStream {
	GinkgoHelper()
	s := MustSucceed(c.svc.NewStreamer(ctx, framer.StreamerConfig{
		Keys: keys, SendOpenAck: true,
	}))
	sCtx, cancel := signal.Isolated()
	inlet, outlet := confluencetestutil.Attach[
		framer.StreamerRequest,
		framer.StreamerResponse,
	](s)
	s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	closeStream := sync.OnceFunc(func() {
		inlet.Close()
		for range outlet.Outlet() {
		}
		Expect(sCtx.Wait()).To(Succeed())
		cancel()
	})
	// A spec that fails does not reach its own close.
	DeferCleanup(closeStream)
	Eventually(ctx, outlet.Outlet()).Should(Receive())
	return useStream{responses: outlet.Outlet(), close: closeStream}
}

// useInput is one stored input of a use case, with the seconds of its samples from
// before the calculation is saved and from after it. The value of its sample n, from 0,
// is scale times n + 1.
type useInput struct {
	name        string
	scale       float64
	prior, live []float64
	// sessions writes each sample in a session of its own.
	sessions bool
}

type useCase struct {
	expression string
	inputs     []useInput
	// chain holds the name and the expression of each calculation below expression, the
	// lowest first.
	chain [][2]string
	// value returns the output from the value of each input. The default is their sum.
	value func(inputs []float64) float64
	// later is when the later stream opens. The default is 4000 s.
	later float64
}

type useEvent struct {
	at, value float64
	input     int
}

// events returns the samples of each input before the save and after it, in the order
// of their stamps.
func (u useCase) events() (prior, live []useEvent) {
	for i, in := range u.inputs {
		for n, s := range in.prior {
			prior = append(prior, useEvent{s, in.scale * float64(n+1), i})
		}
		for n, s := range in.live {
			live = append(live, useEvent{
				s, in.scale * float64(len(in.prior)+n+1), i,
			})
		}
	}
	order := func(a, b useEvent) int { return cmp.Compare(a.at, b.at) }
	slices.SortStableFunc(prior, order)
	slices.SortStableFunc(live, order)
	return prior, live
}

// want returns the outputs of the timing rule from the second from on.
func (u useCase) want(prior, live []useEvent, from float64) []useOutput {
	value := u.value
	if value == nil {
		value = timedSum
	}
	inputs := make([]timedInput, len(u.inputs))
	for i := range inputs {
		inputs[i].clock = i
	}
	for _, e := range slices.Concat(prior, live) {
		in := &inputs[e.input]
		in.stamps = append(in.stamps, e.at*1000)
		in.values = append(in.values, e.value)
	}
	outputs := ruleOutputs(inputs, value)
	return outputs[max(0, slices.IndexFunc(outputs, func(o useOutput) bool {
		return o.stamp >= from
	})):]
}

var _ = Describe("Check: use cases of calculations", func() {
	// both returns an entry for a stream that is open from the first live sample, and
	// one for a stream that opens later.
	both := func(name string, u useCase) []TableEntry {
		if u.later == 0 {
			u.later = 4000
		}
		return []TableEntry{
			Entry(name, SpecTimeout(2*time.Minute), u, false),
			Entry(name+", for a later stream", SpecTimeout(2*time.Minute), u, true),
		}
	}
	pressure := useInput{
		name: "pressure", scale: 1,
		prior: useEvery(1, -100, -1), live: useEvery(1, 0, 7200),
	}
	offset := func(seconds ...float64) useInput {
		return useInput{name: "offset", scale: 100_000, live: seconds}
	}
	minutely := useInput{
		name: "sensor", scale: 100_000,
		prior: useEvery(60, -300.5, -0.5), live: useEvery(60, 59.5, 7200),
	}

	// Input 0 of each case times the output. Each input sends one sample per frame. An
	// echo, a calculation of each input alone, tells when the Core has passed a frame.
	DescribeTable("Should give each sample of the timing input an output from the "+
		"newest values, live and in history",
		func(ctx SpecContext, u useCase, later bool) {
			var (
				c           = openUseCore(ctx)
				groups      []channel.Keys
				inputs      = make([]channel.Keys, len(u.inputs))
				prior, live = u.events()
			)
			for i, in := range u.inputs {
				inputs[i] = c.stored(ctx, in.name, telem.Float64T)
				if !in.sessions {
					groups = append(groups, inputs[i])
				}
			}
			write := func(w *framer.Writer, e useEvent) {
				GinkgoHelper()
				if u.inputs[e.input].sessions {
					w = c.openWriter(ctx, "typed", e.at, inputs[e.input])
					defer func() { Expect(w.Close()).To(Succeed()) }()
				}
				Expect(w.Write(framed(w, []telem.Series{
					telem.NewSeriesV(useStamp(e.at)), telem.NewSeriesV(e.value),
				}, inputs[e.input]))).To(BeTrue())
			}
			if len(prior) > 0 {
				first := c.streamKeys(ctx, slices.Concat(inputs...))
				w := c.openWriter(ctx, "prior", prior[0].at, groups...)
				for _, e := range prior {
					write(w, e)
					first.skip(inputs[e.input][0], 1)
				}
				Expect(w.Close()).To(Succeed())
				first.close()
			}
			for _, inner := range u.chain {
				c.calculation(ctx, inner[0], inner[1])
			}
			output := c.calculation(ctx, "use_out", u.expression)
			Expect(MustSucceed(c.creator.CalculationOf(ctx, output.Key())).Primary).
				To(BeNil())
			Expect(MustSucceed(c.cfg.Calculation.Clocks(
				ctx,
				c.node.DB,
				channel.Keys{output.Key()},
			))).To(HaveKeyWithValue(output.Key(), compiler.OwnClock(output.Key())))
			request := make([]channel.Channel, 1, 1+len(u.inputs))
			request[0] = output
			for _, in := range u.inputs {
				request = append(
					request,
					c.calculation(ctx, in.name+"_echo", in.name+" * 1"),
				)
			}
			var (
				s       useStream
				echoed  = make([]int, len(u.inputs))
				sent    = make([]int, len(u.inputs))
				outputs []useOutput
				numbers []telem.Alignment
				from    = live[0].at
			)
			take := func(fr framer.Frame) {
				for i, ch := range request[1:] {
					echoed[i] += len(outputsOf(fr, ch, nil))
				}
				inFrame := numbersOf(fr, output, nil)
				for i, o := range outputsOf(fr, output, nil) {
					// A later stream can still get the last frames from before it.
					if o.stamp >= from {
						outputs = append(outputs, o)
						numbers = append(numbers, inFrame[i])
					}
				}
			}
			if !later {
				s = c.stream(ctx, request...)
			}
			w := c.openWriter(ctx, "live", from, groups...)
			for _, e := range live {
				if s.close == nil && e.at >= u.later {
					// The samples from before the live read must be stored when it
					// opens.
					MustSucceed2(w.Commit())
					s, from = c.stream(ctx, request...), e.at
				}
				write(w, e)
				if s.close == nil {
					continue
				}
				sent[e.input]++
				for echoed[e.input] < sent[e.input] {
					take(s.next("no echo of %s at %v s", u.inputs[e.input].name, e.at))
				}
			}
			want := u.want(prior, live, from)
			// Live, two samples at one stamp give an output each, the second 1 ns after
			// the first, as each comes in a frame of its own. In history they give one,
			// that of the second sample.
			apart := slices.Clone(live)
			for i := range live[1:] {
				if live[i+1].at == live[i].at {
					apart[i+1].at += 1e-9
				}
			}
			streamed := u.want(prior, apart, from)
			for len(outputs) < len(streamed) {
				take(s.next("%d of %d live outputs", len(outputs), len(streamed)))
			}
			Expect(w.Close()).To(Succeed())
			s.close()
			Expect(want).ToNot(BeEmpty())
			Expect(firstDifference(outputs, streamed)).To(BeEmpty(), "live")
			Expect(firstDifference(
				c.history(ctx, output, from, live[len(live)-1].at),
				want,
			)).To(BeEmpty(), "history")
			c.expectPagesBack(ctx, output, from, want)
			var kept []telem.Alignment
			for i, n := range numbers {
				// The numbers rise in one stretch of the inputs, which a domain names.
				if i > 0 && n.DomainIndex() == numbers[i-1].DomainIndex() {
					Expect(n).To(BeNumerically(">", numbers[i-1]))
				}
				if i+1 == len(streamed) ||
					useStamp(streamed[i+1].stamp) > useStamp(streamed[i].stamp)+1 {
					kept = append(kept, n)
				}
			}
			all := c.storedNumbers(ctx, output)
			Expect(slices.Equal(kept, all[len(all)-len(want):])).
				To(BeTrue(), "the numbers live and in history")
		},
		both("a sensor each minute, first in the text", useCase{
			expression: "sensor + pressure",
			inputs:     []useInput{pressure, minutely},
		}),
		both("a sensor each minute, last in the text", useCase{
			expression: "pressure + sensor",
			inputs:     []useInput{pressure, minutely},
		}),
		both("a later stream 30 s after a sample of a sensor each minute", useCase{
			expression: "pressure + sensor", later: 4030,
			inputs: []useInput{pressure, minutely},
		}),
		both("new channels with no data at the save", useCase{
			expression: "pressure + sensor",
			inputs: []useInput{
				{name: "pressure", scale: 1, live: useEvery(1, 0, 7200)},
				{name: "sensor", scale: 100_000, live: useEvery(60, 0.5, 7200)},
			},
		}),
		both("sensors each hour and each two hours for 10 hours", useCase{
			expression: "hourly + two_hourly + pressure", later: 20_000,
			inputs: []useInput{
				{
					name: "pressure", scale: 1,
					prior: useEvery(10, -1000, -10), live: useEvery(10, 0, 36_000),
				},
				{
					name: "hourly", scale: 100_000,
					prior: useEvery(3600, -14_400.5, -0.5),
					live:  useEvery(3600, 3599.5, 36_000),
				},
				{
					name: "two_hourly", scale: 10_000_000,
					prior: useEvery(7200, -14_400.5, -0.5),
					live:  useEvery(7200, 7199.5, 36_000),
				},
			},
		}),
		both("one value typed in before the save", useCase{
			expression: "pressure + typed",
			inputs: []useInput{
				pressure, {name: "typed", scale: 100_000, prior: []float64{-50.5}},
			},
		}),
		both("a valve that sends its state on each change", useCase{
			expression: "pressure + valve",
			inputs: []useInput{pressure, {
				name: "valve", scale: 100_000,
				prior: []float64{-96.5, -90.5, -52.5, -51.5, -49.5, -3.5},
				live:  []float64{30.5, 31.5, 150.5, 2000.5, 2003.5},
			}},
		}),
		both("a sensor that stops for 30 minutes and comes back", useCase{
			expression: "pressure + sensor",
			inputs: []useInput{pressure, {
				name: "sensor", scale: 100_000, prior: useEvery(60, -300.5, -0.5),
				live: append(
					useEvery(60, 59.5, 1800),
					useEvery(60, 3599.5, 7200)...,
				),
			}},
		}),
		both("an offset set once while live", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure, offset(600.5)},
		}),
		both("an offset set twice, 10 s apart", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure, offset(600.5, 610.5)},
		}),
		both("an offset set 3 times, 10 s apart", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure, offset(600.5, 610.5, 620.5)},
		}),
		both("an offset set 20 times, 10 s apart", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure, offset(useEvery(10, 600.5, 790.5)...)},
		}),
		both("a setpoint tuned 8 times in a minute", useCase{
			expression: "pressure + offset",
			inputs: []useInput{pressure, offset(
				600.5, 604.5, 613.5, 615.5, 627.5, 640.5, 644.5, 659.5,
			)},
		}),
		both("a valve cycled 20 times, 3 s open and 3 s closed", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure, offset(useEvery(3, 600.5, 717.5)...)},
		}),
		both("three sensors at 10 Hz, of which one dies", useCase{
			expression: "s1 + s2 + s3", later: 200,
			inputs: []useInput{
				{
					name: "s1", scale: 1,
					prior: useEvery(0.1, -10, -0.1), live: useEvery(0.1, 0, 300),
				},
				{
					name: "s2", scale: 10_000,
					prior: useEvery(0.1, -9.95, -0.05), live: useEvery(0.1, 0.05, 300),
				},
				{
					name: "s3", scale: 100_000_000,
					prior: useEvery(0.1, -9.97, -0.07), live: useEvery(0.1, 0.03, 10),
				},
			},
		}),
		both("a calculation of an offset set once, read by another one", useCase{
			expression: "pressure + doubled",
			chain:      [][2]string{{"doubled", "offset * 2"}},
			inputs:     []useInput{pressure, offset(600.5)},
			value:      func(in []float64) float64 { return in[0] + 2*in[1] },
		}),
		both("a calculation of an offset set once, read through two others", useCase{
			expression: "pressure + more",
			chain: [][2]string{
				{"doubled", "offset * 2"}, {"more", "doubled + 1"},
			},
			inputs: []useInput{pressure, offset(600.5)},
			value:  func(in []float64) float64 { return in[0] + 2*in[1] + 1 },
		}),
		both("a calculation of two quiet inputs, read by another one", useCase{
			expression: "pressure + both",
			chain:      [][2]string{{"both", "offset * 2 + trim"}},
			inputs: []useInput{
				pressure, offset(600.5),
				{name: "trim", scale: 0.25, live: []float64{700.5, 900.5}},
			},
			value: func(in []float64) float64 { return in[0] + 2*in[1] + in[2] },
		}),
		both("a calculation of an offset typed in sessions of its own", useCase{
			expression: "pressure + doubled",
			chain:      [][2]string{{"doubled", "offset * 2"}},
			inputs: []useInput{pressure, {
				name: "offset", scale: 100_000, sessions: true,
				live: []float64{600.5, 610.5, 1700.5, 5200.5},
			}},
			value: func(in []float64) float64 { return in[0] + 2*in[1] },
		}),
	)
})

// A running operation with no window starts with the stream, so it has no value until
// the first new sample of its input.
var _ = Describe("Check: a later stream of a running operation", func() {
	DescribeTable("Should give no output until the input sends a sample",
		func(
			ctx SpecContext,
			expression string,
			operations ...calculation.Operation,
		) {
			c := openUseCore(ctx)
			pressure := c.stored(ctx, "pressure", telem.Float64T)
			offset := c.stored(ctx, "offset", telem.Float64T)
			MustSucceed(c.creator.Create(ctx, calctestutil.Calculation{
				Handle: "running", Expression: expression, Operations: operations,
			}))
			output := c.calculation(ctx, "use_out", "pressure + running")
			echo := c.calculation(ctx, "echo", "pressure * 1")
			w := c.openWriter(ctx, "live", 0, pressure, offset)
			write := func(group channel.Keys, at, value float64) {
				GinkgoHelper()
				Expect(w.Write(framed(w, []telem.Series{
					telem.NewSeriesV(useStamp(at)), telem.NewSeriesV(value),
				}, group))).To(BeTrue())
			}
			first := c.streamKeys(ctx, pressure)
			write(offset, 0, 1000)
			write(pressure, 1, 1)
			MustSucceed2(w.Commit())
			first.skip(pressure[0], 1)
			first.close()
			s := c.stream(ctx, output, echo)
			var got []useOutput
			pass := func(at float64) {
				GinkgoHelper()
				write(pressure, at, at)
				for echoed := 0; echoed == 0; {
					fr := s.next("no echo at %v s", at)
					echoed = len(outputsOf(fr, echo, nil))
					got = outputsOf(fr, output, got)
				}
			}
			for at := 2.0; at < 10; at++ {
				pass(at)
			}
			Expect(got).To(BeEmpty())
			write(offset, 10.5, 3000)
			pass(11)
			pass(12)
			for len(got) < 3 {
				got = outputsOf(s.next("%d of 3 outputs", len(got)), output, got)
			}
			Expect(got).To(Equal([]useOutput{{10.5, 3009}, {11, 3011}, {12, 3012}}))
			Expect(w.Close()).To(Succeed())
			s.close()
		},
		Entry("an average", "return offset",
			calculation.Operation{Variant: calculation.AvgOperation{}}),
		Entry("a minimum", "return offset",
			calculation.Operation{Variant: calculation.MinOperation{}}),
		Entry("a maximum", "return offset",
			calculation.Operation{Variant: calculation.MaxOperation{}}),
		Entry("a stateful variable",
			"total f64 $= 0\ntotal = total + offset\nreturn total"),
	)

	// An average with a window gives one value for each window of a batch: live for
	// each sample, and in history for each page. So the averages of two reads differ,
	// but in each read the sum has the newest pressure and the newest average of that
	// read.
	DescribeTable("Should load an average with a window at the open", func(
		ctx SpecContext,
		quietFrom float64,
	) {
		const (
			opens = 205.0
			last  = 400.0
			// loaded is the average at the open. Its window starts at 200 s and holds
			// one sample.
			loaded = 200_000.0
		)
		c := openUseCore(ctx)
		pressure := c.stored(ctx, "pressure", telem.Float64T)
		offset := c.stored(ctx, "offset", telem.Float64T)
		average := MustSucceed(c.creator.Create(ctx, calctestutil.Calculation{
			Handle: "average", Expression: "return offset",
			Operations: []calculation.Operation{{
				Variant: calculation.AvgOperation{
					Duration: new(telem.Minute),
				},
			}},
		}))
		output := c.calculation(ctx, "use_out", "pressure + average")
		w := c.openWriter(ctx, "live", 0, pressure, offset)
		write := func(group channel.Keys, at, value float64) {
			GinkgoHelper()
			Expect(w.Write(framed(w, []telem.Series{
				telem.NewSeriesV(useStamp(at)), telem.NewSeriesV(value),
			}, group))).To(BeTrue())
		}
		var (
			s             useStream
			got, averages []useOutput
			sent          []float64
			first         = c.streamKeys(ctx, pressure)
		)
		for at := 0.0; at <= last; at++ {
			if at == opens {
				MustSucceed2(w.Commit())
				first.close()
				s = c.stream(ctx, output, average)
			}
			if at < quietFrom && math.Mod(at, 10) == 0 {
				write(offset, at, 1000*at)
				if at >= opens {
					sent = append(sent, at)
				}
			}
			write(pressure, at+0.5, at)
			if at < opens {
				first.skip(pressure[0], 1)
			}
			for at >= opens && (len(got) == 0 || got[len(got)-1].stamp < at+0.5) {
				fr := s.next("no output at %v s", at+0.5)
				got = outputsOf(fr, output, got)
				averages = outputsOf(fr, average, averages)
			}
		}
		MustSucceed2(w.Commit())
		Expect(w.Close()).To(Succeed())
		s.close()
		// sums returns the outputs from the open on in a read that gave averages.
		sums := func(averages []useOutput) (want []useOutput) {
			held, next := loaded, 0
			for at := opens; at <= last; at++ {
				for ; next < len(averages) && averages[next].stamp <= at+0.5; next++ {
					if held = averages[next].value; averages[next].stamp >= opens {
						want = append(want, useOutput{
							averages[next].stamp, at - 1 + held,
						})
					}
				}
				want = append(want, useOutput{at + 0.5, at + held})
			}
			return want
		}
		stamps := make([]float64, 0, len(averages))
		for _, a := range averages {
			stamps = append(stamps, a.stamp)
		}
		Expect(slices.Equal(stamps, sent)).To(BeTrue(), "live averages at %v", stamps)
		Expect(firstDifference(got, sums(averages))).To(BeEmpty(), "live")
		var stored, storedAverages []useOutput
		it := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
			Keys: useRequest(output, average),
			Bounds: telem.TimeRange{
				Start: useStamp(0), End: useStamp(last+0.5) + 1,
			},
		}))
		for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; {
			stored = outputsOf(it.Value(), output, stored)
			storedAverages = outputsOf(it.Value(), average, storedAverages)
			ok = it.Next(framer.IteratorAutoSpan)
		}
		Expect(it.Error()).To(Succeed())
		Expect(it.Close()).To(Succeed())
		Expect(storedAverages).ToNot(BeEmpty())
		stored = slices.DeleteFunc(stored, func(o useOutput) bool {
			return o.stamp < opens
		})
		Expect(firstDifference(stored, sums(storedAverages))).To(BeEmpty(), "history")
		if quietFrom <= opens {
			Expect(firstDifference(got, stored)).
				To(BeEmpty(), "live and history of a quiet input")
		}
	},
		Entry("of an input that is quiet since before the open", 205.0),
		Entry("of an input that goes on", 1000.0),
	)
})

// A held value from the first session of a channel lasts through a change of the
// channel's data type, a change of its writer, and a restart of the Core.
var _ = Describe("Check: a value held for the whole life of a rig", Ordered, func() {
	var store storagetestutil.Layer
	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		// A key from here on names no channel, as one that the Core leases.
		next := cesium.ChannelKey(1<<20 | 1<<19)
		store = DeferClose(storagetestutil.OpenLayer(
			context.Background(),
			storage.LayerConfig{
				ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
					keys := make([]cesium.ChannelKey, n)
					for i := range keys {
						keys[i] = next
						next++
					}
					return keys, nil
				},
			},
		))
	})
	// step writes one pressure sample at each second with a writer of its own, and
	// expects an output with the offset of 1000 on top at each, live.
	step := func(
		ctx context.Context,
		c *useCore,
		s useStream,
		output channel.Channel,
		subject string,
		seconds []float64,
	) {
		GinkgoHelper()
		pressure := channel.Keys{c.named(ctx, channel.MatchHandles("pressure")).Key()}
		w := c.openWriter(ctx, subject, seconds[0], pressure)
		var got []useOutput
		want := make([]useOutput, 0, len(seconds))
		for _, at := range seconds {
			want = append(want, useOutput{at, at + 1000})
			Expect(w.Write(framed(w, []telem.Series{
				telem.NewSeriesV(useStamp(at)), telem.NewSeriesV(at),
			}, pressure))).To(BeTrue())
			for len(got) < len(want) {
				got = outputsOf(s.next("no output at %v s", at), output, got)
			}
		}
		Expect(got).To(Equal(want))
		Expect(w.Close()).To(Succeed())
	}
	setType := func(ctx context.Context, c *useCore, dt telem.DataType) {
		GinkgoHelper()
		offset := c.named(ctx, channel.MatchHandles("offset"))
		Expect(c.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return c.cfg.Channel.NewWriter(tx).ChangeDataType(ctx, offset.Key(), dt)
		})).To(Succeed())
	}

	It("Should hold it for a new writer and a new data type", func(ctx SpecContext) {
		c := openUseCore(ctx, distribution.LayerConfig{Storage: store.Layer})
		c.stored(ctx, "pressure", telem.Float64T)
		offset := c.stored(ctx, "offset", telem.Int32T)
		output := c.calculation(ctx, "use_out", "pressure + f64(offset)")
		w := c.openWriter(ctx, "operator", 0, offset)
		Expect(w.Write(framed(w, []telem.Series{
			telem.NewSeriesV(useStamp(0)), telem.NewSeriesV[int32](1000),
		}, offset))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		s := c.stream(ctx, output)
		step(ctx, c, s, output, "first", useEvery(1, 1, 20))
		step(ctx, c, s, output, "second", useEvery(1, 1000, 1020))
		s.close()
		setType(ctx, c, telem.Float64T)
		s = c.stream(ctx, output)
		step(ctx, c, s, output, "first", useEvery(1, 2000, 2020))
		s.close()
		Expect(c.history(ctx, output, 2005, 2006)).
			To(Equal([]useOutput{{2005, 3005}, {2006, 3006}}))
	}, SpecTimeout(2*time.Minute))

	It("Should hold it after a restart", func(ctx SpecContext) {
		c := openUseCore(ctx, distribution.LayerConfig{Storage: store.Layer})
		output := c.named(ctx, channel.MatchHandles("use_out"))
		s := c.stream(ctx, output)
		step(ctx, c, s, output, "first", useEvery(1, 90_000, 90_020))
		s.close()
		seconds := slices.Concat(
			useEvery(1, 1, 20),
			useEvery(1, 1000, 1020),
			useEvery(1, 2000, 2020),
			useEvery(1, 90_000, 90_020),
		)
		want := make([]useOutput, 0, len(seconds))
		for _, at := range seconds {
			want = append(want, useOutput{at, at + 1000})
		}
		Expect(c.history(ctx, output, 0, 90_020)).To(Equal(want))
	}, SpecTimeout(2*time.Minute))
})

// An echo, a calculation of the timing input alone, tells which stamps a live read got.
// On a slow host the frames can stop for more than 1.5 s. Pressure then counts as
// stopped, so the last sample of flow before the pause gives one output, live only.
var _ = Describe("Check: a calculation opened while its inputs stream", func() {
	DescribeTable("Should give an output at each stamp from the first on, equal to "+
		"history",
		func(ctx SpecContext, frameSize int, step telem.TimeSpan, together bool) {
			c := openUseCore(ctx)
			var (
				pressure = c.stored(ctx, "pressure", telem.Float64T)
				flow     = c.stored(ctx, "flow", telem.Float64T)
				output   = c.calculation(ctx, "use_out", "pressure + flow * 1000000")
				echo     = c.calculation(ctx, "echo", "pressure * 1")
				w        = c.openWriter(ctx, "rig", 0, pressure, flow)
				next     int
			)
			sinceOrigin := func(o useOutput) telem.TimeSpan {
				return telem.TimeSpan(useStamp(o.stamp) - useOrigin)
			}
			// write sends one frame. The samples of flow lie half a step after those
			// of pressure.
			write := func() {
				GinkgoHelper()
				var (
					stamps = make([]telem.TimeStamp, 0, frameSize)
					late   = make([]telem.TimeStamp, 0, frameSize)
					values = make([]float64, 0, frameSize)
				)
				for range frameSize {
					at := useOrigin.Add(step * telem.TimeSpan(next))
					stamps = append(stamps, at)
					late = append(late, at.Add(step/2))
					values = append(values, float64(next))
					next++
				}
				a := []telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)}
				b := []telem.Series{telem.NewSeries(late), telem.NewSeries(values)}
				if together {
					Expect(w.Write(framed(w, slices.Concat(a, b), pressure, flow))).
						To(BeTrue())
					return
				}
				Expect(w.Write(framed(w, b, flow))).To(BeTrue())
				Expect(w.Write(framed(w, a, pressure))).To(BeTrue())
			}
			// At the first stamps of all, flow has no value yet, and then no input
			// leads, so the outputs differ from the echoes.
			first := c.streamKeys(ctx, pressure)
			for range 3 {
				write()
			}
			first.skip(pressure[0], 3*frameSize)
			first.close()
			for open := range 25 {
				// The frames of the writer go on while the read opens.
				var (
					stop = make(chan struct{})
					done = make(chan struct{})
				)
				go func() {
					defer GinkgoRecover()
					defer close(done)
					for {
						select {
						case <-stop:
							return
						default:
							write()
							time.Sleep(2 * time.Millisecond)
						}
					}
				}()
				stopWriter := sync.OnceFunc(func() { close(stop) })
				// A spec that fails must stop the writer before the Core closes.
				DeferCleanup(func(ctx SpecContext) {
					stopWriter()
					Eventually(ctx, done).Should(BeClosed())
				}, NodeTimeout(time.Minute))
				opened := time.Now()
				s := c.stream(ctx, output, echo)
				stopWriter()
				Eventually(ctx, done).Should(BeClosed())
				// The writer is faster than the calculations, so a set number of frames
				// after the open bounds what the read must catch up on.
				for range 4 {
					write()
				}
				var got, paused, echoed []useOutput
				last := useSeconds(useOrigin.Add(step * telem.TimeSpan(next-1)))
				// Only stamps end the read, so a lost output fails a comparison.
				reached := func(outputs []useOutput) bool {
					return len(outputs) > 0 && outputs[len(outputs)-1].stamp >= last
				}
				for !reached(got) || !reached(echoed) {
					var res framer.StreamerResponse
					Eventually(ctx, s.responses).Should(
						Receive(&res),
						"open %d: %d outputs, %d echoes",
						open, len(got), len(echoed),
					)
					got = outputsOf(res.Frame, output, got)
					// Only a pause gives an output at a stamp of flow. It lies half a
					// step after one of pressure.
					got = slices.DeleteFunc(got, func(o useOutput) bool {
						if sinceOrigin(o)%step != step/2 {
							return false
						}
						paused = append(paused, o)
						return true
					})
					echoed = outputsOf(res.Frame, echo, echoed)
				}
				s.close()
				MustSucceed2(w.Commit())
				stampsOf := func(outputs []useOutput) []float64 {
					stamps := make([]float64, len(outputs))
					for i, o := range outputs {
						stamps[i] = o.stamp
					}
					return stamps
				}
				Expect(stampsOf(got)).To(Equal(stampsOf(echoed)), "open %d", open)
				// Each output of a pause takes a pause of its own.
				Expect(len(paused)).To(
					BeNumerically(
						"<=",
						int(time.Since(opened)/(1500*time.Millisecond)),
					),
					"open %d: %v", open, paused,
				)
				for _, o := range paused {
					n := int(sinceOrigin(o) / step)
					Expect((n+1)%frameSize).To(
						BeZero(), "open %d: %v is inside a frame", open, o,
					)
					Expect(o.value).To(Equal(float64(n)*1_000_001), "open %d", open)
				}
				Expect(got).To(Equal(c.history(ctx, output, got[0].stamp, last)),
					"open %d", open)
			}
			Expect(w.Close()).To(Succeed())
		},
		Entry("1000 samples per frame, both inputs in one frame",
			SpecTimeout(5*time.Minute), 1000, telem.Millisecond*2, true),
		Entry("1000 samples per frame, each input in its own frame",
			SpecTimeout(5*time.Minute), 1000, telem.Millisecond*2, false),
		Entry("20,000 samples per frame, both inputs in one frame",
			SpecTimeout(5*time.Minute), 20_000, telem.Millisecond*2, true),
		Entry("one sample per frame",
			SpecTimeout(5*time.Minute), 1, telem.Millisecond*10, true),
	)

	// Two programs each send one input, or one sends both, and all of them pause for
	// longer than an input takes to stop. pair is what they send again and again. Live
	// can differ from history only within the frame that the pause cuts and the last
	// sample of flow before it, by at most cut outputs. Pressure leads and waits for no
	// other input, so when it comes first, live holds the value of flow from the frame
	// before, and only the stamps are equal.
	DescribeTable("Should equal history across a pause of both inputs",
		func(ctx SpecContext, frameSize int, pair string, stampsPause bool, cut int) {
			const step = 4 * telem.Millisecond
			var (
				c        = openUseCore(ctx)
				pressure = c.stored(ctx, "pressure", telem.Float64T)
				flow     = c.stored(ctx, "flow", telem.Float64T)
				output   = c.calculation(ctx, "use_out", "pressure + flow * 1000")
				w        = c.openWriter(ctx, "rig", 0, pressure, flow)
				s        = c.stream(ctx, output)
				mu       sync.Mutex
				got      []useOutput
				read     = make(chan struct{})
				next     int
			)
			go func() {
				defer GinkgoRecover()
				defer close(read)
				for res := range s.responses {
					mu.Lock()
					got = outputsOf(res.Frame, output, got)
					mu.Unlock()
				}
			}()
			// send writes pair once and waits at its "|". Flow lies half a step after
			// pressure.
			send := func(wait time.Duration) {
				GinkgoHelper()
				var (
					stamps = make([]telem.TimeStamp, frameSize)
					late   = make([]telem.TimeStamp, frameSize)
					values = make([]float64, frameSize)
				)
				for i := range frameSize {
					stamps[i] = useOrigin.Add(step * telem.TimeSpan(next+i))
					late[i] = stamps[i].Add(step / 2)
					values[i] = float64((next + i) % 1000)
				}
				a := []telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)}
				b := []telem.Series{telem.NewSeries(late), telem.NewSeries(values)}
				for _, part := range pair {
					fr := framed(w, a, pressure)
					switch part {
					case '|':
						time.Sleep(wait)
						continue
					case 'f':
						fr = framed(w, b, flow)
					case 'b':
						fr = framed(w, slices.Concat(a, b), pressure, flow)
					}
					Expect(w.Write(fr)).To(BeTrue())
				}
				next += frameSize
			}
			const pause = 3200 * time.Millisecond
			for range 20 {
				send(20 * time.Millisecond)
			}
			start := useSeconds(useOrigin.Add(step * telem.TimeSpan(next-1)))
			send(pause)
			end := useSeconds(useOrigin.Add(step * telem.TimeSpan(next)))
			if stampsPause {
				next += int(telem.TimeSpan(pause) / step)
			}
			for range 20 {
				send(20 * time.Millisecond)
			}
			last := useSeconds(useOrigin.Add(step * telem.TimeSpan(next-1)))
			Eventually(func(g Gomega) {
				mu.Lock()
				defer mu.Unlock()
				g.Expect(got).ToNot(BeEmpty())
				g.Expect(got[len(got)-1].stamp).To(BeNumerically(">=", last))
			}).WithTimeout(10 * time.Second).Should(Succeed())
			s.close()
			Eventually(read).Should(BeClosed())
			Expect(w.Close()).To(Succeed())
			// The last sample of flow has no pressure after it, so its output can wait.
			got = slices.DeleteFunc(got, func(o useOutput) bool {
				return o.stamp > last
			})
			want := c.history(ctx, output, got[0].stamp, last)
			if strings.HasPrefix(pair, "p") {
				for _, outs := range [][]useOutput{got, want} {
					for i := range outs {
						outs[i].value = 0
					}
				}
			}
			// split returns the outputs before, within, and after the cut frame.
			split := func(outs []useOutput) (before, within, after []useOutput) {
				for _, o := range outs {
					switch {
					case o.stamp < start:
						before = append(before, o)
					case o.stamp < end:
						within = append(within, o)
					default:
						after = append(after, o)
					}
				}
				return before, within, after
			}
			// firstDifference returns the first few outputs from where a and b differ.
			firstDifference := func(a, b []useOutput) (x, y []useOutput) {
				at := 0
				for at < min(len(a), len(b)) && a[at] == b[at] {
					at++
				}
				return a[at:min(at+3, len(a))], b[at:min(at+3, len(b))]
			}
			// notIn returns the outputs of a that b does not hold.
			notIn := func(a, b []useOutput) []useOutput {
				held := set.New(b...)
				return slices.DeleteFunc(slices.Clone(a), held.Contains)
			}
			liveBefore, live, liveAfter := split(got)
			wantBefore, stored, wantAfter := split(want)
			extra, missing := notIn(live, stored), notIn(stored, live)
			x, y := firstDifference(liveBefore, wantBefore)
			Expect(x).To(Equal(y), "before the pause")
			x, y = firstDifference(liveAfter, wantAfter)
			Expect(x).To(Equal(y), "after the pause")
			Expect(len(extra)).To(BeNumerically("<=", cut), "extra")
			Expect(len(missing)).To(BeNumerically("<=", cut), "missing")
		},
		Entry("both in one frame", 50, "b|", false, 1),
		Entry("flow first", 50, "fp|", false, 1),
		Entry("pressure first", 50, "pf|", false, 1),
		Entry("the pause after flow, pressure back first", 50, "f|p", false, 51),
		Entry("the pause after pressure, flow back first", 50, "p|f", false, 50),
		Entry("both in one frame, a pause in the stamps", 50, "b|", true, 1),
		Entry("flow first, a pause in the stamps", 50, "fp|", true, 1),
		Entry("pressure first, a pause in the stamps", 50, "pf|", true, 1),
		Entry("both in one frame of 20,000 samples", 20_000, "b|", false, 1),
	)

	// The Core stores a frame before it streams it, so a calculation that takes a frame
	// of this size finds more stored samples than one read of an input returns.
	DescribeTable("Should give the first output of a frame of 70,000 samples", func(
		ctx SpecContext,
		calculated bool,
	) {
		const frameSize = 70_000
		c := openUseCore(ctx)
		var (
			pressure = c.stored(ctx, "pressure", telem.Float64T)
			flow     = c.stored(ctx, "flow", telem.Float64T)
			w        = c.openWriter(ctx, "rig", 0, pressure, flow)
			input    = "flow"
		)
		if calculated {
			input = "same"
			c.calculation(ctx, input, "flow * 1")
		}
		output := c.calculation(ctx, "use_out", "pressure + "+input+" * 1000000")
		// write sends count samples from sample from on. The samples of flow lie half
		// a step after those of pressure.
		write := func(from, count int) {
			GinkgoHelper()
			var (
				stamps = make([]telem.TimeStamp, count)
				late   = make([]telem.TimeStamp, count)
				values = make([]float64, count)
			)
			for i := range count {
				stamps[i] = useOrigin.Add(
					2 * telem.Millisecond * telem.TimeSpan(from+i),
				)
				late[i] = stamps[i].Add(telem.Millisecond)
				values[i] = float64(from + i)
			}
			Expect(w.Write(framed(w, []telem.Series{
				telem.NewSeries(stamps), telem.NewSeries(values),
				telem.NewSeries(late), telem.NewSeries(values),
			}, pressure, flow))).To(BeTrue())
		}
		first := c.streamKeys(ctx, pressure)
		write(0, 1)
		first.skip(pressure[0], 1)
		first.close()
		s := c.stream(ctx, output)
		write(1, frameSize)
		var got []useOutput
		for len(got) == 0 || got[len(got)-1].stamp < 2*frameSize/1000. {
			got = outputsOf(s.next("%d outputs", len(got)), output, got)
		}
		s.close()
		Expect(w.Close()).To(Succeed())
		Expect(got[0]).To(Equal(useOutput{stamp: 0.002, value: 1}))
		// No input has a pace yet, so the first sample of flow makes an output too.
		Expect(got).To(HaveLen(frameSize + 1))
		Expect(got).To(Equal(c.history(ctx, output, 0.002, 2*frameSize/1000.)))
	},
		Entry("of stored inputs", SpecTimeout(2*time.Minute), false),
		Entry("of a stored and a calculated input",
			SpecTimeout(2*time.Minute), true),
	)
})
