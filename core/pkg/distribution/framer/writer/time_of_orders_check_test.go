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
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// orderSource is one of the two writers of the source, which opens and closes many
// times.
type orderSource struct {
	name string
	keys []cesium.ChannelKey
	auth control.Authority
	w    *writer.Writer
	mode writer.Mode
	// commits is true when the open session commits each write.
	commits bool
	// owed holds the source samples of the open session that no commit holds.
	owed []int64
}

// place is the position of a live sample.
type place struct {
	clock     uint32
	alignment telem.Alignment
}

// order is one random order of the calls of two writers of a source and of a time_of
// writer of it. The source has one sample in each slot, at the second of the slot, and
// the writer with control writes it. The time_of writer writes one value for each slot,
// in order, before or after the sample. The value is the second of the slot.
type order struct {
	db            *testDB
	rng           *rand.Rand
	data, derived cesium.ChannelKey
	sources       [2]*orderSource
	timed         *writer.Writer
	// other is a second channel that the first writer of the source writes, or zero.
	other cesium.ChannelKey
	// partial makes the first writer of the source write only other in some frames, at
	// a second between two slots.
	partial bool
	// slots holds the second of each slot. written counts the written slots, and next
	// is the slot of the next value.
	slots         []int64
	written, next int
	// last is the last second that a writer used.
	last int64
	// sure holds each source sample that a session committed.
	sure []int64
	// accepted holds each value that the time_of writer took, and refusal the error of
	// the first one that it did not take.
	accepted []int64
	refusal  error
	// ahead is true once a value went out before its sample, and lossy once a sample
	// went out that its session did not commit at once.
	ahead, lossy bool
	// liveStamps and liveValues hold the samples that the time_of writer streamed. A
	// reader of its channel alone gets no other stamps.
	liveStamps map[place][]telem.TimeStamp
	liveValues map[place][]int64
	log        []string
}

func (o *order) notef(format string, args ...any) {
	o.log = append(o.log, fmt.Sprintf(format, args...))
}

// leads reports whether src has control of the source.
func (o *order) leads(src *orderSource) bool {
	return !slices.ContainsFunc(o.sources[:], func(s *orderSource) bool {
		return s != src && s.w != nil && s.auth > src.auth
	})
}

func (o *order) open(ctx context.Context, src *orderSource) {
	GinkgoHelper()
	src.mode = writer.ModePersistStream
	if src.name == "live" && o.rng.IntN(2) == 0 {
		src.mode = writer.ModeStreamOnly
	}
	src.commits = o.rng.IntN(3) > 0
	keys := make(channel.Keys, len(src.keys))
	for i, k := range src.keys {
		keys[i] = channel.Key(k)
	}
	cfg := controlConfig(src.name, src.auth, keys...)
	cfg.Mode, cfg.EnableAutoCommit = src.mode, new(src.commits)
	cfg.Start = telem.TimeStamp(o.last+1) * telem.SecondTS
	src.w = MustSucceed(o.db.svc.Open(ctx, cfg))
	o.notef(
		"%s opens at %d, mode %v, commits %t",
		src.name,
		o.last+1,
		src.mode,
		src.commits,
	)
}

func (o *order) close(src *orderSource) {
	GinkgoHelper()
	o.notef("%s closes", src.name)
	Expect(src.w.Close()).To(Succeed())
	src.w, src.owed = nil, nil
}

func (o *order) setAuthority(src *orderSource, auth control.Authority) {
	GinkgoHelper()
	src.auth = auth
	if src.w == nil {
		return
	}
	o.notef("%s goes to %d", src.name, auth)
	Expect(src.w.SetAuthority(writer.Config{
		Authorities: []control.Authority{auth},
	})).To(Succeed())
}

// write writes the sample of the next slot with src, or a refused sample before it.
func (o *order) write(src *orderSource) {
	GinkgoHelper()
	leads, second := o.leads(src), o.slots[o.written]
	if !leads {
		if second = o.last + 1; second >= o.slots[o.written] {
			return
		}
	}
	keys, series := make(channel.Keys, len(src.keys)), []telem.Series{}
	for i, k := range src.keys {
		keys[i], series = channel.Key(k), append(series, telem.NewSeriesV(second))
	}
	o.notef("%s writes %d, control %t", src.name, second, leads)
	Expect(src.w.Write(timedFrame(
		src.w, []telem.TimeStamp{telem.TimeStamp(second)}, keys, series...,
	))).To(Equal(leads), "%v", o.log)
	o.last = second
	if !leads {
		return
	}
	o.written++
	switch {
	case src.mode == writer.ModeStreamOnly:
		o.lossy = true
	case src.commits:
		o.sure = append(o.sure, second)
	default:
		o.lossy, src.owed = true, append(src.owed, second)
	}
}

func (o *order) commit(src *orderSource) {
	GinkgoHelper()
	if src.commits || src.mode == writer.ModeStreamOnly || !o.leads(src) {
		return
	}
	o.notef("%s commits", src.name)
	// A commit after a refused write commits nothing and reports it.
	if _, authorized := MustSucceed2(src.w.Commit()); authorized {
		o.sure, src.owed = append(o.sure, src.owed...), nil
	}
}

// openTimed opens the time_of writer at the last sample of the source, when a commit
// holds it.
func (o *order) openTimed(ctx context.Context) {
	GinkgoHelper()
	at := o.slots[o.written-1]
	if !slices.Contains(o.sure, at) {
		return
	}
	cfg := controlConfig("timed", 200, channel.Key(o.derived))
	cfg.TimeOf, cfg.EnableAutoCommit = channel.Key(o.data), new(true)
	cfg.Start = telem.TimeStamp(at) * telem.SecondTS
	o.notef("timed opens at %d", at)
	o.timed, o.next = MustSucceed(o.db.svc.Open(ctx, cfg)), o.written-1
}

// drain takes the streamed frames, and keeps their samples when keep is true.
func (o *order) drain(keep bool) {
	GinkgoHelper()
	for len(o.db.writes.Outlet()) > 0 {
		var res relay.Response
		Expect(o.db.writes.Outlet()).To(Receive(&res))
		if !keep {
			Expect(res.Frame.Get(channel.Key(o.derived)).Series).To(BeEmpty())
			continue
		}
		o.keep(res.Frame)
	}
}

// keep records the samples of a frame that the time_of writer streamed.
func (o *order) keep(fr frame.Frame) {
	GinkgoHelper()
	for key, series := range fr.Entries() {
		if key == channel.Key(o.derived) {
			for i, v := range series.Unmarshal[int64]() {
				at := place{series.Clock, series.Alignment.AddSamples(uint32(i))}
				o.liveValues[at] = append(o.liveValues[at], v)
			}
			continue
		}
		Expect(series.DataType).To(Equal(telem.TimestampT))
		for i, stamp := range series.Unmarshal[telem.TimeStamp]() {
			at := place{uint32(key), series.Alignment.AddSamples(uint32(i))}
			o.liveStamps[at] = append(o.liveStamps[at], stamp)
		}
	}
}

// liveWrong reports whether a live reader got a value with the stamp of another second,
// or two values at one place.
func (o *order) liveWrong() bool {
	wrong := false
	for at, values := range o.liveValues {
		if len(values) > 1 {
			o.notef("live: the values %v have one place", values)
			wrong = true
		}
		for _, stamp := range o.liveStamps[at] {
			if stamp != telem.TimeStamp(values[0])*telem.SecondTS {
				o.notef(
					"live: the value of %d has the stamp %d",
					values[0],
					stamp/telem.SecondTS,
				)
				wrong = true
			}
		}
	}
	return wrong
}

// writeOther writes a sample of the second channel alone, before the next slot.
func (o *order) writeOther(src *orderSource) {
	GinkgoHelper()
	second := o.last + 1
	if second >= o.slots[o.written] {
		return
	}
	other := channel.Key(o.other)
	o.notef("%s writes only the second channel at %d", src.name, second)
	Expect(src.w.Write(timedFrame(
		src.w,
		[]telem.TimeStamp{telem.TimeStamp(second)},
		channel.Keys{other},
		telem.NewSeriesV(second),
	))).To(BeTrue(), "%v", o.log)
	o.last = second
}

// writeTimed writes the next value, up to two slots before its sample.
func (o *order) writeTimed() {
	if o.refusal != nil || o.next > o.written+1 {
		return
	}
	value := o.slots[o.next]
	o.notef("timed writes %d", value)
	o.ahead = o.ahead || o.next >= o.written
	o.next++
	o.drain(false)
	_, o.refusal = o.timed.Write(frame.NewUnary(
		channel.Key(o.derived), telem.NewSeriesV(value),
	))
	o.drain(true)
	if o.refusal != nil {
		o.notef("refused")
		return
	}
	o.accepted = append(o.accepted, value)
}

// step makes one random call.
func (o *order) step(ctx context.Context) {
	GinkgoHelper()
	src := o.sources[o.rng.IntN(2)]
	switch pick := o.rng.IntN(20); {
	case pick < 2:
		o.setAuthority(o.sources[1], []control.Authority{100, 250}[o.rng.IntN(2)])
	case src.w == nil:
		o.open(ctx, src)
	case pick < 4:
		o.close(src)
	case pick < 6:
		o.commit(src)
	case pick < 13:
		if o.partial && src == o.sources[0] && o.rng.IntN(3) == 0 {
			o.writeOther(src)
			return
		}
		o.write(src)
	case o.timed == nil:
		o.openTimed(ctx)
	default:
		o.writeTimed()
	}
}

// finish closes the writers and returns the faults of the order.
func (o *order) finish(ctx context.Context) []string {
	GinkgoHelper()
	var err error
	if o.timed != nil {
		o.drain(false)
		err = o.timed.Close()
		o.drain(true)
		o.notef("timed closes: %v", err)
	}
	for _, src := range o.sources {
		if src.w != nil {
			o.close(src)
		}
	}
	seconds := func(key cesium.ChannelKey) (values []int64, wrong bool) {
		values = o.db.values(ctx, telem.TimeRangeMax, key)
		stamps := o.db.stamps(ctx, key)
		Expect(stamps).To(HaveLen(len(values)))
		for i, v := range values {
			wrong = wrong || stamps[i] != telem.TimeStamp(v)*telem.SecondTS
		}
		return values, wrong
	}
	source, wrongSource := seconds(o.data)
	stored, wrong := seconds(o.derived)
	o.notef("source %v, stored %v", source, stored)
	var (
		faults  []string
		loss    = len(stored) < len(o.accepted)
		silent  = err == nil && o.refusal == nil
		outcome = map[bool]string{true: "with no error", false: "with an error"}[silent]
	)
	if wrongSource {
		faults = append(faults, "a source sample at a wrong time")
	}
	if !contains(source, o.sure) {
		faults = append(faults, "a committed source sample is lost")
	}
	if o.liveWrong() {
		faults = append(faults, "a wrong live time "+outcome)
	}
	switch {
	case wrong:
		faults = append(faults, "a wrong time "+outcome)
	case loss && silent:
		faults = append(faults, "a drop with no error")
	case !o.ahead && !o.lossy && (loss || !silent):
		faults = append(faults, "a drop of a value whose sample is stored")
	}
	return faults
}

// contains reports whether values holds each of want.
func contains(values, want []int64) bool {
	return !slices.ContainsFunc(want, func(v int64) bool {
		return !slices.Contains(values, v)
	})
}

var _ = Describe("Check: the time of a value in random orders of its source", func() {
	DescribeTable("Should store it at its own second, or report the drop",
		func(ctx SpecContext, pair, partial bool, seed uint64) {
			var (
				faults = map[string]int{}
				first  = map[string]string{}
			)
			for trial := range uint64(500) {
				rng := rand.New(rand.NewPCG(trial, seed))
				db := openTestDB(ctx, fs.NewMem())
				o := &order{
					db:      db,
					rng:     rng,
					data:    db.createStored(ctx, telem.Int64T),
					derived: db.createStored(ctx, telem.Int64T),
					partial: partial,
					last:    9,

					liveStamps: map[place][]telem.TimeStamp{},
					liveValues: map[place][]int64{},
				}
				keys := []cesium.ChannelKey{o.data}
				if pair {
					o.other = db.createStored(ctx, telem.Int64T)
					keys = append(keys, o.other)
				}
				o.sources = [2]*orderSource{
					{name: "source", keys: keys, auth: 200},
					{name: "live", keys: []cesium.ChannelKey{o.data}, auth: 100},
				}
				// Most slots are one step of 10 s apart. A near slot is in the same
				// domain also for a new session, and a far one is not.
				at := int64(10)
				for range 60 {
					o.slots = append(o.slots, at)
					at += []int64{10, 10, 10, 6, 14, 40}[rng.IntN(6)]
				}
				o.open(ctx, o.sources[0])
				o.write(o.sources[0])
				for range 50 {
					o.step(ctx)
				}
				for _, fault := range o.finish(ctx) {
					faults[fault]++
					if old, ok := first[fault]; !ok ||
						len(o.log) < strings.Count(old, ";") {
						first[fault] = fmt.Sprintf(
							"trial %d: %s", trial, strings.Join(o.log, "; "),
						)
					}
				}
			}
			Expect(faults).To(BeEmpty(), "%v", first)
		},
		Entry("one channel", false, false, uint64(1)),
		Entry("a pair of channels", true, false, uint64(2)),
		Entry("a pair with writes of one channel", true, true, uint64(3)),
	)
})
