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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// expectClaimAfterClose expects a delete claim on key to fail while w holds it, and to
// succeed once w closes.
func expectClaimAfterClose(db *testDB, w *writer.Writer, key cesium.ChannelKey) {
	GinkgoHelper()
	keys := channel.Keys{channel.Key(key)}
	Expect(db.svc.ClaimDelete(keys)).Error().To(SatisfyAll(
		MatchError(cesium.ErrOpen),
		MatchError(fmt.Sprintf(
			"channel <%d>: there are 1 unclosed writers/iterators accessing it: %v",
			key,
			cesium.ErrOpen,
		)),
	))
	Expect(w.Close()).To(Succeed())
	release := MustSucceed(db.svc.ClaimDelete(keys))
	release()
}

var _ = Describe("Claim", func() {
	var (
		db   *testDB
		key  cesium.ChannelKey
		keys channel.Keys
		cfg  writer.Config
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		key = GenerateChannelKey()
		Expect(db.CreateChannel(ctx, virtualChannel(key))).To(Succeed())
		keys = channel.Keys{channel.Key(key)}
		cfg = writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
		}
	})

	// openAsync opens a writer of cfg in the background and returns the channel that
	// receives the error of the open, closing the writer when the open succeeds.
	openAsync := func(ctx context.Context) <-chan error {
		opened := make(chan error, 1)
		go func() {
			w, err := db.svc.Open(context.WithoutCancel(ctx), cfg)
			if err == nil {
				err = w.Close()
			}
			opened <- err
		}()
		return opened
	}

	It("Should refuse a claim on a leased virtual channel that a writer holds", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
		expectClaimAfterClose(db, w, key)
	})

	It("Should release the hold of a persist only writer when it closes", func(
		ctx SpecContext,
	) {
		cfg.Mode = writer.ModePersistOnly
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
		Expect(db.svc.ClaimDelete(keys)).Error().To(MatchError(cesium.ErrOpen))
		Expect(w.Close()).To(Succeed())
		release := MustSucceed(db.svc.ClaimDelete(keys))
		release()
	})

	Describe("For a change of the unit", func() {
		refusal := func(name string) OmegaMatcher {
			return SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot change the unit while "+strconv.Quote(name)+
						" has the channel open: stop it, change the unit, then "+
						"start it again",
				)),
			)
		}

		It("Should name a writer that has the channel open", func(ctx SpecContext) {
			cfg.ControlSubject = control.Subject{Key: "task-1", Name: "PT Read"}
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			Expect(db.svc.ClaimUnit(keys[0])).Error().To(refusal("PT Read"))
			Expect(w.Close()).To(Succeed())
			release := MustSucceed(db.svc.ClaimUnit(keys[0]))
			release()
		})

		It("Should let the unit change while the only writer names its own", func(
			ctx SpecContext,
		) {
			db.addUnit(keys[0], 1, "psi")
			cfg.Units = map[channel.Key]string{keys[0]: "psi"}
			named := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			release := MustSucceed(db.svc.ClaimUnit(keys[0]))
			release()
			cfg.ControlSubject = control.Subject{Key: "second", Name: "Second"}
			cfg.Units = map[channel.Key]string{keys[0]: " "}
			second := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			Expect(db.svc.ClaimUnit(keys[0])).Error().To(refusal("Second"))
			Expect(second.Close()).To(Succeed())
			Expect(named.Close()).To(Succeed())
		})

		DescribeTable("Should let the unit change while the writer names a key",
			func(ctx SpecContext, unit uint16) {
				db.addUnit(keys[0], 1, "psi")
				cfg.UnitKeys = map[channel.Key]uint16{keys[0]: unit}
				w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
				release := MustSucceed(db.svc.ClaimUnit(keys[0]))
				release()
				Expect(w.Close()).To(Succeed())
			},
			Entry("Of a unit that the channel had", uint16(1)),
			Entry("Of samples with no unit", uint16(0)),
		)

		It("Should name the writer that is left when another one closes", func(
			ctx SpecContext,
		) {
			cfg.ControlSubject = control.Subject{Key: "first", Name: "First"}
			first := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			cfg.ControlSubject = control.Subject{Key: "second", Name: "Second"}
			second := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			Expect(first.Close()).To(Succeed())
			Expect(db.svc.ClaimUnit(keys[0])).Error().To(refusal("Second"))
			Expect(second.Close()).To(Succeed())
		})

		It("Should make a writer that opens wait for the claim", func(
			ctx SpecContext,
		) {
			release := MustSucceed(db.svc.ClaimUnit(keys[0]))
			opened := openAsync(ctx)
			Consistently(opened).ShouldNot(Receive())
			release()
			Expect(receive(ctx, opened)).To(Succeed())
		})
	})

	It("Should open a writer once the claim it waits on releases", func(
		ctx SpecContext,
	) {
		release := MustSucceed(db.svc.ClaimDelete(keys))
		opened := openAsync(ctx)
		Consistently(opened).ShouldNot(Receive())
		release()
		Expect(receive(ctx, opened)).To(Succeed())
	})

	It("Should keep a writer waiting while an earlier claim holds after a later one "+
		"releases", func(ctx SpecContext) {
		earlier := MustSucceed(db.svc.ClaimDelete(keys))
		later := MustSucceed(db.svc.ClaimDelete(keys))
		opened := openAsync(ctx)
		later()
		Consistently(opened).ShouldNot(Receive())
		earlier()
		Expect(receive(ctx, opened)).To(Succeed())
	})

	It(
		"Should fail as not found a writer that waits out a claim whose delete "+
			"removed the channel",
		func(ctx SpecContext) {
			release := MustSucceed(db.svc.ClaimDelete(keys))
			opened := openAsync(ctx)
			Consistently(opened).ShouldNot(Receive())
			db.dropRecord(key)
			release()
			var err error
			Eventually(ctx, opened).Should(Receive(&err))
			Expect(err).To(SatisfyAll(
				MatchError(cesium.ErrChannelNotFound),
				MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", key))),
			))
		},
	)

	It("Should stop waiting on a claim when the open's context ends", func(
		ctx SpecContext,
	) {
		release := MustSucceed(db.svc.ClaimDelete(keys))
		defer release()
		openCtx, cancel := context.WithCancel(ctx)
		cancel()
		Expect(db.svc.Open(openCtx, cfg)).Error().To(MatchError(context.Canceled))
	})
})

var _ = Describe("Delete claim on a stored channel", func() {
	var (
		db   *testDB
		key  cesium.ChannelKey
		keys channel.Keys
		cfg  writer.Config
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		key = db.createStored(ctx, telem.Int64T)
		keys = channel.Keys{channel.Key(key)}
		cfg = writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
		}
	})

	// openAsync opens a writer of cfg in the background and returns the channel that
	// receives the error of the open, closing the writer when the open succeeds.
	openAsync := func(ctx context.Context) <-chan error {
		opened := make(chan error, 1)
		go func() {
			w, err := db.svc.Open(context.WithoutCancel(ctx), cfg)
			if err == nil {
				err = w.Close()
			}
			opened <- err
		}()
		return opened
	}

	It("Should refuse a claim on a stored channel that a writer holds", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(ctx, cfg))
		expectClaimAfterClose(db, w, key)
	})

	It(
		"Should fail as not found a writer that waits out a claim whose delete "+
			"removed the channel",
		func(ctx SpecContext) {
			release := MustSucceed(db.svc.ClaimDelete(keys))
			opened := openAsync(ctx)
			Consistently(opened).ShouldNot(Receive())
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			db.dropRecord(key)
			release()
			Eventually(
				ctx,
				opened,
			).Should(Receive(MatchError(cesium.ErrChannelNotFound)))
		},
	)

	It(
		"Should fail as not found, and hold no channel, when a delete removes the "+
			"time_of source while the open waits",
		func(ctx SpecContext) {
			source := db.createStored(ctx, telem.Int64T)
			cfg.TimeOf = channel.Key(source)
			release := MustSucceed(db.svc.ClaimDelete(keys))
			opened := openAsync(ctx)
			Consistently(opened).ShouldNot(Receive())
			Expect(db.Delete([]cesium.ChannelKey{source})).To(Succeed())
			db.dropRecord(source)
			release()
			var err error
			Eventually(ctx, opened).Should(Receive(&err))
			Expect(err).To(MatchError(cesium.ErrChannelNotFound))
			Expect(
				MustBeOK(errors.AsType[channel.Error](err)).Key,
			).To(Equal(cfg.TimeOf))
			release = MustSucceed(db.svc.ClaimDelete(keys))
			release()
		},
	)
})

var _ = Describe("A refused delete names the writer that holds the time range",
	func() {
		var (
			host testutil.Node
			keys channel.Keys
		)
		BeforeEach(func(ctx SpecContext) {
			host = testutil.NewNode(ctx)
			keys = createData(ctx, host, "named_holder")
		})
		open := func(
			ctx SpecContext,
			subject control.Subject,
			start telem.TimeStamp,
			mode writer.Mode,
		) *writer.Writer {
			GinkgoHelper()
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				ControlSubject:   subject,
				Keys:             keys,
				Start:            start,
				Mode:             mode,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			return w
		}
		// write writes one sample at each of seconds.
		write := func(w *writer.Writer, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(clockedFrame(w, keys, seconds...))).To(BeTrue())
		}
		heldBy := func(subject control.Subject) string {
			return fmt.Sprintf("because writer %v holds it", subject)
		}

		It("Should name a writer whose domain starts before the start it opened at",
			func(ctx SpecContext) {
				early := control.Subject{Key: "early", Name: "Early"}
				w := open(ctx, early, 10*telem.SecondTS, 0)
				write(w, 5, 6, 7)
				Expect(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "backfill", Name: "Backfill"},
					Keys:           keys,
					Start:          8 * telem.SecondTS,
					Mode:           writer.ModePersistOnly,
				})).Error().To(SatisfyAll(
					MatchError(control.ErrUnauthorized),
					MatchError(ContainSubstring(heldBy(early))),
				))
			})

		It("Should name the persist only writer that holds a time range, not a live "+
			"writer that opened before it", func(ctx SpecContext) {
			live := control.Subject{Key: "live", Name: "Live"}
			liveW := open(ctx, live, 10*telem.SecondTS, 0)
			write(liveW, 100, 101)
			backfill := control.Subject{Key: "backfill", Name: "Backfill"}
			backfillW := open(
				ctx,
				backfill,
				1*telem.SecondTS,
				writer.ModePersistOnly,
			)
			write(backfillW, 1, 2, 3)
			_, authorized := MustSucceed2(backfillW.Commit())
			Expect(authorized).To(BeTrue())
			Expect(host.Framer.DeleteTimeRange(
				ctx,
				keys,
				(1 * telem.SecondTS).Range(5*telem.SecondTS),
			)).To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(ContainSubstring(heldBy(backfill))),
				Not(MatchError(ContainSubstring(heldBy(live)))),
			))
		})
	})
