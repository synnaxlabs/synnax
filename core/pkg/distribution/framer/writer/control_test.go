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
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// observeControl subscribes to db's control updates and returns a channel receiving
// them. Sends are non-blocking, since handlers run under the DB's lock.
func observeControl(
	db *testDB,
) (<-chan controlUpdate, observe.Disconnect) {
	updates := make(chan controlUpdate, 100)
	return updates, db.OnControlUpdate(
		func(u controlUpdate) {
			select {
			case updates <- u:
			default:
			}
		},
	)
}

// controlStep is a call that a named writer makes, and the control update that it
// sends.
type controlStep struct {
	text   string
	call   func(context.Context)
	update []string
}

// sends returns s with the transfers of its one update, in any order. A step without
// them sends no update.
func (s controlStep) sends(transfers ...string) controlStep {
	s.update = transfers
	return s
}

var _ = Describe("Control", func() {
	var (
		db   *testDB
		disk *Interceptor
		rec  *controlRecorder
		// opened holds the writers of openWriter by name, until a closes step.
		opened map[string]*writer.Writer
		// nextSecond is the time of the next sample.
		nextSecond telem.TimeStamp
		// seen counts the updates that a step has checked.
		seen       int
		s1, s2, s3 = channel.NewKey(1, 1), channel.NewKey(1, 2), channel.NewKey(1, 3)
		v1, v2     = channel.NewKey(1, 4), channel.NewKey(1, 5)
		labels     = map[channel.Key]string{
			s1: "s1", s2: "s2", s3: "s3", v1: "v1", v2: "v2",
		}
	)
	BeforeEach(func(ctx SpecContext) {
		disk = Intercept(xfs.NewMem())
		db = mustOpenDBOnFS(ctx, disk)
		Expect(db.CreateChannel(
			ctx,
			storedChannel(s1),
			storedChannel(s2),
			storedChannel(s3),
			virtualChannel(uint32(v1)),
			virtualChannel(uint32(v2)),
		)).To(Succeed())
		rec = &controlRecorder{}
		DeferCleanup(db.svc.OnControlUpdate(rec.record))
		opened, nextSecond, seen = make(map[string]*writer.Writer), 10, 0
	})
	openWriter := func(ctx context.Context, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		name := cfg.ControlSubject.Name
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
		opened[name] = w
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// holder returns s as "name@authority", or "none". It asserts that the subject has
	// a key and a name alone, with no group.
	holder := func(s *writer.ControlState) string {
		GinkgoHelper()
		if s == nil {
			return "none"
		}
		name := s.Subject.Name
		Expect(s.Subject).To(Equal(control.Subject{Key: name + "-key", Name: name}))
		return fmt.Sprintf("%s@%d", name, s.Authority)
	}
	states := func() map[string]string {
		GinkgoHelper()
		out := make(map[string]string)
		for _, s := range db.svc.ControlStates() {
			out[labels[s.Resource]] = holder(&s)
		}
		return out
	}
	// recorded returns the transfers of each update, such as "s1 a@1 -> none", and the
	// last holder of each channel. It asserts that each transfer starts at the holder
	// that the one before it left.
	recorded := func() (all [][]string, held map[string]string) {
		GinkgoHelper()
		held = make(map[string]string)
		for _, u := range rec.batches() {
			var update []string
			for _, t := range u.Transfers {
				key := lo.Ternary(t.From != nil, t.From, t.To).Resource
				label, from, to := labels[key], holder(t.From), holder(t.To)
				text := fmt.Sprintf("%s %s -> %s", label, from, to)
				was, ok := held[label]
				Expect(from).To(Equal(lo.Ternary(ok, was, "none")), text)
				held[label] = to
				update = append(update, text)
			}
			all = append(all, update)
		}
		maps.DeleteFunc(held, func(_, h string) bool { return h == "none" })
		return all, held
	}
	// taken returns the updates since its last call. It asserts that the last holders
	// are the control states, so it needs every delivery to be complete.
	taken := func() [][]string {
		GinkgoHelper()
		all, held := recorded()
		Expect(states()).To(Equal(held), "after %v", all)
		defer func() { seen = len(all) }()
		return all[seen:]
	}
	AfterEach(func() { taken() })

	nothing := func(*writer.Writer) error { return nil }
	writeFill := func(w *writer.Writer) error {
		_, err := w.Write(clockedFrame(w, channel.Keys{s1}, 1, 2))
		return err
	}
	at := func(auths ...control.Authority) []control.Authority { return auths }
	open := func(name string, auths []control.Authority, keys ...channel.Key) controlStep {
		return controlStep{text: "open " + name, call: func(ctx context.Context) {
			GinkgoHelper()
			cfg := controlConfig(name, 0, keys...)
			cfg.Authorities = auths
			openWriter(ctx, cfg)
		}}
	}
	// mustHold opens a writer of key that would fail to open without control.
	mustHold := func(name string, auth control.Authority, key channel.Key) controlStep {
		return controlStep{text: "open " + name, call: func(ctx context.Context) {
			GinkgoHelper()
			cfg := controlConfig(name, auth, key)
			cfg.ErrOnUnauthorized = new(true)
			openWriter(ctx, cfg)
		}}
	}
	set := func(name string, auths []control.Authority, keys ...channel.Key) controlStep {
		return controlStep{text: "set " + name, call: func(context.Context) {
			GinkgoHelper()
			Expect(opened[name].SetAuthority(writer.Config{
				Keys:        keys,
				Authorities: auths,
			})).To(Succeed())
		}}
	}
	closes := func(name string) controlStep {
		return controlStep{text: "close " + name, call: func(context.Context) {
			GinkgoHelper()
			Expect(opened[name].Close()).To(Succeed())
			delete(opened, name)
		}}
	}
	sample := func(w *writer.Writer, key channel.Key) frame.Frame {
		GinkgoHelper()
		if key == v1 || key == v2 {
			return frame.NewUnary(key, telem.NewSeriesV[int64](1))
		}
		defer func() { nextSecond++ }()
		return clockedFrame(w, channel.Keys{key}, nextSecond)
	}
	// onlyWrites is a step in which each open writer writes to key, and only those of
	// names have control.
	onlyWrites := func(key channel.Key, names ...string) controlStep {
		return controlStep{text: "write " + labels[key], call: func(context.Context) {
			GinkgoHelper()
			for _, name := range slices.Sorted(maps.Keys(opened)) {
				w := opened[name]
				Expect(w.Write(sample(w, key))).
					To(Equal(slices.Contains(names, name)), name)
			}
		}}
	}

	DescribeTable("Should move control as core/v0.62.0 when",
		func(ctx SpecContext, steps ...controlStep) {
			for i, s := range steps {
				By(fmt.Sprintf("Step %d: %s", i, s.text))
				s.call(ctx)
				if s.update == nil {
					Expect(taken()).To(BeEmpty())
					continue
				}
				Expect(taken()).To(HaveExactElements(ConsistOf(s.update)))
			}
		},
		Entry(
			"a writer opens at the authority of the holder",
			open("a", at(5), s1).sends("s1 none -> a@5"),
			open("b", at(5), s1),
			onlyWrites(s1, "a"),
		),
		Entry(
			"a writer opens above the holder",
			open("a", at(5), s1).sends("s1 none -> a@5"),
			open("b", at(6), s1).sends("s1 a@5 -> b@6"),
			onlyWrites(s1, "b"),
			mustHold("c", 7, s1).sends("s1 b@6 -> c@7"),
		),
		Entry(
			"writers of a virtual channel have the same authority",
			open("a", at(5), v1).sends("v1 none -> a@5"),
			open("b", at(5), v1),
			open("c", at(4), v1),
			mustHold("d", 5, v1),
			onlyWrites(v1, "a", "b", "d"),
			mustHold("e", 6, v1).sends("v1 a@5 -> e@6"),
			onlyWrites(v1, "e"),
		),
		Entry(
			"each channel opens at its own authority",
			open("a", at(1, 5), s1, s2).sends("s1 none -> a@1", "s2 none -> a@5"),
			open("b", at(3), s1).sends("s1 a@1 -> b@3"),
		),
		Entry(
			"each holder closes in turn",
			open("a", at(9), s1).sends("s1 none -> a@9"),
			open("b", at(5), s1),
			open("c", at(5), s1),
			open("d", at(4), s1),
			closes("a").sends("s1 a@9 -> b@5"),
			closes("b").sends("s1 b@5 -> c@5"),
			closes("c").sends("s1 c@5 -> d@4"),
			closes("d").sends("s1 d@4 -> none"),
		),
		Entry(
			"the next highest writer opened last",
			open("a", at(200), s1).sends("s1 none -> a@200"),
			open("b", at(100), s1),
			open("c", at(150), s1),
			closes("a").sends("s1 a@200 -> c@150"),
		),
		Entry(
			"a holder of three channels closes",
			open("a", at(2), s1, s2, v1).
				sends("s1 none -> a@2", "s2 none -> a@2", "v1 none -> a@2"),
			open("b", at(1), s1, v1),
			closes("a").sends("s1 a@2 -> b@1", "s2 a@2 -> none", "v1 a@2 -> b@1"),
		),
		Entry(
			"the holder goes below two equal writers",
			open("a", at(200), s1).sends("s1 none -> a@200"),
			open("b", at(150), s1),
			open("c", at(150), s1),
			set("a", at(10)).sends("s1 a@200 -> b@150"),
		),
		Entry(
			"a writer that opened below goes above",
			open("a", at(0), s1).sends("s1 none -> a@0"),
			open("b", at(1), s1).sends("s1 a@0 -> b@1"),
			onlyWrites(s1, "b"),
			set("a", at(210), s1).sends("s1 b@1 -> a@210"),
			onlyWrites(s1, "a"),
		),
		Entry(
			"a set authority makes a tie",
			open("a", at(5), s1).sends("s1 none -> a@5"),
			open("b", at(5), s1),
			set("a", at(4)).sends("s1 a@5 -> b@5"),
			set("a", at(5)).sends("s1 b@5 -> a@5"),
			set("b", at(6)).sends("s1 a@5 -> b@6"),
			set("b", at(5)).sends("s1 b@6 -> a@5"),
		),
		Entry(
			"a set authority names its channels",
			open("a", at(100), s1, s2).sends("s1 none -> a@100", "s2 none -> a@100"),
			open("b", at(50), s1),
			set("a", at(10, 100), s1, s2).sends("s1 a@100 -> b@50"),
			set("a", at(10, 90), s1, s2).sends("s2 a@100 -> a@90"),
		),
		Entry(
			"a writer of only virtual channels sets the authority of one",
			open("a", at(2, 4), v1, v2).sends("v1 none -> a@2", "v2 none -> a@4"),
			open("b", at(3), v2),
			set("a", at(1), v2).sends("v2 a@4 -> b@3"),
			closes("b").sends("v2 b@3 -> a@1"),
		),
		Entry(
			"a set authority names no channel",
			open("c", at(200), s3).sends("s3 none -> c@200"),
			open("a", at(100), s1, s2, s3).
				sends("s1 none -> a@100", "s2 none -> a@100"),
			open("b", at(50), s1),
			set("a", at(10)).sends("s1 a@100 -> b@50", "s2 a@100 -> a@10"),
		),
		Entry(
			"a set authority takes back one channel of three",
			open("a", at(1), s1, s2, v1).
				sends("s1 none -> a@1", "s2 none -> a@1", "v1 none -> a@1"),
			open("b", at(2), v1).sends("v1 a@1 -> b@2"),
			set("a", at(3)).sends("s1 a@1 -> a@3", "s2 a@1 -> a@3", "v1 b@2 -> a@3"),
			set("a", at(3)),
			closes("b"),
			closes("a").sends("s1 a@3 -> none", "s2 a@3 -> none", "v1 a@3 -> none"),
		),
	)

	It("Should put the virtual channels first in the update of an open",
		func(ctx SpecContext) {
			openWriter(ctx, controlConfig("a", 1, s2, v1, s1))
			Expect(taken()).To(HaveExactElements(
				HaveExactElements("v1 none -> a@1", "s2 none -> a@1", "s1 none -> a@1"),
			))
		})

	It("Should leave the group out of a control state", func(ctx SpecContext) {
		cfg := controlConfig("a", 1, s1, v1)
		cfg.ControlSubject.Group = 7
		openWriter(ctx, cfg)
		Expect(taken()).To(HaveExactElements(
			ConsistOf("s1 none -> a@1", "v1 none -> a@1"),
		))
	})

	It("Should send no update for a write, a commit, the end of a domain, or a delete",
		func(ctx SpecContext) {
			w := openWriter(ctx, controlConfig("a", 1, s1))
			Expect(taken()).To(HaveLen(1))
			Expect(w.Write(clockedFrame(w, channel.Keys{s1}, 10, 11, 12))).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(w.EndDomain(clocksOf(w, channel.Keys{s1}))).To(BeTrue())
			Expect(taken()).To(BeEmpty())
			Expect(w.Close()).To(Succeed())
			Expect(taken()).To(HaveExactElements(HaveExactElements("s1 a@1 -> none")))
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{uint32(s1)},
				nil,
				(11 * telem.SecondTS).Range(12*telem.SecondTS),
			)).To(Succeed())
			Expect(db.Delete([]cesium.ChannelKey{uint32(s2)})).To(Succeed())
			Expect(taken()).To(BeEmpty())
		})

	It("Should send no update for a persist only writer", func(ctx SpecContext) {
		fill := func(name string, start telem.TimeStamp) *writer.Writer {
			GinkgoHelper()
			cfg := controlConfig(name, control.AuthorityAbsolute, s1, s2)
			cfg.Mode, cfg.Start = writer.ModePersistOnly, start*telem.SecondTS
			w := openWriter(ctx, cfg)
			Expect(w.Write(clockedFrame(w, cfg.Keys, start, start+1))).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			return w
		}
		before := fill("before", 1)
		Expect(taken()).To(BeEmpty())
		openWriter(ctx, controlConfig("live", 1, s1, s2))
		Expect(taken()).To(HaveExactElements(
			ConsistOf("s1 none -> live@1", "s2 none -> live@1"),
		))
		Expect(fill("beside", 5).Close()).To(Succeed())
		Expect(before.Close()).To(Succeed())
		Expect(taken()).To(BeEmpty())
	})

	refused := func(key channel.Key) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(control.ErrUnauthorized),
			MatchError(ContainSubstring(
				"[a]<a-key> has no control authority - it is currently held by [b]<b-key>",
			)),
			MatchError(func(err error) bool {
				chErr, ok := errors.AsType[channel.Error](err)
				return ok && chErr.Key == key
			}, "a channel error of "+labels[key]),
		)
	}
	overlaps := SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("overlaps with existing data")),
	)

	// "b" holds the channel held, unless it is 0, at 3 when "a" opens keys at auth. s3
	// has a sample at the start of "a".
	DescribeTable(
		"Should send no update for an open that fails, and free its channels, when",
		func(
			ctx SpecContext,
			held channel.Key,
			keys channel.Keys,
			free channel.Key,
			auth control.Authority,
			refusal types.GomegaMatcher,
		) {
			store := openWriter(ctx, controlConfig("store", 1, s3))
			Expect(store.Write(sample(store, s3))).To(BeTrue())
			_, authorized := MustSucceed2(store.Commit())
			Expect(authorized).To(BeTrue())
			Expect(store.Close()).To(Succeed())
			if held != 0 {
				openWriter(ctx, controlConfig("b", 3, held))
			}
			taken()
			cfg := controlConfig("a", auth, keys...)
			cfg.ErrOnUnauthorized = new(true)
			Expect(db.svc.Open(ctx, cfg)).Error().To(refusal)
			Expect(taken()).To(BeEmpty())
			release := MustSucceed(db.svc.ClaimDelete(channel.Keys{free}))
			release()
			cfg = controlConfig("c", 1, free)
			cfg.ErrOnUnauthorized = new(true)
			c := openWriter(ctx, cfg)
			Expect(taken()).To(HaveExactElements(
				HaveExactElements(labels[free] + " none -> c@1"),
			))
			Expect(c.Write(sample(c, free))).To(BeTrue())
			_, authorized = MustSucceed2(c.Commit())
			Expect(authorized).To(BeTrue())
			if held != 0 {
				Expect(opened["b"].Close()).To(Succeed())
				Expect(taken()).To(HaveExactElements(
					HaveExactElements(labels[held] + " b@3 -> none"),
				))
			}
			Expect(c.Close()).To(Succeed())
			release = MustSucceed(db.svc.ClaimDelete(keys))
			release()
		},
		Entry(
			"another writer holds the virtual channel",
			v1, channel.Keys{s1, v1}, s1,
			control.Authority(1), refused(v1),
		),
		Entry(
			"another writer holds the second virtual channel",
			v2, channel.Keys{v1, v2}, v1,
			control.Authority(1), refused(v2),
		),
		Entry(
			"another writer holds the second stored channel at the same authority",
			s2, channel.Keys{s1, s2}, s1,
			control.Authority(3), refused(s2),
		),
		Entry(
			"another writer holds the stored channel",
			s1, channel.Keys{s1, v1}, v1,
			control.Authority(1), refused(s1),
		),
		Entry(
			"data overlaps, and nothing holds the virtual channel",
			channel.Key(0), channel.Keys{v1, s3}, v1,
			control.Authority(2), overlaps,
		),
		Entry(
			"data overlaps, and another writer holds the virtual channel below",
			v1, channel.Keys{v1, s1, s3}, s1,
			control.Authority(4), overlaps,
		),
	)

	Describe("Answers of a writer as core/v0.62.0", func() {
		// write writes one sample to s1 at second through w.
		write := func(w *writer.Writer, second telem.TimeStamp) (bool, error) {
			GinkgoHelper()
			return w.Write(clockedFrame(w, channel.Keys{s1}, second))
		}
		// expectCommit asserts the end and the authorization that a commit of w gives.
		expectCommit := func(w *writer.Writer, end telem.TimeStamp, authorized bool) {
			GinkgoHelper()
			gotEnd, gotAuthorized := MustSucceed2(w.Commit())
			Expect(gotEnd).To(Equal(end))
			Expect(gotAuthorized).To(Equal(authorized))
		}
		// flow starts the stream of cfg and returns its ends. wait closes the stream
		// and returns its error.
		flow := func(ctx context.Context, cfg writer.Config) (
			clocks writer.PickedClocks,
			requests confluence.Inlet[writer.Request],
			responses confluence.Outlet[writer.Response],
			wait func() error,
		) {
			GinkgoHelper()
			stream, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, cfg))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			requests, responses = confluencetestutil.Attach(stream, 10)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			return clocks, requests, responses, func() error {
				requests.Close()
				confluence.Drain(responses)
				return sCtx.Wait()
			}
		}

		It("Should refuse a write and answer the next commit with the session start, "+
			"unauthorized, and no error", func(ctx SpecContext) {
			openWriter(ctx, controlConfig("a", 5, s1))
			b := openWriter(ctx, controlConfig("b", 4, s1))
			Expect(write(b, 10)).To(BeFalse())
			expectCommit(b, 10*telem.SecondTS, false)
			expectCommit(b, 10*telem.SecondTS, true)
		})

		It("Should store nothing on the commit after a refused write, though the "+
			"writer took control back, and store the frame on the next commit",
			func(ctx SpecContext) {
				a := openWriter(ctx, controlConfig("a", 5, s1))
				openWriter(ctx, controlConfig("b", 4, s1))
				Expect(write(a, 10)).To(BeTrue())
				set("a", at(3)).call(ctx)
				Expect(write(a, 11)).To(BeFalse())
				set("a", at(5)).call(ctx)
				expectCommit(a, 10*telem.SecondTS, false)
				Expect(db.values(ctx, telem.TimeRangeMax, uint32(s1))).To(BeEmpty())
				expectCommit(a, 10*telem.SecondTS+1, true)
				Expect(db.values(ctx, telem.TimeRangeMax, uint32(s1))).
					To(Equal([]int64{10}))
			})

		It("Should answer a commit of samples on a channel that another writer took "+
			"with end 0, unauthorized, and no error", func(ctx SpecContext) {
			a := openWriter(ctx, controlConfig("a", 5, s1))
			Expect(write(a, 10)).To(BeTrue())
			openWriter(ctx, controlConfig("b", 6, s1))
			expectCommit(a, 0, false)
		})

		It("Should refuse to end the domain of a clock while another writer holds a "+
			"channel of it", func(ctx SpecContext) {
			keys := channel.Keys{s1, s2}
			a := openWriter(ctx, controlConfig("a", 5, keys...))
			Expect(a.Write(clockedFrame(a, keys, 10))).To(BeTrue())
			expectCommit(a, 10*telem.SecondTS+1, true)
			b := openWriter(ctx, controlConfig("b", 6, s2))
			Expect(a.EndDomain(clocksOf(a, keys))).To(BeFalse())
			Expect(b.Close()).To(Succeed())
			Expect(a.EndDomain(clocksOf(a, keys))).To(BeTrue())
		})

		It("Should authorize a set authority that leaves the writer without control",
			func(ctx SpecContext) {
				openWriter(ctx, controlConfig("a", 5, s1))
				_, requests, responses, wait := flow(ctx, controlConfig("b", 4, s1))
				requests.Inlet() <- writer.Request{
					Command: writer.CommandSetAuthority,
					Config:  writer.Config{Authorities: at(3)},
				}
				res := receive(ctx, responses.Outlet())
				Expect(res.Command).To(Equal(writer.CommandSetAuthority))
				Expect(res.Authorized).To(BeTrue())
				Expect(res.Err).ToNot(HaveOccurred())
				Expect(states()).To(Equal(map[string]string{"s1": "a@5"}))
				Expect(wait()).To(Succeed())
			})

		It("Should answer every command after a failed write as authorized, with the "+
			"error, and hand its channel over once it closes", func(ctx SpecContext) {
			clocks, requests, responses, wait := flow(
				ctx,
				controlConfig("a", 1, s1, v1),
			)
			next := openWriter(ctx, controlConfig("b", 0, s1))
			keys := channel.Keys{clocks[s1], s1}
			writeRequest := func(second int, value telem.Series) writer.Request {
				return writer.Request{
					Command: writer.CommandWrite,
					Frame: frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(telem.TimeStamp(second)), value,
					}),
				}
			}
			requests.Inlet() <- writeRequest(10, telem.NewSeriesV[float64](1))
			failed := receive(ctx, responses.Outlet())
			Expect(failed.Command).To(Equal(writer.CommandWrite))
			Expect(failed.Authorized).To(BeFalse())
			Expect(failed.Err).To(MatchError(validate.ErrValidation))
			for _, req := range []writer.Request{
				{Command: writer.CommandCommit},
				{
					Command: writer.CommandSetAuthority,
					Config:  writer.Config{Authorities: at(2)},
				},
				{
					Command: writer.CommandEndDomain,
					Config:  writer.Config{Keys: keys[:1]},
				},
				writeRequest(11, telem.NewSeriesV[int64](1)),
				{
					Command: writer.CommandWrite,
					Frame:   frame.NewUnary(v1, telem.NewSeriesV[int64](1)),
				},
			} {
				requests.Inlet() <- req
				res := receive(ctx, responses.Outlet())
				Expect(res.Command).To(Equal(req.Command))
				Expect(res.Authorized).To(BeTrue(), "%v", req.Command)
				Expect(res.End).To(BeZero())
				Expect(res.Err).To(MatchError(failed.Err))
			}
			Expect(states()).To(Equal(map[string]string{"s1": "a@1", "v1": "a@1"}))
			Expect(db.writes.Outlet()).ToNot(Receive())
			Expect(wait()).To(MatchError(validate.ErrValidation))
			Expect(states()).To(Equal(map[string]string{"s1": "b@0"}))
			Expect(next.Write(clockedFrame(next, channel.Keys{s1}, 20))).To(BeTrue())
		})
	})

	DescribeTable(
		"Should let control move, and the next holder store, while a session "+
			"that only persists on the channel waits for the disk",
		func(ctx SpecContext, before, held func(*writer.Writer) error, match Match) {
			low := openWriter(ctx, controlConfig("low", 2, s1))
			high := openWriter(ctx, controlConfig("high", 1, s1))
			cfg := autoCommits(controlConfig("fill", 255, s1), telem.TimeSpanMax)
			cfg.Mode, cfg.Start = writer.ModePersistOnly, telem.SecondTS
			fill := openWriter(ctx, cfg)
			Expect(before(fill)).To(Succeed())
			taken()
			gate := disk.Hold(match)
			ended := make(chan error, 1)
			go func() { ended <- held(fill) }()
			Eventually(ctx, gate.Held).Should(BeClosed())
			// The calls of the other writers do not wait at the gate.
			gate.Stop()
			moved := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(moved)
				Expect(high.SetAuthority(writer.Config{
					Keys:        channel.Keys{s1},
					Authorities: at(3),
				})).To(Succeed())
				Expect(
					high.Write(clockedFrame(high, channel.Keys{s1}, 10)),
				).To(BeTrue())
				_, authorized := MustSucceed2(high.Commit())
				Expect(authorized).To(BeTrue())
			}()
			Eventually(ctx, moved).Should(BeClosed())
			Expect(ended).ToNot(Receive())
			Expect(taken()).To(Equal([][]string{{"s1 low@2 -> high@3"}}))
			gate.Release()
			Expect(receive(ctx, ended)).To(Succeed())
			Expect(fill.Close()).To(Succeed())
			Expect(low.Write(clockedFrame(low, channel.Keys{s1}, 11))).To(BeFalse())
			Expect(db.values(ctx, telem.TimeRangeMax, uint32(s1))).
				To(Equal([]int64{1, 2, 10}))
		},
		Entry("in a write", nothing, writeFill, dataCalls(s1, OpWrite, OpWriteAt)),
		Entry("in its close", writeFill, (*writer.Writer).Close, dataSync(s1)),
	)

	Describe("Closes that persist in Cesium", func() {
		// closeHeld closes a, a writer with auto commits on s1, and returns once the
		// close waits for a sync of a data file of s1.
		closeHeld := func(ctx SpecContext, a *writer.Writer) (*Gate, <-chan error) {
			GinkgoHelper()
			gate := disk.Hold(dataSync(s1))
			closed := make(chan error, 1)
			go func() { closed <- a.Close() }()
			Eventually(ctx, gate.Held).Should(BeClosed())
			return gate, closed
		}

		It("Should release and deliver control by the end of the Cesium close, and "+
			"accept the writes of the next holder", func(ctx SpecContext) {
			a := openWriter(ctx, autoCommits(
				controlConfig("a", 2, s1, v1),
				telem.TimeSpanMax,
			))
			Expect(a.Write(clockedFrame(a, channel.Keys{s1}, 10, 11))).To(BeTrue())
			b := openWriter(ctx, controlConfig("b", 1, v1))
			taken()
			gate, closed := closeHeld(ctx, a)
			// The close MAY release control after the sync that the gate holds, as it
			// waits for a slow disk.
			gate.Release()
			Expect(receive(ctx, closed)).To(Succeed())
			Expect(slices.Concat(taken()...)).
				To(ConsistOf("s1 a@2 -> none", "v1 a@2 -> b@1"))
			Expect(b.Write(sample(b, v1))).To(BeTrue())
			Eventually(ctx, db.writes.Outlet()).Should(Receive(WithTransform(
				func(r relay.Response) int64 { return r.Frame.Get(v1).Len() },
				BeEquivalentTo(1),
			)))
		})

		It("Should accept and keep the writes of another writer to a channel that the "+
			"closing writer shares, while its close persists", func(ctx SpecContext) {
			cfg := autoCommits(controlConfig("a", 2, s1, s2), telem.TimeSpanMax)
			cfg.TimeGroups = []channel.Keys{{s1}, {s2}}
			a := openWriter(ctx, cfg)
			Expect(a.Write(clockedFrame(a, channel.Keys{s1}, 10, 11))).To(BeTrue())
			b := openWriter(ctx, controlConfig("b", 1, s2))
			gate, closed := closeHeld(ctx, a)
			// The write and the commit of b MAY wait for the sync that the close of a
			// holds, as they wait for a slow disk.
			committed := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(committed)
				Expect(b.Write(clockedFrame(b, channel.Keys{s2}, 10))).To(BeTrue())
				end, authorized := MustSucceed2(b.Commit())
				Expect(authorized).To(BeTrue())
				Expect(end).ToNot(BeZero())
			}()
			select {
			case <-committed:
			case <-time.After(500 * time.Millisecond):
			}
			gate.Release()
			Eventually(ctx, committed).Should(BeClosed())
			Expect(receive(ctx, closed)).To(Succeed())
			Expect(b.Close()).To(Succeed())
			Expect(
				db.values(ctx, telem.TimeRangeMax, uint32(s2)),
			).To(Equal([]int64{10}))
		})
	})

	Describe("Synchronous delivery", func() {
		// start opens a writer in the background, so that a deadlock fails the spec.
		start := func(ctx SpecContext, cfg writer.Config) <-chan *writer.Writer {
			done := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				done <- MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			}()
			return done
		}

		It("Should let a handler read the control states", func(ctx SpecContext) {
			var count atomic.Int64
			DeferCleanup(db.svc.OnControlUpdate(
				func(context.Context, writer.ControlUpdate) {
					count.Store(int64(len(db.svc.ControlStates())))
				},
			))
			a := receive(ctx, start(ctx, controlConfig("a", 1, v1)))
			Expect(count.Load()).To(BeEquivalentTo(1))
			Expect(a.Close()).To(Succeed())
			Expect(count.Load()).To(BeZero())
		})

		It("Should send no update to a handler that disconnected",
			func(ctx SpecContext) {
				var updates atomic.Int64
				disconnect := db.svc.OnControlUpdate(
					func(context.Context, writer.ControlUpdate) { updates.Add(1) },
				)
				a := openWriter(ctx, controlConfig("a", 1, v1))
				Expect(updates.Load()).To(BeEquivalentTo(1))
				disconnect()
				Expect(a.Close()).To(Succeed())
				Expect(updates.Load()).To(BeEquivalentTo(1))
			})

		// openHeld opens a writer x on v1 while a handler holds the first control
		// update until release runs. It returns once the handler holds the update.
		openHeld := func(ctx SpecContext) (<-chan *writer.Writer, func()) {
			GinkgoHelper()
			entered, unblock := make(chan struct{}), make(chan struct{})
			var first atomic.Bool
			DeferCleanup(db.svc.OnControlUpdate(
				func(context.Context, writer.ControlUpdate) {
					if first.CompareAndSwap(false, true) {
						close(entered)
						<-unblock
					}
				},
			))
			release := sync.OnceFunc(func() { close(unblock) })
			DeferCleanup(release)
			x := start(ctx, controlConfig("x", 1, v1))
			Eventually(ctx, entered).Should(BeClosed())
			return x, release
		}

		It("Should deliver the transfers of an open before it returns while a handler "+
			"holds another delivery", func(ctx SpecContext) {
			x, release := openHeld(ctx)
			y := receive(ctx, start(ctx, controlConfig("y", 1, v2)))
			all, _ := recorded()
			Expect(slices.Concat(all...)).To(ContainElement("v2 none -> y@1"))
			release()
			Expect(receive(ctx, x).Close()).To(Succeed())
			Expect(y.Close()).To(Succeed())
		})

		It("Should answer the control states while a handler holds a delivery",
			func(ctx SpecContext) {
				x, release := openHeld(ctx)
				held := make(chan int, 1)
				go func() { held <- len(db.svc.ControlStates()) }()
				Expect(receive(ctx, held)).To(Equal(1))
				release()
				Expect(receive(ctx, x).Close()).To(Succeed())
			})
	})
})

var _ = Describe("Control moved from Cesium", func() {
	for fsName, openFS := range FileSystems {
		Context("FS:"+fsName, Ordered, func() {
			var fs xfs.FS

			BeforeAll(func() {
				ShouldNotLeakGoroutines()
				fs = openFS()
			})
			Describe("Persist only writers", func() {
				var (
					db     *testDB
					dataCh cesium.ChannelKey
					keys   []cesium.ChannelKey
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(func(ctx SpecContext) {
					dataCh = db.createStored(ctx, telem.Int64T)
					keys = []cesium.ChannelKey{dataCh}
				})
				openLive := func(
					ctx SpecContext,
					authority control.Authority,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "live", Name: "Live"},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						Authorities:    []control.Authority{authority},
					}))
				}
				persistConfig := func(start telem.TimeStamp) storageConfig {
					return storageConfig{
						ControlSubject: control.Subject{
							Key:  "backfill",
							Name: "Backfill",
						},
						Start:    start,
						Channels: keys,
						Mode:     writer.ModePersistOnly,
						Authorities: []control.Authority{
							control.AuthorityAbsolute,
						},
					}
				}
				It(
					"Should fill a gap before the session of a live writer",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						MustSucceed(live.Write(ctx, live.frame(keys, 10, 11)))
						MustSucceed(live.Commit(ctx))
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						MustSucceed(w.Write(ctx, w.frame(keys, 1, 2, 3)))
						MustSucceed(w.Commit(ctx))
						Expect(w.Close()).To(Succeed())
						MustSucceed(live.Write(ctx, live.frame(keys, 12)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(HaveLen(2))
						Expect(f.Get(dataCh).Series[0]).
							To(MatchSeriesDataV[int64](1, 2, 3))
						Expect(f.Get(dataCh).Series[1]).
							To(MatchSeriesDataV[int64](10, 11, 12))
					},
				)
				It(
					"Should not take control from a live writer at any authority",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						Expect(db.OpenWriter(ctx, persistConfig(15*telem.SecondTS))).
							Error().To(And(
							MatchError(control.ErrUnauthorized),
							MatchError(ContainSubstring(
								"because writer [Live]<live> holds it",
							)),
						))
						MustSucceed(live.Write(ctx, live.frame(keys, 10)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should stop at a commit that reaches a live writer, and keep it writing",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						MustSucceed(w.Write(ctx, w.frame(keys, 1, 10)))
						Expect(w.Commit(ctx)).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(fmt.Sprintf(
								"cannot write to time range %v because writer "+
									"[Live]<live> holds it",
								(10*telem.SecondTS).Range(10*telem.SecondTS+1),
							))),
						))
						Expect(w.Close()).To(MatchError(validate.ErrValidation))
						MustSucceed(live.Write(ctx, live.frame(keys, 10, 11)))
						MustSucceed(live.Commit(ctx))
						Expect(live.Close()).To(Succeed())
					},
				)
				It(
					"Should let a streaming writer take over next to an open persist writer",
					func(ctx SpecContext) {
						live := openLive(ctx, 1)
						w := MustSucceed(
							db.OpenWriter(ctx, persistConfig(1*telem.SecondTS)),
						)
						operator := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{
								Key:  "operator",
								Name: "Operator",
							},
							Start:    1 * telem.SecondTS,
							Channels: keys,
							Authorities: []control.Authority{
								control.AuthorityAbsolute,
							},
						}))
						expectUnauthorized(live.Write(ctx, live.frame(keys, 20)))
						MustSucceed(operator.Write(ctx, operator.frame(keys, 21, 22)))
						MustSucceed(operator.Commit(ctx))
						MustSucceed(w.Write(ctx, w.frame(keys, 1, 30)))
						Expect(w.Commit(ctx)).Error().To(And(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(
								"because writer [Operator]<operator> holds it",
							)),
						))
						Expect(w.Close()).To(MatchError(validate.ErrValidation))
						Expect(operator.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(HaveLen(1))
						Expect(f.Get(dataCh).Series[0]).
							To(MatchSeriesDataV[int64](21, 22))
					},
				)
				It(
					"Should keep a streaming writer in contention behind a live writer",
					func(ctx SpecContext) {
						live := openLive(ctx, control.AuthorityAbsolute)
						cfg := persistConfig(1 * telem.SecondTS)
						cfg.Mode = writer.ModePersistStream
						cfg.Authorities = []control.Authority{1}
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						expectUnauthorized(w.Write(ctx, w.frame(keys, 1, 2)))
						Expect(w.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(BeEmpty())
					},
				)
				It(
					"Should leave a virtual channel to the live writer that holds it",
					func(ctx SpecContext) {
						cmd := GenerateChannelKey()
						Expect(
							db.CreateChannel(ctx, virtualChannel(cmd)),
						).To(Succeed())
						live := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{Key: "live", Name: "Live"},
							Start:          1 * telem.SecondTS,
							Channels:       []cesium.ChannelKey{cmd},
							Authorities:    []control.Authority{1},
						}))
						cfg := persistConfig(1 * telem.SecondTS)
						cfg.Channels = append(slices.Clone(keys), cmd)
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						MustSucceed(w.Write(
							ctx,
							w.frame(keys, 1).Append(cmd, telem.NewSeriesV[int64](2)),
						))
						MustSucceed(w.Commit(ctx))
						MustSucceed(live.Write(ctx, telem.UnaryFrame(
							cmd,
							telem.NewSeriesV[int64](3),
						)))
						Expect(w.Close()).To(Succeed())
						Expect(live.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, dataCh))
						Expect(f.Get(dataCh).Series).To(HaveLen(1))
						Expect(f.Get(dataCh).Series[0]).
							To(MatchSeriesDataV[int64](1))
					},
				)
			})

			Describe("Commit without control", func() {
				var (
					db *testDB
					ch cesium.ChannelKey
				)
				open := func(
					ctx SpecContext,
					key string,
					authority control.Authority,
					keys ...cesium.ChannelKey,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: key, Name: "test_writer"},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						Authorities:    []control.Authority{authority},
					}))
				}
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(
					func(ctx SpecContext) { ch = db.createStored(ctx, telem.Int64T) },
				)

				It(
					"Should report a commit without control",
					func(ctx SpecContext) {
						low := open(ctx, "low", 1, ch)
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 10, 11)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(11*telem.SecondTS + 1))
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 12, 13)),
						)
						high := open(ctx, "high", 2, ch)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(control.ErrUnauthorized))
						Expect(high.Close()).To(Succeed())
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 14)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(14*telem.SecondTS + 1))
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, ch))
						Expect(f.Get(ch).Len()).To(Equal(int64(5)))
					},
				)
				It(
					"Should report a commit after a rejected write",
					func(ctx SpecContext) {
						low := open(ctx, "low", 1, ch)
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 10)),
						)
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, ch)
						expectUnauthorized(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 11)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						Expect(high.Close()).To(Succeed())
						Expect(low.Close()).To(Succeed())
					},
				)
				It(
					"Should report a refused write once and keep the end of a commit with control",
					func(ctx SpecContext) {
						low := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{Key: "low", Name: "low"},
							Start:          10 * telem.SecondTS,
							Channels:       []cesium.ChannelKey{ch},
							Authorities:    []control.Authority{1},
						}))
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 10)),
						)
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, ch)
						expectUnauthorized(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 11)),
						)
						Expect(low.SetAuthority(storageConfig{
							Authorities: []control.Authority{1},
						})).To(Succeed())
						Expect(high.Close()).To(Succeed())
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 12)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(12*telem.SecondTS + 1))
						MustSucceed(
							low.Write(ctx, low.frame([]cesium.ChannelKey{ch}, 13)),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(13*telem.SecondTS + 1))
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, ch))
						Expect(f.Get(ch).Len()).To(Equal(int64(3)))
					},
				)
				It(
					"Should report commits on a virtual channel without control",
					func(ctx SpecContext) {
						cmd := GenerateChannelKey()
						Expect(
							db.CreateChannel(ctx, virtualChannel(cmd)),
						).To(Succeed())
						fr := telem.UnaryFrame(cmd, telem.NewSeriesV[int64](1))
						low := open(ctx, "low", 1, cmd)
						MustSucceed(low.Write(ctx, fr))
						MustSucceed(low.Commit(ctx))
						high := open(ctx, "high", 2, cmd)
						expectUnauthorized(low.Write(ctx, fr))
						Expect(MustSucceed(low.Commit(ctx))).To(BeZero())
						Expect(high.Close()).To(Succeed())
						MustSucceed(low.Write(ctx, fr))
						MustSucceed(low.Commit(ctx))
						Expect(low.Close()).To(Succeed())
					},
				)
				It(
					"Should return an error from a one-shot write without control",
					func(ctx SpecContext) {
						high := open(ctx, "high", control.AuthorityAbsolute, ch)
						Expect(db.writeSeconds(ctx, []cesium.ChannelKey{ch}, 10)).
							To(MatchError(control.ErrUnauthorized))
						Expect(high.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, ch))
						Expect(f.HasData()).To(BeFalse())
					},
				)
				It(
					"Should not report control of a channel the writer never wrote to",
					func(ctx SpecContext) {
						controlled := db.createStored(ctx, telem.Int64T)
						low := open(ctx, "low", 1, controlled, ch)
						high := open(ctx, "high", 2, ch)
						MustSucceed(
							low.Write(
								ctx,
								low.frame([]cesium.ChannelKey{controlled}, 10),
							),
						)
						Expect(
							MustSucceed(low.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						Expect(high.Close()).To(Succeed())
						Expect(low.Close()).To(Succeed())
						f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, controlled))
						Expect(f.HasData()).To(BeTrue())
					},
				)
				It(
					"Should still commit the time groups under control",
					func(ctx SpecContext) {
						// Groups commit in map order, so this tries both orders.
						for range 64 {
							controlled := db.createStored(ctx, telem.Int64T)
							keys := []cesium.ChannelKey{controlled, ch}
							low := MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: control.Subject{
									Key:  "low",
									Name: "low",
								},
								Start:    10 * telem.SecondTS,
								Channels: keys,
								TimeGroups: [][]cesium.ChannelKey{
									{controlled},
									{ch},
								},
								Authorities: []control.Authority{1},
							}))
							MustSucceed(low.Write(ctx, low.frame(keys, 10)))
							high := open(ctx, "high", 2, ch)
							Expect(low.Commit(ctx)).Error().
								To(MatchError(control.ErrUnauthorized))
							Expect(high.Close()).To(Succeed())
							Expect(low.Close()).To(Succeed())
							f := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, controlled),
							)
							Expect(f.HasData()).To(BeTrue())
						}
					},
				)
			})

			Describe("Samples written before control moved", func() {
				var (
					db          *testDB
					src, d1, d2 cesium.ChannelKey
				)
				open := func(
					ctx SpecContext,
					key string,
					authority control.Authority,
					keys ...cesium.ChannelKey,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: key, Name: key},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						Authorities:    []control.Authority{authority},
					}))
				}
				// openOf opens a writer of keys that takes its time from src.
				openOf := func(
					ctx SpecContext,
					key string,
					authority control.Authority,
					keys ...cesium.ChannelKey,
				) *storageWriter {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: key, Name: key},
						Start:          10 * telem.SecondTS,
						Channels:       keys,
						TimeOf:         src,
						Authorities:    []control.Authority{authority},
					}))
				}
				stamp := func(ctx SpecContext, seconds ...telem.TimeStamp) {
					GinkgoHelper()
					Expect(db.writeSeconds(ctx, []cesium.ChannelKey{src}, seconds...)).
						To(Succeed())
				}
				read := func(
					ctx SpecContext,
					tr telem.TimeRange,
					key cesium.ChannelKey,
				) []telem.Series {
					GinkgoHelper()
					return MustSucceed(db.Read(ctx, tr, key)).Get(key).Series
				}
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})
				BeforeEach(func(ctx SpecContext) {
					src = db.createStored(ctx, telem.Int64T)
					d1 = db.createStored(ctx, telem.Int64T)
					d2 = db.createStored(ctx, telem.Int64T)
				})

				DescribeTable(
					"Should store nothing at close for a writer whose control moved "+
						"with no handoff",
					func(
						ctx SpecContext,
						move func(SpecContext) (low, high *storageWriter),
					) {
						low, high := move(ctx)
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d2)).To(BeEmpty())
					},
					Entry(
						"partial move",
						func(ctx SpecContext) (*storageWriter, *storageWriter) {
							GinkgoHelper()
							stamp(ctx, 10, 11, 12)
							low := openOf(ctx, "low", 1, d1, d2)
							MustSucceed(low.Write(
								ctx,
								low.frame([]cesium.ChannelKey{d1, d2}, 10, 11, 12),
							))
							return low, open(ctx, "high", 2, d1)
						},
					),
					Entry(
						"whole move",
						func(ctx SpecContext) (*storageWriter, *storageWriter) {
							GinkgoHelper()
							stamp(ctx, 10, 11)
							low := openOf(ctx, "low", 1, d1)
							MustSucceed(low.Write(
								ctx,
								low.frame([]cesium.ChannelKey{d1}, 10, 11),
							))
							return low, open(ctx, "high", 2, d1)
						},
					),
				)
				It(
					"Should keep the channels in control of a refused commit, and "+
						"drop at close a channel whose control moved with no handoff",
					func(ctx SpecContext) {
						stamp(ctx, 10, 11, 12)
						low := openOf(ctx, "low", 1, d1, d2)
						MustSucceed(low.Write(
							ctx,
							low.frame([]cesium.ChannelKey{d1, d2}, 10, 11, 12),
						))
						high := open(ctx, "high", 2, d1)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(control.ErrUnauthorized))
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d2)).
							To(ConsistOf(MatchSeriesDataV[int64](10, 11, 12)))
					},
				)
				It(
					"Should keep a data channel whose control moved through its last "+
						"commit, and drop its later samples",
					func(ctx SpecContext) {
						keys := []cesium.ChannelKey{d1, d2}
						low := open(ctx, "low", 1, keys...)
						MustSucceed(
							low.Write(ctx, low.frame(keys, 10, 11)),
						)
						Expect(MustSucceed(low.Commit(ctx))).
							To(Equal(11*telem.SecondTS + 1))
						MustSucceed(
							low.Write(ctx, low.frame(keys, 12)),
						)
						high := open(ctx, "high", 2, d1)
						Expect(low.Commit(ctx)).Error().
							To(MatchError(control.ErrUnauthorized))
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).
							To(ConsistOf(MatchSeriesDataV[int64](10, 11)))
					},
				)
				It(
					"Should drop at close a moved channel that waits for the "+
						"uncommitted stamps of its writer",
					func(ctx SpecContext) {
						keys := []cesium.ChannelKey{d1, d2}
						low := open(ctx, "low", 1, keys...)
						MustSucceed(
							low.Write(ctx, low.frame(keys, 10, 11)),
						)
						high := open(ctx, "high", 2, d1)
						Expect(low.Close()).To(Succeed())
						Expect(high.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d2)).To(BeEmpty())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
					},
				)
				DescribeTable(
					"Should store nothing at close on a channel that the writer never "+
						"controlled, when its holder closes in control with no commit",
					func(ctx SpecContext, holderStamps bool) {
						var holder *storageWriter
						if holderStamps {
							holder = open(ctx, "holder", 2, d1)
							MustSucceed(holder.Write(
								ctx,
								holder.frame([]cesium.ChannelKey{d1}, 10, 11),
							))
						} else {
							stamp(ctx, 10, 11)
							holder = openOf(ctx, "holder", 2, d1)
							MustSucceed(holder.Write(
								ctx,
								holder.frame([]cesium.ChannelKey{d1}, 10, 11),
							))
						}
						low := open(ctx, "low", 1, d1)
						Expect(low.Close()).To(Succeed())
						Expect(holder.Close()).To(Succeed())
						Expect(read(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
					},
					Entry("with the time of the holder stored", false),
					Entry("with stamps that the holder did not commit", true),
				)
			})

			Describe("Nominal", func() {
				var db *testDB
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					db = mustOpenDBOnFS(ctx, fs)
				})

				Describe("Single Channel, Two Writer Contention", func() {
					It(
						"Should correctly manage control authority between two writers",
						func(ctx SpecContext) {
							dataChKey := db.createStored(ctx, telem.Int64T)
							keys := []cesium.ChannelKey{dataChKey}
							start := telem.SecondTS * 10
							By("Opening the first writer")
							w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: control.Subject{Name: "Writer One"},
								Start:          start,
								Channels:       keys,
								Authorities: []control.Authority{
									control.AuthorityAbsolute - 2,
								},
								ErrOnUnauthorized: new(false),
							}))
							By("Opening the second writer")
							w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
								Start:          start,
								ControlSubject: control.Subject{Name: "Writer Two"},
								Channels:       keys,
								Authorities: []control.Authority{
									control.AuthorityAbsolute - 2,
								},
								ErrOnUnauthorized: new(false),
							}))
							updates, disconnect := observeControl(db)
							defer disconnect()

							By("Writing to the first writer")
							MustSucceed(w1.Write(ctx, w1.frame(keys, 10, 11, 12)))
							MustSucceed(w1.Commit(ctx))

							By("Failing to write to the second writer")
							w2Frame := w2.frame(keys, 13, 14, 15)

							expectUnauthorized(w2.Write(ctx, w2Frame))

							Expect(w2.SetAuthority(storageConfig{
								Authorities: []control.Authority{
									control.AuthorityAbsolute - 1,
								},
								ControlSubject: testSubject,
							})).To(Succeed())

							By("Propagating the control transfer")
							Eventually(ctx, updates).Should(Receive())

							By("Writing to the second writer")
							MustSucceed(w2.Write(ctx, w2Frame))

							By("Committing the second writer")
							Expect(
								MustSucceed(w2.Commit(ctx)),
							).To(Equal(telem.SecondTS*15 + 1))

							By("Shutting down the writers")
							Expect(w1.Close()).To(Succeed())
							Expect(w2.Close()).To(Succeed())

							By("Reading the data")
							f := MustSucceed(db.Read(
								ctx,
								start.SpanRange(10*telem.Second),
								dataChKey,
							))
							Expect(f.Get(dataChKey).Series).To(ConsistOf(
								MatchSeriesDataV[int64](10, 11, 12),
								MatchSeriesDataV[int64](13, 14, 15),
							))
						},
					)
				})

				Describe("Mismatched Authorization", func() {
					var (
						dataChKey, virtualChKey cesium.ChannelKey
						w1                      *storageWriter
						w2                      *storageWriter
						controlUpdates          <-chan controlUpdate
						disconnectControl       observe.Disconnect
					)
					BeforeEach(func(ctx SpecContext) {
						dataChKey = db.createStored(ctx, telem.Int64T)
						virtualChKey = GenerateChannelKey()
						Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
							Key:      virtualChKey,
							DataType: telem.Uint8T,
							Virtual:  true,
						})).To(Succeed())
						start := telem.SecondTS * 10
						By("Opening the first writer")
						w1 = MustOpen(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{Name: "Writer One"},
							Start:          start,
							Channels: []cesium.ChannelKey{
								virtualChKey,
								dataChKey,
							},
							Authorities:       []control.Authority{100},
							ErrOnUnauthorized: new(false),
						}))
						By("Opening the second writer")
						w2 = MustOpen(db.OpenWriter(ctx, storageConfig{
							Start:          start,
							ControlSubject: control.Subject{Name: "Writer Two"},
							Channels: []cesium.ChannelKey{
								dataChKey,
							},
							Authorities:       []control.Authority{0},
							ErrOnUnauthorized: new(false),
						}))
						controlUpdates, disconnectControl = observeControl(db)
						DeferCleanup(disconnectControl)
					})

					// Set up:
					// Writer 1: Virtual Channel, Persisted Channel
					// Writer 2: Persisted Channel
					//
					// Writer 1 starts of at authority 100 on all channels
					// Writer 1 writes - confirm successful receive
					// Writer 2 starts off at authority 0 on all channels
					// Writer 2 changes to authority 200
					// Writer 1 writes to virtual channel (no persisted) - confirm
					// successful write
					Specify(
						"One Virtual, One Persisted, Different Authorities, Partial Contention",
						func(ctx SpecContext) {
							By("Writing to the first writer")
							fr := MustSucceed(w1.Write(ctx, w1.frame(
								[]cesium.ChannelKey{dataChKey},
								11,
							).Append(virtualChKey, telem.NewSeriesV[uint8](1))))
							Expect(fr.Count()).To(Equal(3))

							Expect(w2.SetAuthority(storageConfig{
								Authorities: []control.Authority{200},
							})).To(Succeed())

							By("By propagating the control transfer")
							Eventually(ctx, controlUpdates).Should(Receive())

							By("Writing to the first writer")
							r := MustSucceed(w1.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{virtualChKey},
								[]telem.Series{telem.NewSeriesV[uint8](1)},
							)))
							Expect(r.Count()).To(Equal(1))
						},
					)

					It(
						"Should stream partially successful writes",
						func(ctx SpecContext) {
							Expect(w2.SetAuthority(storageConfig{
								Authorities: []control.Authority{200},
							})).To(Succeed())
							r, err := w1.Write(ctx, w1.frame(
								[]cesium.ChannelKey{dataChKey},
								11,
							).Append(virtualChKey, telem.NewSeriesV[uint8](1)))
							Expect(err).To(MatchError(control.ErrUnauthorized))
							Expect(r.Count()).To(Equal(1))
							Expect(
								r.Get(virtualChKey).Series[0],
							).To(MatchSeriesDataV[uint8](1))
						},
					)
				})
			})
		})
	}
})
