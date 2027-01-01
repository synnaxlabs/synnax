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
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("Commit that waits for its sync", func() {
	var (
		disk *Interceptor
		db   *testDB
		key  channel.Key
		// clock is the clock of key.
		clock     channel.Key
		requests  confluence.Inlet[writer.Request]
		responses confluence.Outlet[writer.Response]
		flow      signal.Context
		cancel    context.CancelFunc
		cfg       writer.Config
	)
	BeforeEach(func(ctx SpecContext) {
		disk = Intercept(xfs.NewMem())
		db = openClockedDB(ctx, disk, xtime.Real)
		key = channel.Key(db.createStored(ctx, telem.Int64T))
		cfg = writer.Config{
			ControlSubject:   control.Subject{Key: "live", Name: "live"},
			Keys:             channel.Keys{key},
			Start:            10 * telem.SecondTS,
			Mode:             writer.ModePersistStream,
			Authorities:      []control.Authority{100},
			EnableAutoCommit: new(false),
		}
	})
	JustBeforeEach(func(ctx SpecContext) {
		stream, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, cfg))
		clock = clocks[key]
		requests, responses = confluencetestutil.Attach(stream, 10)
		flow, cancel = signal.WithCancel(context.WithoutCancel(ctx))
		DeferCleanup(func() { cancel() })
		stream.Flow(flow, confluence.CloseOutputInletsOnExit())
	})
	// write writes one sample at second and waits for its relay.
	write := func(ctx context.Context, second int64) {
		GinkgoHelper()
		requests.Inlet() <- writer.Request{
			Command: writer.CommandWrite,
			Frame: frame.NewMulti(
				channel.Keys{clock, key},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(telem.TimeStamp(second)),
					telem.NewSeriesV(second),
				},
			),
		}
		Eventually(ctx, db.writes.Outlet()).Should(Receive())
	}
	commit := func() {
		requests.Inlet() <- writer.Request{Command: writer.CommandCommit}
	}
	receive := func(ctx context.Context) writer.Response {
		GinkgoHelper()
		var res writer.Response
		Eventually(ctx, responses.Outlet()).Should(Receive(&res))
		return res
	}
	end := func(second int64) telem.TimeStamp {
		return telem.TimeStamp(second)*telem.SecondTS + 1
	}

	It("Should relay later writes before the sync ends, and answer with what the "+
		"commit covers", func(ctx SpecContext) {
		write(ctx, 10)
		hold := disk.Hold(segmentSync)
		commit()
		Eventually(ctx, hold.Held).Should(BeClosed())
		db.full.Store(true)
		write(ctx, 11)
		db.full.Store(false)
		write(ctx, 12)
		Expect(responses.Outlet()).ToNot(Receive())
		hold.Release()
		res := receive(ctx)
		Expect(res.Command).To(Equal(writer.CommandCommit))
		Expect(res.Err).ToNot(HaveOccurred())
		Expect(res.Authorized).To(BeTrue())
		Expect(res.End).To(Equal(end(10)))
		// The write that the full disk did not store came after the commit.
		Expect(res.Unsaved).To(BeFalse())
		commit()
		res = receive(ctx)
		Expect(res.End).To(Equal(end(12)))
		Expect(res.Unsaved).To(BeTrue())
		requests.Close()
		Expect(flow.Wait()).To(Succeed())
	})

	It("Should set authority while the sync runs", func(ctx SpecContext) {
		write(ctx, 10)
		hold := disk.Hold(segmentSync)
		commit()
		Eventually(ctx, hold.Held).Should(BeClosed())
		requests.Inlet() <- writer.Request{
			Command: writer.CommandSetAuthority,
			Config:  writer.Config{Authorities: []control.Authority{50}},
		}
		Expect(receive(ctx).Command).To(Equal(writer.CommandSetAuthority))
		hold.Release()
		Expect(receive(ctx).Command).To(Equal(writer.CommandCommit))
		requests.Close()
		Expect(flow.Wait()).To(Succeed())
	})

	It("Should answer commits in order, and each one before the close",
		func(ctx SpecContext) {
			write(ctx, 10)
			hold := disk.Hold(segmentSync)
			commit()
			Eventually(ctx, hold.Held).Should(BeClosed())
			write(ctx, 11)
			commit()
			requests.Close()
			Consistently(responses.Outlet(), 20*time.Millisecond).ShouldNot(Receive())
			hold.Release()
			Expect(receive(ctx).End).To(Equal(end(10)))
			Expect(receive(ctx).End).To(Equal(end(11)))
			Expect(flow.Wait()).To(Succeed())
			Expect(responses.Outlet()).To(BeClosed())
		})

	It("Should answer the commit before an end of a domain that comes after it",
		func(ctx SpecContext) {
			write(ctx, 10)
			hold := disk.Hold(segmentSync)
			commit()
			Eventually(ctx, hold.Held).Should(BeClosed())
			write(ctx, 11)
			requests.Inlet() <- writer.Request{
				Command: writer.CommandEndDomain,
				Config:  writer.Config{Keys: channel.Keys{clock}},
			}
			Consistently(responses.Outlet(), 20*time.Millisecond).ShouldNot(Receive())
			hold.Release()
			res := receive(ctx)
			Expect(res.Command).To(Equal(writer.CommandCommit))
			Expect(res.End).To(Equal(end(10)))
			res = receive(ctx)
			Expect(res.Command).To(Equal(writer.CommandEndDomain))
			Expect(res.Err).ToNot(HaveOccurred())
			Expect(res.Authorized).To(BeTrue())
			requests.Close()
			Expect(flow.Wait()).To(Succeed())
		})

	It("Should end after its sync when the flow is canceled", func(ctx SpecContext) {
		write(ctx, 10)
		hold := disk.Hold(segmentSync)
		commit()
		Eventually(ctx, hold.Held).Should(BeClosed())
		cancel()
		ended := make(chan error, 1)
		go func() { ended <- flow.Wait() }()
		Consistently(ended, 20*time.Millisecond).ShouldNot(Receive())
		hold.Release()
		Eventually(ctx, ended).Should(Receive(MatchError(context.Canceled)))
	})

	It("Should return the error of a sync that fails after the flow is canceled",
		func(ctx SpecContext) {
			errSync := errors.New("the sync failed")
			held, free := make(chan struct{}), make(chan struct{})
			write(ctx, 10)
			enter := sync.OnceFunc(func() { close(held) })
			disk.Add(segmentSync, func(*Call, func() error) error {
				enter()
				<-free
				return errSync
			})
			commit()
			Eventually(ctx, held).Should(BeClosed())
			cancel()
			ended := make(chan error, 1)
			go func() { ended <- flow.Wait() }()
			Consistently(ended, 20*time.Millisecond).ShouldNot(Receive())
			close(free)
			Eventually(ctx, ended).Should(Receive(MatchError(errSync)))
		})

	Context("whose answer nothing receives", func() {
		JustBeforeEach(func(ctx SpecContext) {
			write(ctx, 10)
			// These answers fill responses and the two places before it, so the next
			// answer waits.
			for range cap(responses.Outlet()) + 2 {
				requests.Inlet() <- writer.Request{
					Command: writer.CommandSetAuthority,
					Config:  writer.Config{Authorities: []control.Authority{200}},
				}
			}
		})
		// stall sends requests until the writer takes no more.
		stall := func(ctx context.Context) {
			GinkgoHelper()
			Eventually(ctx, requests.Inlet()).
				WithPolling(time.Millisecond).
				ShouldNot(BeSent(writer.Request{Command: writer.CommandWrite}))
		}
		It("Should end when the flow is canceled", func(ctx SpecContext) {
			hold := disk.Hold(segmentSync)
			commit()
			Eventually(ctx, hold.Held).Should(BeClosed())
			hold.Release()
			stall(ctx)
			cancel()
			Expect(flow.Wait()).To(MatchError(context.Canceled))
		})
		It("Should end when the flow is canceled while the next commit waits",
			func(ctx SpecContext) {
				hold := disk.Hold(segmentSync)
				commit()
				Eventually(ctx, hold.Held).Should(BeClosed())
				commit()
				stall(ctx)
				cancel()
				hold.Release()
				Expect(flow.Wait()).To(MatchError(context.Canceled))
			})
	})

	Context("of a writer that syncs each write", func() {
		BeforeEach(func() {
			cfg.EnableAutoCommit = new(true)
			cfg.AutoIndexPersistInterval = writer.AlwaysIndexPersistOnAutoCommit
		})
		It("Should answer after the sync of the write, and sync nothing more",
			func(ctx SpecContext) {
				var syncs atomic.Int64
				disk.After(segmentSync, func() { syncs.Add(1) })
				hold := disk.Hold(segmentSync)
				write(ctx, 10)
				Eventually(ctx, hold.Held).Should(BeClosed())
				commit()
				Consistently(
					responses.Outlet(),
					20*time.Millisecond,
				).ShouldNot(Receive())
				hold.Release()
				Expect(receive(ctx).End).To(Equal(end(10)))
				// The clock and the data each have a segment.
				Expect(syncs.Load()).To(BeEquivalentTo(2))
				requests.Close()
				Expect(flow.Wait()).To(Succeed())
			})
	})

	It("Should fail the commit and the writes after it when its sync fails",
		func(ctx SpecContext) {
			errSync := errors.New("the sync failed")
			held, free := make(chan struct{}), make(chan struct{})
			write(ctx, 10)
			// The clock and the data each have a segment to sync.
			enter := sync.OnceFunc(func() { close(held) })
			disk.Add(segmentSync, func(*Call, func() error) error {
				enter()
				<-free
				return errSync
			})
			commit()
			Eventually(ctx, held).Should(BeClosed())
			write(ctx, 11)
			close(free)
			res := receive(ctx)
			Expect(res.Command).To(Equal(writer.CommandCommit))
			Expect(res.Err).To(MatchError(errSync))
			Expect(res.Authorized).To(BeFalse())
			Expect(res.End).To(BeZero())
			commit()
			Expect(receive(ctx).Err).To(MatchError(errSync))
			requests.Close()
			Expect(flow.Wait()).To(MatchError(errSync))
		})
})
