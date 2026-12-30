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
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// The channels of a storeSpec. keyA2 takes its time with keyA, and keyV is virtual.
var (
	keyA, keyA2, keyB = channel.NewKey(1, 1), channel.NewKey(1, 2), channel.NewKey(1, 3)
	keyV              = channel.NewKey(1, 4)
	groupA            = channel.Keys{keyA}
	groupAA           = channel.Keys{keyA, keyA2}
	groupB            = channel.Keys{keyB}
)

// storeSpec is a store whose writers a spec plays in steps, each writer by its name.
type storeSpec struct {
	db     *testDB
	disk   *fault.FS
	gates  *Interceptor
	clock  *timetestutil.Clock
	opened map[string]*specWriter
	// streamed holds where each write that went to the relay lies.
	streamed map[channel.Key][]place
}

// specWriter is a writer that a storeSpec opened.
type specWriter struct {
	*writer.Writer
	cfg writer.Config
	// doomed is true when the close of the writer fails.
	doomed bool
}

// place is where the samples of a write of a writer lie on a clock.
type place struct {
	writer string
	clock  channel.Key
	bounds telem.AlignmentBounds
}

func newStoreSpec(ctx context.Context, opts ...cesium.Option) *storeSpec {
	GinkgoHelper()
	s := &storeSpec{
		disk:     MustSucceed(fault.New(fault.Config{})),
		clock:    timetestutil.NewClock(time.Unix(0, 0)),
		opened:   make(map[string]*specWriter),
		streamed: make(map[channel.Key][]place),
	}
	s.gates = Intercept(s.disk)
	s.db = openClockedDB(ctx, s.gates, s.clock, opts...)
	Expect(s.db.CreateChannel(
		ctx,
		storedChannel(keyA),
		storedChannel(keyA2),
		storedChannel(keyB),
		virtualChannel(uint32(keyV)),
	)).To(Succeed())
	return s
}

// open opens a writer that closes when the spec ends.
func (s *storeSpec) open(ctx context.Context, cfg writer.Config) *writer.Writer {
	GinkgoHelper()
	name := cfg.ControlSubject.Name
	w := &specWriter{
		Writer: MustSucceed(s.db.svc.Open(context.WithoutCancel(ctx), cfg)),
		cfg:    cfg,
	}
	DeferCleanup(func() {
		if !w.doomed {
			Expect(within("the close of "+name, w.Close)).To(Succeed())
		}
	})
	s.opened[name] = w
	return w.Writer
}

func (s *storeSpec) close(name string) error {
	GinkgoHelper()
	return within("the close of "+name, s.opened[name].Close)
}

func (s *storeSpec) commit(name string) (end telem.TimeStamp, ok bool, err error) {
	GinkgoHelper()
	err = within("the commit of "+name, func() (err error) {
		end, ok, err = s.opened[name].Commit()
		return err
	})
	return end, ok, err
}

// segmentSync matches each sync of a segment file.
func segmentSync(c *Call) bool {
	return c.Op == OpSync && path.Ext(c.Path) == ".seg"
}

// samples returns the channels of ts that store samples and the time of each write to
// them, as pairs takes it, such as "A 10 11 | 20". A bar parts two domains: a write
// starts one after an end of the domain, or after another writer stored to the channel.
// samples asserts that each sample is at its own time, since its value is its second,
// and that the stored range goes from the first one to right after the last one.
func samples(ctx context.Context, ts *cesium.DB) []string {
	GinkgoHelper()
	out := []string{}
	for i, key := range []channel.Key{keyA, keyA2, keyB} {
		parts := []string{[]string{"A", "A2", "B"}[i]}
		series := MustSucceed(ts.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Series
		var times []telem.TimeStamp
		for j, sr := range series {
			domain := sr.Alignment.DomainIndex()
			if j > 0 && domain != series[j-1].Alignment.DomainIndex() {
				parts = append(parts, "|")
			}
			for _, pair := range lo.Chunk(sr.Unmarshal[int64](), 2) {
				if len(pair) == 2 && pair[0]%10 == 0 && pair[1] == pair[0]+1 {
					parts = append(parts, strconv.FormatInt(pair[0]/10, 10))
				} else {
					parts = append(parts, fmt.Sprint("part of a write ", pair))
				}
				for _, v := range pair {
					times = append(times, telem.TimeStamp(v)*telem.SecondTS)
				}
			}
		}
		if len(times) == 0 {
			continue
		}
		text := strings.Join(parts, " ")
		Expect(storedTimes(ctx, ts, uint32(key))).To(Equal(times), text)
		Expect(series[0].TimeRange.Start.Range(series[len(series)-1].TimeRange.End)).
			To(Equal(times[0].Range(times[len(times)-1]+1)), text)
		out = append(out, text)
	}
	return out
}

// visible returns the samples that a read sees.
func (s *storeSpec) visible(ctx context.Context) []string {
	GinkgoHelper()
	return samples(ctx, s.db.DB)
}

// durable returns the samples that a restart after a crash at this point reads, when
// the disk keeps the synced bytes alone.
func (s *storeSpec) durable(ctx context.Context) (held []string) {
	GinkgoHelper()
	s.restart(ctx, 0, func(ts *cesium.DB) {
		GinkgoHelper()
		held = samples(ctx, ts)
	})
	return held
}

// afterCrash calls check with a DB that restarts after a crash at this point, when the
// disk keeps the synced bytes alone, and when it keeps every written byte. The second
// one still holds the samples that a failed sync lost, which must not come back.
func (s *storeSpec) afterCrash(ctx context.Context, check func(*cesium.DB)) {
	GinkgoHelper()
	s.restart(ctx, 0, check)
	s.restart(ctx, 1, check)
}

// restart calls use with a DB on what a crash at this point leaves, with the share kept
// of the changes that no sync covers.
func (s *storeSpec) restart(
	ctx context.Context,
	kept float64,
	use func(*cesium.DB),
) {
	GinkgoHelper()
	By(fmt.Sprintf("Restarting with %v of the changes that no sync covers", kept))
	probe := MustSucceed(cesium.Open(
		ctx,
		"",
		cesium.WithFS(MustSucceed(s.disk.Crash(
			fault.CrashConfig{DataSurvivalRate: kept, EntrySurvivalRate: kept},
		))),
		cesium.WithIdentity(s.db.Identity().DB),
		cesium.WithLogFileSize(logFileSize),
	))
	defer func() { Expect(probe.Close(ctx)).To(Succeed()) }()
	stop := StartRun(probe.Run)
	defer stop()
	use(probe)
}

// storeStep is a call that a named writer makes, and what the store holds after it.
type storeStep struct {
	text string
	call func(context.Context, *storeSpec)
	held []string
	// synced is what a restart after a crash reads after the step. It is nil when the
	// step does not check it.
	synced []string
}

// holds returns s with the samples of the store after it, in the form of the function
// samples. A step without holds changes no sample, and holds() is an empty store.
func (s storeStep) holds(samples ...string) storeStep {
	s.held = append([]string{}, samples...)
	return s
}

// syncs returns s with the samples that a restart after a crash at its end reads.
func (s storeStep) syncs(samples ...string) storeStep {
	s.synced = append([]string{}, samples...)
	return s
}

// play makes each of steps, and expects read to return what the store holds after it.
func (s *storeSpec) play(
	ctx context.Context,
	read func(context.Context) []string,
	steps ...storeStep,
) {
	GinkgoHelper()
	held := read(ctx)
	for i, step := range steps {
		By(fmt.Sprintf("Step %d: %s", i, step.text))
		step.call(ctx, s)
		if step.held != nil {
			held = step.held
		}
		Expect(read(ctx)).To(Equal(held))
		if step.synced != nil {
			s.afterCrash(ctx, func(ts *cesium.DB) {
				GinkgoHelper()
				Expect(samples(ctx, ts)).To(Equal(step.synced), "after a crash")
			})
		}
		Expect(s.db.writes.Outlet()).ToNot(Receive(), "a frame that no write sent")
	}
}

// groupsConfig returns the configuration of controlConfig on the channels of groups,
// each of which takes its own time, for a writer that starts at 10.
func groupsConfig(
	name string,
	auth control.Authority,
	groups ...channel.Keys,
) writer.Config {
	cfg := controlConfig(name, auth, slices.Concat(groups...)...)
	cfg.TimeGroups = groups
	return from(cfg, 10)
}

// keysConfig returns the configuration of controlConfig on keys, which share one time
// without a time group, for a writer that starts at 10.
func keysConfig(
	name string,
	auth control.Authority,
	keys ...channel.Key,
) writer.Config {
	return from(controlConfig(name, auth, keys...), 10)
}

// persistOnly returns cfg for a writer that streams nothing.
func persistOnly(cfg writer.Config) writer.Config {
	cfg.Mode = writer.ModePersistOnly
	return cfg
}

// from returns cfg for a writer that starts at the time t of a write.
func from(cfg writer.Config, t telem.TimeStamp) writer.Config {
	cfg.Start = at(t)
	return cfg
}

// autoCommits returns cfg for a writer that commits each write and syncs its commits at
// interval.
func autoCommits(cfg writer.Config, interval telem.TimeSpan) writer.Config {
	cfg.EnableAutoCommit, cfg.AutoIndexPersistInterval = new(true), interval
	return cfg
}

// autoHourly returns cfg for a writer that commits each write and syncs its commits
// every hour, so a spec sees no sync of them.
func autoHourly(cfg writer.Config) writer.Config { return autoCommits(cfg, telem.Hour) }

// eio matches the error of a sync that whileSyncsFail fails.
var eio = MatchError(syscall.EIO)

func openStep(cfg writer.Config) storeStep {
	return storeStep{
		text: "open " + cfg.ControlSubject.Name,
		call: func(ctx context.Context, s *storeSpec) {
			GinkgoHelper()
			s.open(ctx, cfg)
		},
	}
}

func closeStep(name string) storeStep {
	return storeStep{text: "close " + name, call: func(
		_ context.Context,
		s *storeSpec,
	) {
		GinkgoHelper()
		Expect(s.close(name)).To(Succeed())
	}}
}

// failedCommit commits, and expects err.
func failedCommit(name string, err types.GomegaMatcher) storeStep {
	return storeStep{text: "commit " + name, call: func(
		_ context.Context,
		s *storeSpec,
	) {
		GinkgoHelper()
		Expect(s.commit(name)).Error().To(err)
	}}
}

// laterFailedCommit commits until a sync in the background fails, whose error err the
// next commit returns.
func laterFailedCommit(name string, err types.GomegaMatcher) storeStep {
	return storeStep{text: "commit " + name + " until it fails", call: func(
		_ context.Context,
		s *storeSpec,
	) {
		GinkgoHelper()
		var got error
		Eventually(func() bool {
			_, _, got = s.commit(name)
			return got != nil
		}, callLimit).Should(BeTrue())
		Expect(got).To(err)
	}}
}

// failedClose closes a writer, and expects err.
func failedClose(name string, err types.GomegaMatcher) storeStep {
	return storeStep{text: "close " + name, call: func(
		_ context.Context,
		s *storeSpec,
	) {
		GinkgoHelper()
		s.opened[name].doomed = true
		Expect(s.close(name)).To(err)
	}}
}

// whileSyncsFail makes each of steps while each sync of a segment file fails with EIO.
// At least one of them has to meet such a sync. It reads no store between them, so
// holds and syncs go on the step that it returns.
func whileSyncsFail(steps ...storeStep) storeStep {
	texts := lo.Map(steps, func(s storeStep, _ int) string { return s.text })
	return storeStep{
		text: strings.Join(texts, ", ") + ", while syncs fail",
		call: func(ctx context.Context, s *storeSpec) {
			GinkgoHelper()
			rule := s.gates.Add(
				segmentSync,
				func(*Call, func() error) error { return syscall.EIO },
			)
			for _, step := range steps {
				step.call(ctx, s)
			}
			rule.Stop()
		},
	}
}

// setStep sets the authority on each of keys, or on every channel with no key.
func setStep(name string, auth control.Authority, keys ...channel.Key) storeStep {
	return storeStep{text: "set " + name, call: func(_ context.Context, s *storeSpec) {
		GinkgoHelper()
		Expect(s.opened[name].SetAuthority(writer.Config{
			Keys:        keys,
			Authorities: []control.Authority{auth},
		})).To(Succeed())
	}}
}

// writeStep writes the pair of t to each of keys, and expects all of them to land.
func writeStep(name string, t telem.TimeStamp, keys ...channel.Key) storeStep {
	return refusedStep(name, t, nil, keys...)
}

// refusedStep writes the pair of t to each of keys, and expects the writer to lack
// control of refused alone.
func refusedStep(
	name string,
	t telem.TimeStamp,
	refused channel.Keys,
	keys ...channel.Key,
) storeStep {
	return refusedSpan(name, refused, keys, t)
}

// spanStep writes the pairs of times to each of keys in one frame, and expects all of
// them to land.
func spanStep(name string, keys channel.Keys, times ...telem.TimeStamp) storeStep {
	return refusedSpan(name, nil, keys, times...)
}

// refusedSpan writes the pairs of times to each of keys in one frame, and expects the
// writer to lack control of refused alone. The one frame that the write sends holds the
// others.
func refusedSpan(
	name string,
	refused, keys channel.Keys,
	times ...telem.TimeStamp,
) storeStep {
	return storeStep{
		text: "write " + name,
		call: func(_ context.Context, s *storeSpec) {
			GinkgoHelper()
			w := s.opened[name]
			stored := lo.Without(keys, keyV)
			fr := pairs(w.Writer, stored, times...)
			if slices.Contains(keys, keyV) {
				fr = fr.Append(keyV, telem.NewSeriesV(int64(times[0])))
			}
			Expect(w.Write(fr)).To(Equal(len(refused) == 0))
			if w.cfg.Mode == writer.ModePersistOnly {
				return
			}
			var res relay.Response
			Expect(s.db.writes.Outlet()).To(Receive(&res))
			landed := lo.Without(keys, refused...)
			if w.cfg.TimeOf != 0 {
				s.expectTimed(name, res.Frame, landed, times)
				return
			}
			Expect(res.Frame.KeysSlice()).To(ConsistOf(
				slices.Concat(landed, clocksOf(w.Writer, lo.Without(landed, keyV))),
			))
			for _, key := range lo.Without(landed, keyV) {
				s.expectPlaced(name, res.Frame, key, pairSeconds(times...)...)
			}
		},
	}
}

// expectPlaced expects fr, a frame that name streamed, to hold the samples of key at
// seconds, whose values are the seconds, beside one series of their times. They lie at
// alignments that no earlier frame of key had, and in a domain that no other clock of
// key has.
func (s *storeSpec) expectPlaced(
	name string,
	fr frame.Frame,
	key channel.Key,
	seconds ...telem.TimeStamp,
) {
	GinkgoHelper()
	Expect(fr.Get(key).Series).To(HaveLen(1))
	series := fr.Get(key).Series[0]
	Expect(series).To(MatchSeriesData(telem.NewSeries(
		lo.Map(seconds, func(t telem.TimeStamp, _ int) int64 { return int64(t) }),
	)))
	clock := s.opened[name].Clocks()[key]
	p := place{writer: name, clock: clock, bounds: series.AlignmentBounds()}
	times := fr.Get(clock).Series
	Expect(times).To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(seconds...))))
	Expect(times[0].AlignmentBounds()).To(Equal(p.bounds))
	for _, q := range s.streamed[key] {
		if p.clock != q.clock {
			Expect(p.bounds.Lower.DomainIndex()).
				ToNot(Equal(q.bounds.Lower.DomainIndex()), "%v and %v", p, q)
		}
	}
	s.notePlace(key, p)
}

// notePlace notes that a write streamed samples of key at p, and expects no earlier one
// to lie there.
func (s *storeSpec) notePlace(key channel.Key, p place) {
	GinkgoHelper()
	for _, q := range s.streamed[key] {
		Expect(p.clock == q.clock &&
			p.bounds.Lower < q.bounds.Upper && q.bounds.Lower < p.bounds.Upper).
			To(BeFalse(), "%v repeats the alignments of %v", p, q)
	}
	s.streamed[key] = append(s.streamed[key], p)
}

// expectTimed expects fr, a frame that name streamed, to hold the pairs of times of
// each of keys, whose data take the stamps of another channel. Its clocks are those
// that the stamps lie on, so the samples of a key can come in several series. Each one
// names its clock and lies beside one series of its times, and the frame holds no other
// times.
func (s *storeSpec) expectTimed(
	name string,
	fr frame.Frame,
	keys channel.Keys,
	times []telem.TimeStamp,
) {
	GinkgoHelper()
	want := lo.Map(
		pairSeconds(times...), func(t telem.TimeStamp, _ int) int64 { return int64(t) },
	)
	clocks := lo.Without(lo.Uniq(fr.KeysSlice()), keys...)
	placed := make(set.Set[place])
	for _, key := range keys {
		var values []int64
		for _, series := range fr.Get(key).Series {
			part := series.Unmarshal[int64]()
			values = append(values, part...)
			stamps := telem.NewSeriesSecondsTSV(lo.Map(
				part,
				func(v int64, _ int) telem.TimeStamp { return telem.TimeStamp(v) },
			)...)
			beside := lo.Filter(clocks, func(clock channel.Key, _ int) bool {
				return slices.ContainsFunc(
					fr.Get(clock).Series,
					func(t telem.Series) bool {
						return t.AlignmentBounds() == series.AlignmentBounds() &&
							slices.Equal(t.Data, stamps.Data)
					},
				)
			})
			Expect(beside).To(HaveLen(1), "the clocks beside %v", part)
			Expect(series.Clock).To(Equal(uint32(beside[0])))
			p := place{writer: name, clock: beside[0], bounds: series.AlignmentBounds()}
			s.notePlace(key, p)
			placed.Add(p)
		}
		Expect(values).To(Equal(want))
	}
	Expect(placed).To(HaveLen(lo.SumBy(clocks, func(clock channel.Key) int {
		return len(fr.Get(clock).Series)
	})))
}

// failedOpen opens a writer, and expects err.
func failedOpen(cfg writer.Config, err types.GomegaMatcher) storeStep {
	return storeStep{
		text: "open " + cfg.ControlSubject.Name,
		call: func(ctx context.Context, s *storeSpec) {
			GinkgoHelper()
			Expect(s.db.svc.Open(ctx, cfg)).Error().To(err)
		},
	}
}

// failedWrite writes the pair of t to each of keys, and expects err.
func failedWrite(
	name string,
	t telem.TimeStamp,
	err types.GomegaMatcher,
	keys ...channel.Key,
) storeStep {
	return failedSpan(name, err, keys, t)
}

// failedSpan writes the pairs of times to each of keys in one frame, and expects err.
func failedSpan(
	name string,
	err types.GomegaMatcher,
	keys channel.Keys,
	times ...telem.TimeStamp,
) storeStep {
	return storeStep{text: "write " + name, call: func(
		_ context.Context,
		s *storeSpec,
	) {
		GinkgoHelper()
		w := s.opened[name]
		w.doomed = true
		Expect(w.Write(pairs(w.Writer, keys, times...))).Error().To(err)
	}}
}

// advanceStep moves the time that the sessions read.
func advanceStep(span telem.TimeSpan) storeStep {
	return storeStep{text: "advance", call: func(_ context.Context, s *storeSpec) {
		s.clock.Advance(span.Duration())
	}}
}

// timesStep writes a sample to keyA at each of seconds, which can fall, and commits.
func timesStep(name string, seconds ...telem.TimeStamp) storeStep {
	return storeStep{
		text: "write and commit " + name,
		call: func(_ context.Context, s *storeSpec) {
			GinkgoHelper()
			w := s.opened[name]
			Expect(w.Write(clockedFrame(w.Writer, groupA, seconds...))).To(BeTrue())
			var res relay.Response
			Expect(s.db.writes.Outlet()).To(Receive(&res))
			s.expectPlaced(name, res.Frame, keyA, seconds...)
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
		},
	}
}

// commitStep commits, and expects the end and the authorization of the answer.
func commitStep(name string, end telem.TimeStamp, authorized bool) storeStep {
	return storeStep{text: "commit " + name, call: func(
		_ context.Context,
		s *storeSpec,
	) {
		GinkgoHelper()
		gotEnd, gotAuthorized := MustSucceed2(s.commit(name))
		Expect(gotEnd).To(Equal(end))
		Expect(gotAuthorized).To(Equal(authorized))
	}}
}

// endStep ends the domains of the clocks of keys, and expects the authorization.
func endStep(name string, authorized bool, keys ...channel.Key) storeStep {
	return storeStep{text: "end " + name, call: func(_ context.Context, s *storeSpec) {
		GinkgoHelper()
		w := s.opened[name]
		Expect(w.EndDomain(clocksOf(w.Writer, keys))).To(Equal(authorized))
	}}
}

// at returns the time of the first sample of the write at t, and after the end of a
// commit whose last samples are of that write.
func at(t telem.TimeStamp) telem.TimeStamp    { return 10 * t * telem.SecondTS }
func after(t telem.TimeStamp) telem.TimeStamp { return at(t) + telem.SecondTS + 1 }

// pairSeconds returns the seconds of the two samples of the write at each of times.
func pairSeconds(times ...telem.TimeStamp) []telem.TimeStamp {
	return lo.FlatMap(times, func(t telem.TimeStamp, _ int) []telem.TimeStamp {
		return []telem.TimeStamp{10 * t, 10*t + 1}
	})
}

// pairs returns a frame for w that holds, for each of times, two samples on each of
// keys, one second apart. The first and the last sample of a write differ, so a spec
// sees a mix of the two.
func pairs(
	w *writer.Writer,
	keys channel.Keys,
	times ...telem.TimeStamp,
) frame.Frame {
	GinkgoHelper()
	return clockedFrame(w, keys, pairSeconds(times...)...)
}

// untimed returns a frame of keyA with no time.
func untimed(*writer.Writer) frame.Frame {
	return frame.NewUnary(keyA, telem.NewSeriesV[int64](11))
}

var _ = Describe("Session", func() {
	var s *storeSpec
	BeforeEach(func(ctx SpecContext) { s = newStoreSpec(ctx) })

	DescribeTable("Should store the samples that landed, and answer each commit, when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"a writer commits twice after a refused write",
			openStep(groupsConfig("w", 5, groupA)),
			writeStep("w", 10, keyA),
			openStep(groupsConfig("x", 6, groupA)),
			refusedStep("w", 11, groupA, keyA),
			closeStep("x"),
			commitStep("w", at(10), false),
			commitStep("w", after(10), true).holds("A 10"),
			writeStep("w", 12, keyA),
			commitStep("w", after(12), true).holds("A 10 12"),
		),
		Entry(
			"a write lands after a refused one",
			openStep(groupsConfig("w", 5, groupA)),
			writeStep("w", 10, keyA),
			openStep(groupsConfig("x", 6, groupA)),
			refusedStep("w", 11, groupA, keyA),
			closeStep("x"),
			writeStep("w", 12, keyA),
			commitStep("w", after(12), false).holds("A 10 12"),
		),
		Entry(
			"a refused write reached one of two groups",
			openStep(groupsConfig("w", 5, groupA, groupB)),
			writeStep("w", 10, keyA, keyB),
			openStep(groupsConfig("x", 6, groupA)),
			refusedStep("w", 11, groupA, keyA, keyB),
			closeStep("x"),
			commitStep("w", after(11), false).holds("B 10 11"),
			commitStep("w", after(11), true).holds("A 10", "B 10 11"),
		),
		Entry(
			"a refused write reached one of two channels of a group",
			openStep(groupsConfig("w", 5, groupAA)),
			writeStep("w", 10, groupAA...),
			openStep(groupsConfig("x", 6, groupA)),
			refusedStep("w", 11, groupA, groupAA...),
			closeStep("x"),
			commitStep("w", after(11), false).holds("A 10", "A2 10 11"),
			commitStep("w", after(11), true),
			writeStep("w", 12, groupAA...),
			commitStep("w", after(12), true).holds("A 10 12", "A2 10 11 12"),
		),
		Entry(
			"the writer never controlled one of two groups",
			openStep(groupsConfig("x", 6, groupA)),
			openStep(groupsConfig("w", 5, groupA, groupB)),
			refusedStep("w", 10, groupA, keyA, keyB),
			commitStep("w", after(10), false).holds("B 10"),
		),
		Entry(
			"another writer takes one of two groups before the commit",
			openStep(groupsConfig("w", 5, groupA, groupB)),
			writeStep("w", 10, keyA, keyB),
			openStep(groupsConfig("x", 6, groupA)),
			commitStep("w", 0, false).holds("B 10"),
			closeStep("x"),
			writeStep("w", 11, keyA, keyB),
			commitStep("w", after(11), true).holds("A 10 11", "B 10 11"),
		),
		Entry(
			"another writer stores to one of two groups for a time",
			openStep(groupsConfig("w", 5, groupA, groupB)),
			writeStep("w", 10, keyA, keyB),
			commitStep("w", after(10), true).holds("A 10", "B 10"),
			openStep(groupsConfig("x", 6, groupA)),
			refusedStep("w", 11, groupA, keyA, keyB),
			writeStep("x", 12, keyA),
			commitStep("x", after(12), true).holds("A 10 | 12", "B 10"),
			commitStep("w", after(11), false).holds("A 10 | 12", "B 10 11"),
			closeStep("x"),
			writeStep("w", 13, keyA, keyB),
			commitStep("w", after(13), true).holds("A 10 | 12 | 13", "B 10 11 13"),
		),
		// The first write of b stores the held sample of a, so a answers its end.
		Entry(
			"another writer commits later samples before the writer takes control back",
			openStep(groupsConfig("a", 5, groupA)),
			openStep(groupsConfig("b", 4, groupA)),
			writeStep("a", 10, keyA),
			setStep("a", 3),
			refusedStep("a", 11, groupA, keyA),
			writeStep("b", 12, keyA).holds("A 10"),
			commitStep("b", after(12), true).holds("A 10 | 12"),
			setStep("a", 5),
			commitStep("a", after(10), false),
			commitStep("a", after(10), true),
			writeStep("a", 13, keyA),
			commitStep("a", after(13), true).holds("A 10 | 12 | 13"),
		),
		Entry(
			"another writer commits later samples of one of two channels of a group",
			openStep(groupsConfig("a", 5, groupAA)),
			openStep(groupsConfig("b", 4, groupA)),
			writeStep("a", 10, groupAA...),
			setStep("a", 3),
			refusedStep("a", 11, groupA, groupAA...),
			writeStep("b", 12, keyA).holds("A 10", "A2 10 11"),
			commitStep("b", after(12), true).holds("A 10 | 12", "A2 10 11"),
			setStep("a", 5),
			commitStep("a", after(11), false),
			commitStep("a", after(11), true),
			writeStep("a", 13, groupAA...),
			commitStep("a", after(13), true).holds("A 10 | 12 | 13", "A2 10 11 13"),
		),
		Entry(
			"another writer controls the virtual channel of a write",
			openStep(controlConfig("x", 9, keyV)),
			openStep(from(controlConfig("w", 5, keyA, keyV), 10)),
			refusedStep("w", 10, channel.Keys{keyV}, keyA, keyV),
			commitStep("w", after(10), false).holds("A 10"),
			commitStep("w", after(10), true),
			closeStep("x"),
			writeStep("w", 11, keyA, keyV),
			commitStep("w", after(11), true).holds("A 10 11"),
		),
		Entry(
			"a write leaves one of two groups out",
			openStep(groupsConfig("w", 5, groupA, groupB)),
			writeStep("w", 10, keyB),
			commitStep("w", after(10), true).holds("B 10"),
		),
		Entry(
			"a writer only streams",
			openStep(streamsOnly(keysConfig("s", 5, groupA...))),
			writeStep("s", 10, keyA),
			commitStep("s", after(10), true),
		),
		Entry(
			"a writer that only streams two groups lacks control of one, then ends one",
			openStep(groupsConfig("w", 6, groupA)),
			openStep(streamsOnly(groupsConfig("s", 5, groupA, groupB))),
			refusedStep("s", 10, groupA, keyA, keyB),
			closeStep("w"),
			writeStep("s", 11, keyA, keyB),
			commitStep("s", after(11), false),
			endStep("s", true, keyA),
			writeStep("s", 12, keyA, keyB),
			commitStep("s", after(12), true),
		),
		Entry(
			"a writer that only streams starts inside stored samples",
			openStep(keysConfig("w", 5, groupA...)),
			writeStep("w", 10, keyA),
			writeStep("w", 11, keyA),
			writeStep("w", 12, keyA),
			commitStep("w", after(12), true).holds("A 10 11 12"),
			closeStep("w"),
			openStep(streamsOnly(from(keysConfig("s", 5, groupA...), 11))),
			writeStep("s", 11, keyA),
			writeStep("s", 20, keyA),
			commitStep("s", after(20), true),
			closeStep("s"),
		),
		Entry(
			"a writer that only streams lacks control, and gets it",
			openStep(groupsConfig("w", 6, groupA)),
			openStep(streamsOnly(groupsConfig("s", 5, groupA))),
			refusedStep("s", 10, groupA, keyA),
			closeStep("w"),
			writeStep("s", 11, keyA),
		),
		Entry(
			"a writer that only streams closes before another stores",
			openStep(streamsOnly(keysConfig("s", 6, groupA...))),
			openStep(keysConfig("w", 5, groupA...)),
			writeStep("s", 10, keyA),
			closeStep("s"),
			writeStep("w", 11, keyA),
			commitStep("w", after(11), true).holds("A 11"),
		),
		Entry(
			"a writer that only streams lowers its authority before another stores",
			openStep(streamsOnly(keysConfig("s", 6, groupA...))),
			openStep(keysConfig("w", 5, groupA...)),
			writeStep("s", 10, keyA),
			setStep("s", 4),
			writeStep("w", 11, keyA),
			commitStep("w", after(11), true).holds("A 11"),
		),
		Entry(
			"control moves five times between a writer and one that only streams",
			openStep(keysConfig("w", 6, groupAA...)),
			openStep(streamsOnly(keysConfig("s", 5, groupAA...))),
			refusedStep("s", 10, groupAA, groupAA...),
			writeStep("w", 10, groupAA...),
			setStep("w", 4),
			refusedStep("w", 11, groupAA, groupAA...),
			writeStep("s", 11, groupAA...),
			setStep("w", 6),
			refusedStep("s", 12, groupAA, groupAA...),
			writeStep("w", 12, groupAA...),
			setStep("w", 4),
			refusedStep("w", 13, groupAA, groupAA...),
			writeStep("s", 13, groupAA...),
			setStep("w", 6),
			refusedStep("s", 14, groupAA, groupAA...),
			writeStep("w", 14, groupAA...),
			commitStep("w", after(14), false).holds("A 10 12 14", "A2 10 12 14"),
		),
		Entry(
			"a writer that only streams gives back one channel of a group, then the "+
				"other, and its commit ends after the next write",
			openStep(keysConfig("w", 5, groupAA...)),
			openStep(streamsOnly(keysConfig("s", 4, groupAA...))),
			writeStep("w", 10, groupAA...),
			setStep("s", 6),
			writeStep("s", 13, groupAA...),
			commitStep("s", after(13), true),
			setStep("s", 4, keyA),
			refusedStep("w", 11, channel.Keys{keyA2}, groupAA...),
			setStep("s", 4, keyA2),
			writeStep("w", 12, groupAA...),
			commitStep("w", after(12), false).holds("A 10 11 12", "A2 10 12"),
		),
		Entry(
			"a writer that only streams wrote times that fall",
			openStep(streamsOnly(keysConfig("s", 6, groupA...))),
			openStep(keysConfig("w", 5, groupA...)),
			timesStep("s", 300, 50),
			timesStep("s", 40),
			closeStep("s"),
			writeStep("w", 10, keyA),
			commitStep("w", after(10), true).holds("A 10"),
		),
	)

	It(
		"Should store each commit behind the end of a stream-only commit in the next file",
		func(ctx SpecContext) {
			s := newStoreSpec(ctx, cesium.WithFileSizeCap(8*telem.Byte))
			var created atomic.Int64
			opens := dataCalls(keyA, OpOpen)
			s.gates.After(func(c *Call) bool {
				return opens(c) && c.Flag&os.O_CREATE != 0
			}, func() { created.Add(1) })
			s.play(
				ctx, s.visible,
				openStep(keysConfig("w", 5, groupAA...)),
				openStep(streamsOnly(keysConfig("s", 4, groupAA...))),
				writeStep("w", 10, groupAA...),
				setStep("s", 6),
				writeStep("s", 20, groupAA...),
				commitStep("s", after(20), true),
				setStep("s", 4),
				writeStep("w", 11, groupAA...),
				commitStep("w", after(11), true).holds("A 10 11", "A2 10 11"),
				writeStep("w", 12, groupAA...),
				commitStep("w", after(12), true).holds("A 10 11 12", "A2 10 11 12"),
			)
			Expect(created.Load()).To(BeNumerically(">", 1), "no file switched")
		},
	)

	It(
		"Should store the samples of the next holder after the commit of a writer failed "+
			"over stored samples",
		func(ctx SpecContext) {
			overlap := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("its stored data from")),
			)
			s.play(
				ctx, s.visible,
				openStep(keysConfig("before", 5, groupA...)),
				writeStep("before", 10, keyA),
				writeStep("before", 11, keyA),
				writeStep("before", 12, keyA),
				commitStep("before", after(12), true).holds("A 10 11 12"),
				closeStep("before"),
				openStep(from(keysConfig("first", 7, groupA...), 9)),
				openStep(from(keysConfig("failing", 6, groupA...), 11)),
				openStep(from(keysConfig("next", 5, groupA...), 13)),
				closeStep("first"),
				writeStep("failing", 11, keyA),
				failedCommit("failing", overlap),
				failedClose("failing", overlap),
				writeStep("next", 13, keyA),
				commitStep("next", after(13), true).holds("A 10 11 12 | 13"),
			)
		},
	)

	It("Should store no held sample twice after another writer rolled the file over",
		func(ctx SpecContext) {
			s := newStoreSpec(ctx, cesium.WithFileSizeCap(8*telem.Byte))
			s.play(
				ctx, s.visible,
				openStep(groupsConfig("a", 5, groupA)),
				openStep(groupsConfig("b", 4, groupA)),
				writeStep("a", 10, keyA),
				setStep("a", 3),
				refusedStep("a", 11, groupA, keyA),
				writeStep("b", 12, keyA).holds("A 10"),
				commitStep("b", after(12), true).holds("A 10 | 12"),
				writeStep("b", 14, keyA),
			)
			files := MustSucceed(s.disk.List(strconv.Itoa(int(keyA))))
			Expect(lo.CountBy(files, func(f xfs.FileInfo) bool {
				return path.Ext(f.Name()) == ".seg"
			})).To(BeNumerically(">", 1), "the file did not roll over")
			s.play(ctx, s.visible, setStep("a", 5),
				commitStep("a", after(10), false),
				commitStep("a", after(10), true),
				writeStep("a", 15, keyA).holds("A 10 | 12 14"),
				commitStep("a", after(15), true).holds("A 10 | 12 14 | 15"),
			)
		})

	DescribeTable("Should have on disk what a restart after a crash needs when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.durable, steps...) },
		Entry(
			"a writer commits",
			openStep(groupsConfig("w", 5, groupA)),
			writeStep("w", 10, keyA),
			commitStep("w", after(10), true).holds("A 10"),
		),
		Entry(
			"a writer that lacks control of another group commits",
			openStep(groupsConfig("w", 5, groupA, groupB)),
			writeStep("w", 10, keyA, keyB),
			openStep(groupsConfig("x", 6, groupB)),
			commitStep("w", 0, false).holds("A 10"),
		),
		Entry(
			"a writer that does not auto commit ends a domain",
			openStep(groupsConfig("w", 5, groupA)),
			writeStep("w", 10, keyA),
			endStep("w", true, keyA).holds("A 10"),
		),
		Entry(
			"a writer syncs every auto commit",
			openStep(autoCommits(
				groupsConfig("w", 5, groupA),
				writer.AlwaysIndexPersistOnAutoCommit,
			)),
			writeStep("w", 10, keyA).holds("A 10"),
			writeStep("w", 11, keyA).holds("A 10 11"),
		),
		Entry(
			"a writer syncs the auto commit of a partly refused write",
			openStep(groupsConfig("x", 6, groupB)),
			openStep(autoCommits(
				groupsConfig("w", 5, groupA, groupB),
				writer.AlwaysIndexPersistOnAutoCommit,
			)),
			refusedStep("w", 10, groupB, keyA, keyB).holds("A 10"),
		),
		Entry(
			"a writer closes before its sync",
			openStep(autoCommits(groupsConfig("w", 5, groupA), telem.Hour)),
			writeStep("w", 10, keyA),
			closeStep("w").holds("A 10"),
		),
	)

	DescribeTable("Should sync the auto commits at the persist interval of",
		func(ctx SpecContext, interval telem.TimeSpan, wait time.Duration) {
			cfg := groupsConfig("w", 5, groupA)
			cfg.EnableAutoCommit, cfg.AutoIndexPersistInterval = nil, interval
			w := s.open(ctx, cfg)
			write := func(t telem.TimeStamp) {
				GinkgoHelper()
				Expect(w.Write(pairs(w, groupA, t))).To(BeTrue())
			}
			synced := func() []string { return s.durable(ctx) }
			write(10)
			Expect(s.visible(ctx)).To(Equal([]string{"A 10"}))
			Expect(synced()).To(BeEmpty())
			s.clock.Advance(wait - time.Millisecond)
			write(11)
			Expect(synced()).To(BeEmpty())
			// The idle sync wakes at the interval, with no write to race it.
			s.clock.Advance(time.Millisecond)
			Eventually(ctx, synced).Should(Equal([]string{"A 10 11"}))
			write(12)
			Expect(synced()).To(Equal([]string{"A 10 11"}))
			s.clock.Advance(wait)
			Eventually(ctx, synced).Should(Equal([]string{"A 10 11 12"}))
			write(13)
			Expect(s.visible(ctx)).To(Equal([]string{"A 10 11 12 13"}))
			Expect(synced()).To(Equal([]string{"A 10 11 12"}))
		},
		Entry("the writer", 200*telem.Millisecond, 200*time.Millisecond),
		Entry("one second, the default", telem.TimeSpan(0), time.Second),
	)

	It(
		"Should sync the auto commits of a session that lost its channel at its persist "+
			"interval, before the next holder writes",
		func(ctx SpecContext) {
			s.play(
				ctx, s.durable,
				openStep(autoCommits(
					groupsConfig("holder", 5, groupA),
					200*telem.Millisecond,
				)),
				writeStep("holder", 10, keyA),
				openStep(groupsConfig("taker", 6, groupA)),
			)
			s.clock.Advance(200 * time.Millisecond)
			w := s.opened["holder"].Writer
			Expect(w.Write(pairs(w, groupA, 14))).To(BeFalse())
			Eventually(ctx, func() []string { return s.durable(ctx) }).
				Should(Equal([]string{"A 10"}))
		},
	)

	It("Should relay a frame of two groups with the time and the alignment of each",
		func(ctx SpecContext) {
			s.play(ctx, s.visible,
				openStep(groupsConfig("w", 5, groupA, groupB)),
				writeStep("w", 10, keyB))
			// The write to B before parts the alignments of the two groups.
			w := s.opened["w"].Writer
			Expect(w.Write(pairs(w, groupA, 11).Extend(pairs(w, groupB, 11, 12)))).
				To(BeTrue())
			fr := receive(ctx, s.db.writes.Outlet()).Frame
			for key, last := range map[channel.Key]telem.TimeStamp{keyA: 11, keyB: 12} {
				Expect(fr.Get(key).Series).To(HaveLen(1))
				series, clock := fr.Get(key).Series[0], fr.Get(w.Clocks()[key]).Series[0]
				Expect(series.Len()).To(BeEquivalentTo(2 * (last - 10)))
				Expect(series.Alignment).To(Equal(clock.Alignment))
				Expect(series.TimeRange).To(Equal(at(11).Range(after(last))))
			}
			Expect(fr.Get(keyA).Series[0].Alignment).
				ToNot(Equal(fr.Get(keyB).Series[0].Alignment))
			s.play(ctx, s.visible,
				commitStep("w", after(12), true).holds("A 11", "B 10 11 12"))
		})

	It("Should name the clock in each series that a writer that only streams relays",
		func(ctx SpecContext) {
			// Storage names the clocks of a writer with no time groups.
			w := s.open(ctx, streamsOnly(from(controlConfig("s", 5, groupAA...), 10)))
			Expect(w.Write(pairs(w, groupAA, 10))).To(BeTrue())
			fr := receive(ctx, s.db.writes.Outlet()).Frame
			clock := w.Clocks()[keyA]
			for _, key := range (channel.Keys{keyA, keyA2, clock}) {
				Expect(fr.Get(key).Series).To(HaveLen(1))
				Expect(fr.Get(key).Series[0].Clock).To(Equal(uint32(clock)))
			}
		})

	DescribeTable(
		"Should fail a write, store and stream nothing of it, and close with its "+
			"error, when",
		func(
			ctx SpecContext,
			mode writer.Mode,
			autoCommit bool,
			frameOf func(*writer.Writer) frame.Frame,
			text string,
		) {
			cfg := groupsConfig("w", 5, groupA, groupB)
			cfg.Mode, cfg.EnableAutoCommit = mode, new(autoCommit)
			w := MustSucceed(s.db.svc.Open(context.WithoutCancel(ctx), cfg))
			failure := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text)),
			)
			// Error also expects the write to answer false.
			Expect(w.Write(frameOf(w))).Error().To(failure)
			Expect(s.visible(ctx)).To(BeEmpty())
			Expect(s.db.writes.Outlet()).ToNot(Receive())
			Expect(w.Close()).To(failure)
			Expect(s.visible(ctx)).To(BeEmpty())
		},
		Entry("a channel has no time", writer.ModePersistStream, false,
			untimed, "has no time in the write"),
		Entry("a channel of a writer that only streams has no time",
			writer.ModeStreamOnly, false, untimed, "has no time in the write"),
		Entry("a writer that only streams gets another type",
			writer.ModeStreamOnly, false, func(w *writer.Writer) frame.Frame {
				return timedFrame(w, []telem.TimeStamp{100, 101}, groupA,
					telem.NewSeriesV[float64](1, 2))
			}, "invalid data type, expected int64, got float64"),
		Entry("a writer that only streams gets more samples than times",
			writer.ModeStreamOnly, false, func(w *writer.Writer) frame.Frame {
				return timedFrame(w, []telem.TimeStamp{100, 101}, groupA,
					telem.NewSeriesV[int64](1, 2, 3))
			}, "frame must have the same length for all series"),
		Entry("a writer that only streams gets times of another type",
			writer.ModeStreamOnly, true, func(w *writer.Writer) frame.Frame {
				return frame.NewMulti(
					channel.Keys{w.Clocks()[keyA], keyA},
					[]telem.Series{
						telem.NewSeriesV[float32](1, 2), telem.NewSeriesV[int64](1, 2),
					},
				)
			}, "expected timestamp, got float32"),
		Entry("the times of the second group are out of order",
			writer.ModePersistStream, false,
			func(w *writer.Writer) frame.Frame {
				return pairs(w, groupA, 10).Extend(clockedFrame(w, groupB, 102, 101))
			}, "time out of order"),
		Entry("the second group of an auto commit has more samples than times",
			writer.ModePersistStream, true,
			func(w *writer.Writer) frame.Frame {
				return pairs(w, groupA, 10).Extend(timedFrame(
					w, []telem.TimeStamp{100}, groupB, telem.NewSeriesV[int64](3, 4),
				))
			}, "must have the same length for all series"),
	)

	It("Should send the error of the failed writes of an async writer once",
		func(ctx SpecContext) {
			cfg := groupsConfig("w", 5, groupA)
			cfg.Sync, cfg.EnableAutoCommit = new(false), nil
			stream, clocks := MustSucceed2(s.db.svc.NewTimedStream(ctx, cfg))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			requests, responses := confluencetestutil.Attach(stream, 10)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			for _, values := range [][]int64{{1}, {1, 2}, {1, 2}, {1, 2}} {
				requests.Inlet() <- writer.Request{
					Command: writer.CommandWrite,
					Frame: frame.NewMulti(
						channel.Keys{clocks[keyA], keyA},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesV(values...),
						},
					),
				}
			}
			requests.Inlet() <- writer.Request{Command: writer.CommandCommit}
			// The commit answers right after the first write: no later write sent the
			// error.
			for _, command := range []writer.Command{
				writer.CommandWrite, writer.CommandCommit,
			} {
				res := receive(ctx, responses.Outlet())
				Expect(res.Command).To(Equal(command))
				Expect(res.Err).To(MatchError(validate.ErrValidation))
			}
			requests.Close()
			confluence.Drain(responses)
			Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
		})

	It("Should release the groups that it opened when another group fails to open",
		func(ctx SpecContext) {
			s.play(
				ctx, s.visible,
				openStep(groupsConfig("b", 5, groupB)),
				writeStep("b", 10, keyB),
				writeStep("b", 12, keyB),
				commitStep("b", after(12), true).holds("B 10 12"),
				closeStep("b"),
			)
			cfg := from(groupsConfig("w", 5, groupA, groupB), 11)
			Expect(s.db.svc.Open(ctx, cfg)).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("overlaps with existing data")),
				))
			// A second writer that stores the same time range would fail to open.
			s.play(
				ctx, s.visible,
				openStep(persistOnly(groupsConfig("fill", 5, groupA))),
				writeStep("fill", 11, keyA),
				commitStep("fill", after(11), true).holds("A 11", "B 10 12"),
			)
		})

	It("Should hold each channel against a delete until the writer closes",
		func(ctx SpecContext) {
			keys := channel.Keys{keyA, keyV}
			w := s.open(ctx, controlConfig("w", 5, keys...))
			for i := range keys {
				Expect(s.db.svc.ClaimDelete(keys[i : i+1])).Error().
					To(MatchError(cesium.ErrOpen))
			}
			Expect(w.Close()).To(Succeed())
			release := MustSucceed(s.db.svc.ClaimDelete(keys))
			release()
		})

	It("Should store a write that waits while the holder of its channel closes",
		func(ctx SpecContext) {
			// No sync covers the samples of the holder before its close.
			open := func(name string, auth control.Authority, keys channel.Keys) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(s.db.svc.Open(ctx, autoCommits(
					controlConfig(name, auth, keys...), telem.Hour,
				)))
			}
			// The holder shares only the second channel, so its close does not lock the
			// group of the writer.
			holder := open("holder", 1, groupAA[1:])
			Expect(holder.Write(pairs(holder, groupAA[1:], 13))).To(BeTrue())
			w := open("writer", 2, groupAA)
			gate := s.gates.Hold(dataSync(keyA2))
			closed := make(chan error, 1)
			go func() { closed <- holder.Close() }()
			Eventually(ctx, gate.Held).Should(BeClosed())
			wrote := make(chan bool, 1)
			go func() {
				defer GinkgoRecover()
				defer close(wrote)
				wrote <- MustSucceed(w.Write(pairs(w, groupAA, 14, 15)))
			}()
			Eventually(ctx, waitsToLock(".(*session).takeHeld(")).Should(BeTrue())
			gate.Release()
			Expect(receive(ctx, wrote)).To(BeTrue())
			Expect(receive(ctx, closed)).To(Succeed())
			Expect(w.Close()).To(Succeed())
			Expect(s.visible(ctx)).To(Equal([]string{"A 14 15", "A2 13 | 14 15"}))
		})
})
