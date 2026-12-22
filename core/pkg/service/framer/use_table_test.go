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
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// useInput is one input of a rig, with the seconds of its samples from before the save
// of the calculation and from after it. The value of its sample n is scale times n + 1,
// or n % 2 for a valve.
type useInput struct {
	name        string
	valve       bool
	scale       float64
	prior, live []float64
}

type useCase struct {
	expression string
	inputs     []useInput
	// later is when the later stream opens, and end the end of the live samples.
	later float64
	// step is the longest time between two outputs of one stretch.
	step float64
}

type useOutput struct{ sent, stamp, value float64 }

const useOrigin = 100000 * telem.SecondTS

func useStamp(s float64) telem.TimeStamp {
	return useOrigin + telem.TimeStamp(math.Round(s*1000))*telem.TimeStamp(telem.Millisecond)
}

func useSeconds(t telem.TimeStamp) float64 {
	return math.Round(float64(t-useOrigin)/1e6) / 1000
}

func useEvery(step, from, to float64) (seconds []float64) {
	for s := from; s <= to; s += step {
		seconds = append(seconds, s)
	}
	return seconds
}

func useValues(d telem.Series) (values []float64) {
	switch d.DataType {
	case telem.Float64T:
		return d.Unmarshal[float64]()
	case telem.Uint8T:
		for _, v := range d.Unmarshal[uint8]() {
			values = append(values, float64(v))
		}
	default:
		// A bool is one byte.
		Expect(d.DataType.Density()).To(BeEquivalentTo(1), string(d.DataType))
		for _, v := range d.Data {
			values = append(values, float64(v))
		}
	}
	return values
}

var _ = Describe("Use cases of calculations", func() {
	body := func(ctx SpecContext, later bool, u useCase) {
		title := CurrentSpecReport().LeafNodeText
		c := openUseCore(ctx)
		type event struct {
			at    float64
			input int
			value float64
		}
		var (
			keys    channel.Keys
			indexes = make([]channel.Key, len(u.inputs))
			data    = make([]channel.Key, len(u.inputs))
			prior   []event
			live    []event
		)
		for i, in := range u.inputs {
			dt := telem.Float64T
			if in.valve {
				dt = telem.Uint8T
			}
			indexes[i], data[i] = c.stored(ctx, in.name, dt)
			keys = append(keys, indexes[i], data[i])
			n := 0
			add := func(to *[]event, seconds []float64) {
				for _, s := range seconds {
					v := in.scale * float64(n+1)
					if in.valve {
						v = float64((n + 1) % 2)
					}
					*to = append(*to, event{s, i, v})
					n++
				}
			}
			add(&prior, in.prior)
			add(&live, in.live)
		}
		order := func(a, b event) int { return cmp.Compare(a.at, b.at) }
		slices.SortStableFunc(prior, order)
		slices.SortStableFunc(live, order)
		write := func(w *framer.Writer, e event) {
			GinkgoHelper()
			value := telem.NewSeriesV(e.value)
			if u.inputs[e.input].valve {
				value = telem.NewSeriesV(uint8(e.value))
			}
			Expect(w.Write(frame.NewMulti(
				channel.Keys{indexes[e.input], data[e.input]},
				[]telem.Series{telem.NewSeriesV(useStamp(e.at)), value},
			))).To(BeTrue())
		}
		openWriter := func(at float64) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(c.svc.OpenWriter(ctx, framer.WriterConfig{
				Start: useStamp(at), Keys: keys, ControlSubject: testUseSubject,
			}))
		}
		if len(prior) > 0 {
			w := openWriter(prior[0].at)
			for _, e := range prior {
				write(w, e)
			}
			Expect(w.Close()).To(Succeed())
		}
		var (
			outType = telem.Float64T
			request channel.Keys
			echo    = make([]channel.Channel, len(u.inputs))
		)
		if u.inputs[0].valve {
			outType = telem.Uint8T
		}
		calc, primary := c.calc(ctx, "use_out", u.expression, outType)
		request = append(request, useKeys(calc)...)
		history := slices.Clone(request)
		for i, in := range u.inputs {
			dt := telem.Float64T
			if in.valve {
				dt = telem.Uint8T
			}
			echo[i], _ = c.calc(ctx, in.name+"_echo", in.name+" * 1", dt)
			request = append(request, echo[i].Key())
		}
		var (
			outlet  confluence.Outlet[framer.StreamerResponse]
			end     func()
			opened  bool
			echoed  = make([]int, len(u.inputs))
			sent    = make([]int, len(u.inputs))
			now     float64
			outputs []useOutput
		)
		take := func(res framer.StreamerResponse) {
			for i, ch := range echo {
				for _, s := range res.Frame.Get(ch.Key()).Series {
					echoed[i] += int(s.Len())
				}
			}
			for n, d := range res.Frame.Get(calc.Key()).Series {
				stamps := useStampsOf(res.Frame, calc, d, n)
				for k, v := range useValues(d) {
					o := useOutput{sent: now, stamp: math.NaN(), value: v}
					if k < len(stamps) {
						o.stamp = useSeconds(stamps[k])
					}
					outputs = append(outputs, o)
				}
			}
		}
		open := func() {
			GinkgoHelper()
			s := MustSucceed(c.svc.NewStreamer(ctx, framer.StreamerConfig{
				Keys: request, SendOpenAck: true,
			}))
			sCtx, cancel := signal.Isolated()
			inlet, out := useAttach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(out.Outlet()).Should(Receive())
			outlet, opened = out, true
			end = func() {
				inlet.Close()
				for range outlet.Outlet() {
				}
				cancel()
			}
		}
		if !later {
			open()
		}
		w := openWriter(live[0].at)
		var from float64
		for _, e := range live {
			if !opened && e.at >= u.later {
				time.Sleep(300 * time.Millisecond)
				open()
				from = e.at
			}
			now = e.at
			write(w, e)
			if !opened {
				continue
			}
			sent[e.input]++
			for limit := time.After(3 * time.Second); echoed[e.input] < sent[e.input]; {
				select {
				case res := <-outlet.Outlet():
					take(res)
				case <-limit:
					println("USE", title, "| no echo of", u.inputs[e.input].name,
						"at", fmt.Sprint(e.at))
					sent[e.input] = echoed[e.input]
				}
			}
		}
		for idle := false; !idle; {
			select {
			case res := <-outlet.Outlet():
				take(res)
			case <-time.After(300 * time.Millisecond):
				idle = true
			}
		}
		Expect(w.Close()).To(Succeed())
		end()

		var stored []useOutput
		iter := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
			Keys: history,
			Bounds: telem.TimeRange{
				Start: useStamp(from), End: useStamp(live[len(live)-1].at) + 1,
			},
		}))
		for ok := iter.SeekFirst() &&
			iter.Next(framer.IteratorAutoSpan); ok; ok = iter.Next(
			framer.IteratorAutoSpan,
		) {
			fr := iter.Value()
			for n, d := range fr.Get(calc.Key()).Series {
				stamps := useStampsOf(fr, calc, d, n)
				for k, v := range useValues(d) {
					o := useOutput{sent: math.NaN(), stamp: math.NaN(), value: v}
					if k < len(stamps) {
						o.stamp = useSeconds(stamps[k])
						o.sent = o.stamp
					}
					stored = append(stored, o)
				}
			}
		}
		readErr := iter.Error()
		Expect(iter.Close()).To(Succeed())

		all := append(slices.Clone(prior), live...)
		newest := func(at float64) (values []float64) {
			values = make([]float64, len(u.inputs))
			for i := range values {
				values[i] = math.NaN()
			}
			for _, e := range all {
				if e.at > at {
					break
				}
				values[e.input] = e.value
			}
			return values
		}
		describe := func(kind string, got []useOutput) {
			var (
				stretches []string
				differ    int
				first     string
				start     int
			)
			for i, o := range got {
				values := newest(o.sent)
				want := 0.0
				for _, v := range values {
					if u.inputs[0].valve {
						want = max(want, v)
					} else {
						want += v
					}
				}
				if math.Abs(want-o.value) > 1e-6 || math.IsNaN(want) {
					if differ == 0 {
						first = fmt.Sprintf(" (first at %v s: %v, the newest give %v)",
							o.sent, o.value, want)
					}
					differ++
				}
				if i+1 == len(got) || math.Abs(got[i+1].sent-o.sent) > u.step {
					stretches = append(stretches, fmt.Sprintf(
						"%v to %v s (%d)", got[start].sent, o.sent, i+1-start,
					))
					start = i + 1
				}
			}
			println("USE", title, "|", kind, "|", len(got), "outputs in",
				len(stretches), "stretches:",
				strings.Join(stretches[:min(len(stretches), 8)], ", "),
				"|", differ, "differ from the newest samples"+first)
		}
		counts := make([]string, len(u.inputs))
		for i, in := range u.inputs {
			n := 0
			for _, e := range live {
				if e.input == i && e.at >= from {
					n++
				}
			}
			counts[i] = fmt.Sprintf("%s %d", in.name, n)
		}
		println("USE", title, "| timed by", primary, "| samples sent:",
			strings.Join(counts, ", "))
		describe("live", outputs)
		describe("history", stored)
		if readErr != nil {
			println("USE", title, "| history error", readErr.Error())
		}
	}

	pressure := func(from, to float64) useInput {
		return useInput{
			name: "pressure", scale: 1,
			prior: useEvery(1, -100, -1), live: useEvery(1, from, to),
		}
	}
	offset := func(seconds ...float64) useInput {
		return useInput{name: "offset", scale: 100000, live: seconds}
	}
	irregular := []float64{600.5, 604.5, 613.5, 615.5, 627.5, 640.5, 644.5, 659.5}
	for _, c := range []struct {
		name string
		useCase
	}{
		{"1a sensor each minute + pressure, sensor first", useCase{
			expression: "sensor + pressure",
			inputs: []useInput{pressure(0, 7200), {
				name: "sensor", scale: 100000,
				prior: useEvery(60, -300.5, -0.5), live: useEvery(60, 59.5, 7200),
			}},
		}},
		{"1b pressure + sensor each minute, pressure first", useCase{
			expression: "pressure + sensor",
			inputs: []useInput{pressure(0, 7200), {
				name: "sensor", scale: 100000,
				prior: useEvery(60, -300.5, -0.5), live: useEvery(60, 59.5, 7200),
			}},
		}},
		{"2a new channels with no data, sensor first", useCase{
			expression: "sensor + pressure",
			inputs: []useInput{
				{name: "pressure", scale: 1, live: useEvery(1, 0, 7200)},
				{name: "sensor", scale: 100000, live: useEvery(60, 0.5, 7200)},
			},
		}},
		{"2b new channels with no data, pressure first", useCase{
			expression: "pressure + sensor",
			inputs: []useInput{
				{name: "pressure", scale: 1, live: useEvery(1, 0, 7200)},
				{name: "sensor", scale: 100000, live: useEvery(60, 0.5, 7200)},
			},
		}},
		{"3 sensors each hour and two hours + pressure each 10 s, 10 h", useCase{
			expression: "hourly + twohourly + pressure", later: 20000, step: 25,
			inputs: []useInput{
				{
					name: "pressure", scale: 1,
					prior: useEvery(10, -1000, -10), live: useEvery(10, 0, 36000),
				},
				{
					name: "hourly", scale: 100000,
					prior: useEvery(3600, -14400.5, -0.5),
					live:  useEvery(3600, 3599.5, 36000),
				},
				{
					name: "twohourly", scale: 10000000,
					prior: useEvery(7200, -14400.5, -0.5),
					live:  useEvery(7200, 7199.5, 36000),
				},
			},
		}},
		{"4 one value typed in before the save", useCase{
			expression: "pressure + typed",
			inputs: []useInput{pressure(0, 7200), {
				name: "typed", scale: 100000, prior: []float64{-50.5},
			}},
		}},
		{"5 valve state on change, irregular", useCase{
			expression: "pressure + valve",
			inputs: []useInput{pressure(0, 7200), {
				name: "valve", scale: 100000,
				prior: []float64{-96.5, -90.5, -52.5, -51.5, -49.5, -3.5},
				live:  []float64{30.5, 31.5, 150.5, 2000.5, 2003.5},
			}},
		}},
		{"6 and 7 sensor each minute stops at 1800 s, comes back at 3600 s", useCase{
			expression: "pressure + sensor",
			inputs: []useInput{pressure(0, 7200), {
				name: "sensor", scale: 100000, prior: useEvery(60, -300.5, -0.5),
				live: append(
					useEvery(60, 59.5, 1800), useEvery(60, 3599.5, 7200)...,
				),
			}},
		}},
		{"8 sensor each minute, see the later stream", useCase{
			expression: "pressure + sensor", later: 4030,
			inputs: []useInput{pressure(0, 7200), {
				name: "sensor", scale: 100000,
				prior: useEvery(60, -300.5, -0.5), live: useEvery(60, 59.5, 7200),
			}},
		}},
		{"a and e offset set once while live", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure(0, 7200), offset(600.5)},
		}},
		{"b offset set twice, 10 s apart", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure(0, 7200), offset(600.5, 610.5)},
		}},
		{"c offset set 3 times, 10 s apart", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure(0, 7200), offset(600.5, 610.5, 620.5)},
		}},
		{"d offset set 20 times, 10 s apart", useCase{
			expression: "pressure + offset",
			inputs: []useInput{
				pressure(0, 7200), offset(useEvery(10, 600.5, 790.5)...),
			},
		}},
		{"f setpoint tuned 8 times in a minute", useCase{
			expression: "pressure + offset",
			inputs:     []useInput{pressure(0, 7200), offset(irregular...)},
		}},
		{"g valve cycled 20 times, 3 s open, 3 s closed", useCase{
			expression: "pressure + offset",
			inputs: []useInput{
				pressure(0, 7200), offset(useEvery(3, 600.5, 717.5)...),
			},
		}},
		{"h1 setpoint + offset, only the offset changes", useCase{
			expression: "setpoint + offset",
			inputs: []useInput{
				{name: "setpoint", scale: 1, prior: []float64{-90, -60, -10}},
				{
					name: "offset", scale: 100000, prior: []float64{-80},
					live: []float64{600, 1300, 5000, 5010},
				},
			},
		}},
		{"h2 setpoint + offset, only the setpoint changes", useCase{
			expression: "setpoint + offset",
			inputs: []useInput{
				{
					name: "setpoint", scale: 1, prior: []float64{-90, -60, -10},
					live: []float64{600, 1300, 5000, 5010},
				},
				{name: "offset", scale: 100000, prior: []float64{-80}},
			},
		}},
		{"i1 valve_a or valve_b, only valve_b moves", useCase{
			expression: "valve_a > 0 or valve_b > 0",
			inputs: []useInput{
				{name: "valve_a", valve: true, prior: []float64{-90, -60, -30, -10}},
				{
					name: "valve_b", valve: true, prior: []float64{-80, -5},
					live: []float64{600, 700, 5000, 5500},
				},
			},
		}},
		{"i2 valve_a or valve_b, only valve_a moves", useCase{
			expression: "valve_a > 0 or valve_b > 0",
			inputs: []useInput{
				{
					name: "valve_a", valve: true, prior: []float64{-90, -60, -30, -10},
					live: []float64{600, 700, 5000, 5500},
				},
				{name: "valve_b", valve: true, prior: []float64{-80, -5}},
			},
		}},
		{"j the timing input stops at 3600 s, the other goes on", useCase{
			expression: "pressure + flow",
			inputs: []useInput{pressure(0, 3600), {
				name: "flow", scale: 100000,
				prior: useEvery(1, -99.5, -0.5), live: useEvery(1, 0.5, 7200),
			}},
		}},
	} {
		u := c.useCase
		if u.later == 0 {
			u.later = 4000
		}
		if u.step == 0 {
			u.step = 2.5
		}
		It(c.name+" [stream open]", SpecTimeout(3*time.Minute), func(ctx SpecContext) {
			body(ctx, false, u)
		})
		It(c.name+" [stream opened later]", SpecTimeout(3*time.Minute),
			func(ctx SpecContext) { body(ctx, true, u) })
	}
})
