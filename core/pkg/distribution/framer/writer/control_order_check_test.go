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
	"path"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// persistHold holds each sync of a data file in the directory dir while armed, until
// release runs. A close persists its writes by syncing their data files first.
type persistHold struct {
	dir     string
	armed   atomic.Bool
	entered chan struct{}
	release func()
	held    chan struct{}
}

func newPersistHold(key channel.Key) *persistHold {
	h := &persistHold{
		dir:     strconv.FormatUint(uint64(key), 10),
		entered: make(chan struct{}, 1),
		held:    make(chan struct{}),
	}
	h.release = sync.OnceFunc(func() { close(h.held) })
	return h
}

// persistFS is a file system whose data files wait on a persistHold. Cesium opens a
// data file through a channel's sub FS or by its path from the root.
type persistFS struct {
	xfs.FS
	hold *persistHold
	at   string
}

func (f persistFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return persistFS{FS: sub, hold: f.hold, at: path.Base(name)}, nil
}

func (f persistFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	dir := f.at
	if d := path.Dir(name); d != "." {
		dir = path.Base(d)
	}
	if err != nil || dir != f.hold.dir || !domainDataFile.MatchString(path.Base(name)) {
		return file, err
	}
	return persistFile{File: file, hold: f.hold}, nil
}

type persistFile struct {
	xfs.File
	hold *persistHold
}

func (f persistFile) Sync() error {
	if f.hold.armed.Load() {
		select {
		case f.hold.entered <- struct{}{}:
		default:
		}
		<-f.hold.held
	}
	return f.File.Sync()
}

// controlRecorder holds each batch of control transfers that a service delivers.
type controlRecorder struct {
	mu      sync.Mutex
	updates []writer.ControlUpdate
}

func (r *controlRecorder) record(_ context.Context, u writer.ControlUpdate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, u)
}

func (r *controlRecorder) batches() []writer.ControlUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.updates)
}

// virtualRecords resolves the records of virtual channels, which Cesium does not store.
type virtualRecords map[channel.Key]channel.Channel

func (r virtualRecords) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	records := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if ch, ok := r[k]; ok {
			records[k] = ch
		}
	}
	return records, nil
}

func newVirtualRecords(keys ...channel.Key) virtualRecords {
	r := make(virtualRecords, len(keys))
	for _, k := range keys {
		r[k] = channel.Channel{
			Leaseholder: k.Lease(),
			LocalKey:    k.LocalKey(),
			DataType:    telem.Int64T,
			Virtual:     true,
		}
	}
	return r
}

// parkedOpen is an open of a writer that waits on a park.
type parkedOpen struct {
	p    *park
	done chan struct{}
	w    *writer.Writer
	err  error
}

// finish releases the park and returns the result of the open.
func (o *parkedOpen) finish() (*writer.Writer, error) {
	GinkgoHelper()
	o.p.release()
	Eventually(o.done).WithTimeout(5 * time.Second).Should(BeClosed())
	return o.w, o.err
}

var _ = Describe("Check: control transfers reach observers as core/v0.62.0", func() {
	var (
		db     *cesium.DB
		svc    *writer.Service
		writes *confluence.Stream[relay.Response]
		rec    *controlRecorder
		holdA  *persistHold
		idxA   = channel.NewKey(1, 1)
		dataA  = channel.NewKey(1, 2)
		idxB   = channel.NewKey(1, 3)
		dataB  = channel.NewKey(1, 6)
		v      = channel.NewKey(1, 4)
		v2     = channel.NewKey(1, 5)
		labels = map[channel.Key]string{
			idxA:  "idxA",
			dataA: "dataA",
			idxB:  "idxB",
			dataB: "dataB",
			v:     "v",
			v2:    "v2",
		}
	)
	BeforeEach(func(ctx SpecContext) {
		holdA = newPersistHold(idxA)
		fsys := persistFS{FS: xfs.NewMem(), hold: holdA}
		db = MustOpenContext(cesium.Open(ctx, "db", cesium.WithFS(fsys)))
		StartRun(db.Run)
		Expect(db.CreateChannel(
			ctx,
			indexChannel(idxA),
			dataChannel(dataA, idxA),
			indexChannel(idxB),
			dataChannel(dataB, idxB),
		)).To(Succeed())
		writes = confluence.NewStream[relay.Response](100)
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       writes,
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		svc.SetChannelResolver(newVirtualRecords(v, v2))
		rec = &controlRecorder{}
		DeferCleanup(svc.OnControlUpdate(rec.record))
		DeferCleanup(holdA.release)
	})
	open := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		return MustSucceed(svc.Open(context.WithoutCancel(ctx), cfg))
	}
	holder := func(s *writer.ControlState) string {
		if s == nil {
			return "none"
		}
		return fmt.Sprintf("%s@%d", s.Subject.Name, s.Authority)
	}
	resource := func(t control.Transfer[channel.Key]) channel.Key {
		if t.From != nil {
			return t.From.Resource
		}
		return t.To.Resource
	}
	describe := func(t control.Transfer[channel.Key]) string {
		return fmt.Sprintf(
			"%s %s -> %s",
			labels[resource(t)],
			holder(t.From),
			holder(t.To),
		)
	}
	// batches returns the delivered transfers, one slice per batch.
	batches := func() [][]string {
		updates := rec.batches()
		out := make([][]string, 0, len(updates))
		for _, u := range updates {
			out = append(out, lo.Map(
				u.Transfers,
				func(t control.Transfer[channel.Key], _ int) string { return describe(t) },
			))
		}
		return out
	}
	// delivered returns each delivered transfer in the order of delivery.
	delivered := func() []string { return slices.Concat(batches()...) }
	// expectChain asserts that each delivered transfer starts at the holder that the
	// transfers before it left, and that the last holders are the service's states.
	expectChain := func() {
		GinkgoHelper()
		held := make(map[string]string)
		for _, u := range rec.batches() {
			for _, t := range u.Transfers {
				label := labels[resource(t)]
				was, ok := held[label]
				if !ok {
					was = "none"
				}
				Expect(holder(t.From)).To(
					Equal(was),
					"%q starts at a holder that the transfers before it did not leave: %v",
					describe(t),
					delivered(),
				)
				held[label] = holder(t.To)
			}
		}
		maps.DeleteFunc(held, func(_, h string) bool { return h == "none" })
		states := make(map[string]string)
		for _, s := range svc.ControlStates() {
			states[labels[s.Resource]] = holder(&s)
		}
		Expect(held).To(Equal(states), "delivered %v", delivered())
	}

	Describe("Opens that fail on a gate", func() {
		It("Should deliver nothing and close the Cesium writer", func(ctx SpecContext) {
			b := open(ctx, controlConfig("b", 3, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			cfg := controlConfig("a", 1, idxA, v)
			cfg.ErrOnUnauthorized = new(true)
			Expect(svc.Open(ctx, cfg)).Error().To(MatchError(control.ErrUnauthorized))
			Expect(batches()).To(Equal([][]string{{"v none -> b@3"}}))
			expectChain()
			c := open(ctx, controlConfig("c", 1, idxA))
			Expect(c.Write(frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(10)))).
				To(BeTrue())
			_, authorized := MustSucceed2(c.Commit())
			Expect(authorized).To(BeTrue())
			Expect(c.Close()).To(Succeed())
		})
	})

	Describe("Opens that fail in Cesium", func() {
		// store commits a sample to idxA at 10s and closes, so that Cesium refuses a
		// later open of idxA at 10s. It returns the number of batches it delivered.
		store := func(ctx SpecContext) int {
			GinkgoHelper()
			s := open(ctx, controlConfig("s", 1, idxA))
			Expect(s.Write(frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(10)))).
				To(BeTrue())
			_, authorized := MustSucceed2(s.Commit())
			Expect(authorized).To(BeTrue())
			Expect(s.Close()).To(Succeed())
			return len(batches())
		}
		overlaps := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("overlaps with existing data")),
		)

		It("Should deliver nothing for an open that fails in Cesium, and deliver "+
			"the open of a lower writer after it", func(ctx SpecContext) {
			from := store(ctx)
			Expect(svc.Open(ctx, controlConfig("a", 2, v, idxA))).Error().
				To(overlaps)
			b := open(ctx, controlConfig("b", 1, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			Expect(batches()[from:]).To(Equal([][]string{{"v none -> b@1"}}))
			expectChain()
		})

		It("Should deliver nothing for an open that fails in Cesium while another "+
			"writer holds its channel, and deliver the close of that writer",
			func(ctx SpecContext) {
				from := store(ctx)
				b := open(ctx, controlConfig("b", 1, v))
				Expect(svc.Open(ctx, controlConfig("a", 2, v, idxA))).Error().
					To(overlaps)
				Expect(b.Close()).To(Succeed())
				Expect(batches()[from:]).To(Equal([][]string{
					{"v none -> b@1"},
					{"v b@1 -> none"},
				}))
				expectChain()
			})
	})

	Describe("Closes that persist in Cesium", func() {
		It("Should release and deliver control by the end of the Cesium close, and "+
			"accept the writes of the next holder", func(ctx SpecContext) {
			cfg := controlConfig("a", 2, idxA, v)
			cfg.EnableAutoCommit = new(true)
			cfg.AutoIndexPersistInterval = telem.TimeSpanMax
			a := open(ctx, cfg)
			Expect(a.Write(frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(10, 11)))).
				To(BeTrue())
			b := open(ctx, controlConfig("b", 1, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			holdA.armed.Store(true)
			closed := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				closed <- a.Close()
			}()
			Eventually(ctx, holdA.entered).Should(Receive())
			// The close MAY release control after the sync that the hold holds, as it
			// waits for a slow disk.
			holdA.release()
			Expect(receive(ctx, closed)).To(Succeed())
			Expect(delivered()[2:]).To(ConsistOf(
				"idxA a@2 -> none",
				"v a@2 -> b@1",
			))
			Expect(b.Write(frame.NewUnary(v, telem.NewSeriesV[int64](7)))).To(BeTrue())
			Eventually(ctx, writes.Outlet()).Should(Receive(WithTransform(
				func(r relay.Response) int64 { return r.Frame.Get(v).Len() },
				BeEquivalentTo(1),
			)))
			expectChain()
		})

		It("Should accept and keep the writes of another writer to a group that the "+
			"closing writer shares, while its close persists", func(ctx SpecContext) {
			cfg := controlConfig("a", 2, idxA, idxB, dataB)
			cfg.EnableAutoCommit = new(true)
			cfg.AutoIndexPersistInterval = telem.TimeSpanMax
			a := open(ctx, cfg)
			Expect(a.Write(frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(10, 11)))).
				To(BeTrue())
			b := open(ctx, controlConfig("b", 1, idxB, dataB))
			holdA.armed.Store(true)
			closed := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				closed <- a.Close()
			}()
			Eventually(ctx, holdA.entered).Should(Receive())
			// The write and the commit of b MAY wait for the sync that the close of a
			// holds in the shared group, as they wait for a slow disk.
			type result struct {
				end        telem.TimeStamp
				authorized bool
				err        error
			}
			committed := make(chan result, 1)
			go func() {
				defer GinkgoRecover()
				Expect(b.Write(frame.NewMulti(
					channel.Keys{idxB, dataB},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10),
						telem.NewSeriesV[int64](1),
					},
				))).To(BeTrue())
				end, authorized, err := b.Commit()
				committed <- result{end, authorized, err}
			}()
			select {
			case <-committed:
			case <-time.After(500 * time.Millisecond):
			}
			holdA.release()
			var r result
			Eventually(ctx, committed).Should(Receive(&r))
			Expect(r.err).ToNot(HaveOccurred())
			Expect(r.authorized).To(BeTrue())
			Expect(r.end).ToNot(BeZero())
			Expect(receive(ctx, closed)).To(Succeed())
			Expect(b.Close()).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(dataB)))
			Expect(fr.Get(uint32(dataB)).Len()).To(BeEquivalentTo(1))
			expectChain()
		})
	})

	Describe("Answers after a sticky error", func() {
		It("Should answer every later command authorized, with the error",
			func(ctx SpecContext) {
				keys := channel.Keys{idxA, dataA}
				stream := MustSucceed(
					svc.NewStream(ctx, controlConfig("a", 1, keys...)),
				)
				sCtx, cancel := signal.Isolated()
				DeferCleanup(cancel)
				requests, responses := confluencetestutil.Attach(stream, 10)
				stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				requests.Inlet() <- writer.Request{
					Command: writer.CommandWrite,
					Frame: frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(10),
						telem.NewSeriesV[float64](1),
					}),
				}
				var res writer.Response
				Eventually(ctx, responses.Outlet()).Should(Receive(&res))
				Expect(res.Command).To(Equal(writer.CommandWrite))
				Expect(res.Authorized).To(BeFalse())
				Expect(res.Err).To(MatchError(validate.ErrValidation))
				later := []writer.Request{
					{Command: writer.CommandCommit},
					{
						Command: writer.CommandSetAuthority,
						Config:  writer.Config{Authorities: []control.Authority{2}},
					},
					{
						Command: writer.CommandEndDomain,
						Config:  writer.Config{Keys: channel.Keys{idxA}},
					},
					{
						Command: writer.CommandWrite,
						Frame: frame.NewMulti(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(11),
							telem.NewSeriesV[int64](1),
						}),
					},
				}
				for _, req := range later {
					requests.Inlet() <- req
					Eventually(ctx, responses.Outlet()).Should(Receive(&res))
					Expect(res.Command).To(Equal(req.Command))
					Expect(res.Authorized).To(BeTrue(), "%v", req.Command)
					Expect(res.End).To(BeZero())
					Expect(res.Err).To(MatchError(validate.ErrValidation))
				}
				requests.Close()
				confluence.Drain(responses)
				Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
			})
	})

	Describe("One batch per call", func() {
		It("Should deliver an open as one batch, indexes and virtual channels "+
			"first", func(ctx SpecContext) {
			a := open(ctx, controlConfig("a", 1, dataA, v, idxA))
			DeferCleanup(func() { Expect(a.Close()).To(Succeed()) })
			Expect(batches()).To(Equal([][]string{
				{"v none -> a@1", "idxA none -> a@1", "dataA none -> a@1"},
			}))
		})

		It("Should deliver a set authority as one batch of the transfers that "+
			"occurred, and nothing when none did", func(ctx SpecContext) {
			a := open(ctx, controlConfig("a", 1, idxA, dataA, v))
			DeferCleanup(func() { Expect(a.Close()).To(Succeed()) })
			b := open(ctx, controlConfig("b", 2, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			Expect(a.SetAuthority(writer.Config{
				Authorities: []control.Authority{3},
			})).To(Succeed())
			Expect(a.SetAuthority(writer.Config{
				Authorities: []control.Authority{3},
			})).To(Succeed())
			got := batches()
			Expect(got).To(HaveLen(3))
			Expect(got[2]).To(ConsistOf(
				"idxA a@1 -> a@3",
				"dataA a@1 -> a@3",
				"v b@2 -> a@3",
			))
		})

		It("Should deliver a close as one batch", func(ctx SpecContext) {
			a := open(ctx, controlConfig("a", 2, idxA, v))
			b := open(ctx, controlConfig("b", 1, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			Expect(a.Close()).To(Succeed())
			got := batches()
			Expect(got).To(HaveLen(2))
			Expect(got[1]).To(ConsistOf("idxA a@2 -> none", "v a@2 -> b@1"))
		})
	})

	Describe("Synchronous delivery", func() {
		It("Should let a handler read the control states", func(ctx SpecContext) {
			var seen atomic.Int64
			DeferCleanup(svc.OnControlUpdate(
				func(context.Context, writer.ControlUpdate) {
					seen.Store(int64(len(svc.ControlStates())))
				},
			))
			opened := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				opened <- open(ctx, controlConfig("a", 1, v))
			}()
			var a *writer.Writer
			Eventually(ctx, opened).Should(Receive(&a))
			Expect(a.Close()).To(Succeed())
			Expect(seen.Load()).To(BeZero())
		})

		// openHeld opens a writer x on v while a handler holds the first control
		// update until release runs. It returns once the handler holds the update.
		openHeld := func(ctx SpecContext) (<-chan *writer.Writer, func()) {
			GinkgoHelper()
			entered, unblock := make(chan struct{}), make(chan struct{})
			var first atomic.Bool
			DeferCleanup(svc.OnControlUpdate(
				func(context.Context, writer.ControlUpdate) {
					if first.CompareAndSwap(false, true) {
						close(entered)
						<-unblock
					}
				},
			))
			release := sync.OnceFunc(func() { close(unblock) })
			DeferCleanup(release)
			xOpened := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				xOpened <- open(ctx, controlConfig("x", 1, v))
			}()
			Eventually(ctx, entered).Should(BeClosed())
			return xOpened, release
		}

		It("Should deliver the transfers of an open before it returns while a "+
			"handler holds another delivery", func(ctx SpecContext) {
			xOpened, release := openHeld(ctx)
			type returned struct {
				w     *writer.Writer
				lines []string
			}
			yOpened := make(chan returned, 1)
			go func() {
				defer GinkgoRecover()
				w := open(ctx, controlConfig("y", 1, v2))
				yOpened <- returned{w: w, lines: delivered()}
			}()
			var y returned
			Eventually(ctx, yOpened).Should(Receive(&y))
			Expect(y.lines).To(ContainElement("v2 none -> y@1"))
			release()
			var x *writer.Writer
			Eventually(ctx, xOpened).Should(Receive(&x))
			Expect(x.Close()).To(Succeed())
			Expect(y.w.Close()).To(Succeed())
		})

		It("Should answer the control states while a handler holds a delivery",
			func(ctx SpecContext) {
				xOpened, release := openHeld(ctx)
				states := make(chan int, 1)
				go func() { states <- len(svc.ControlStates()) }()
				Expect(receive(ctx, states)).To(Equal(1))
				release()
				var x *writer.Writer
				Eventually(ctx, xOpened).Should(Receive(&x))
				Expect(x.Close()).To(Succeed())
			})
	})
})
