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
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

var errDomainOpen = errors.New("domain file open failed")

// failFS is a file system whose open of a domain data file in the directory dir fails
// while armed.
type failFS struct {
	xfs.FS
	armed *atomic.Bool
	dir   string
	at    string
}

func (f failFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return failFS{FS: sub, armed: f.armed, dir: f.dir, at: path.Base(name)}, nil
}

func (f failFS) Open(name string, flag int) (xfs.File, error) {
	if f.at == f.dir && f.armed.Load() && domainDataFile.MatchString(name) {
		return nil, errDomainOpen
	}
	return f.FS.Open(name, flag)
}

// persistHold holds each truncate of the index file in the directory dir while armed,
// until release runs. A persist of the index truncates the file first.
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

// persistFS is a file system whose index files wait on a persistHold.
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
	if err != nil || f.at != f.hold.dir || name != "index.domain" {
		return file, err
	}
	return persistFile{File: file, hold: f.hold}, nil
}

type persistFile struct {
	xfs.File
	hold *persistHold
}

func (f persistFile) Truncate(size int64) error {
	if f.hold.armed.Load() {
		select {
		case f.hold.entered <- struct{}{}:
		default:
		}
		<-f.hold.held
	}
	return f.File.Truncate(size)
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
		parkA  *park
		parkB  *park
		failA  *atomic.Bool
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
		parkA, parkB = newPark(idxA), newPark(idxB)
		failA = &atomic.Bool{}
		holdA = newPersistHold(idxA)
		held := persistFS{FS: xfs.NewMem(), hold: holdA}
		failing := failFS{
			FS:    held,
			armed: failA,
			dir:   strconv.FormatUint(uint64(idxA), 10),
		}
		parked := parkFS{FS: failing, park: parkB}
		fsys := parkFS{FS: parked, park: parkA}
		db = MustOpen(cesium.Open(ctx, "db", cesium.WithFS(fsys)))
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
		DeferCleanup(parkA.release)
		DeferCleanup(parkB.release)
		DeferCleanup(holdA.release)
	})
	config := func(
		name string,
		auth control.Authority,
		keys ...channel.Key,
	) writer.Config {
		return writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			Start:            10 * telem.SecondTS,
			Authorities:      []control.Authority{auth},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}
	}
	open := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		return MustSucceed(svc.Open(context.WithoutCancel(ctx), cfg))
	}
	// openParked opens a writer on cfg in the background and returns once its Cesium
	// open waits on p.
	openParked := func(ctx SpecContext, p *park, cfg writer.Config) *parkedOpen {
		GinkgoHelper()
		p.armed.Store(true)
		o := &parkedOpen{p: p, done: make(chan struct{})}
		go func() {
			defer GinkgoRecover()
			defer close(o.done)
			o.w, o.err = svc.Open(context.WithoutCancel(ctx), cfg)
		}()
		Eventually(ctx, p.entered).Should(Receive())
		DeferCleanup(func() {
			if w, err := o.finish(); err == nil {
				Expect(w.Close()).To(Succeed())
			}
		})
		return o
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

	Describe("Opens that wait on Cesium", func() {
		It("Should hold no control while the Cesium open waits, so a higher writer "+
			"that opens meanwhile takes control from no one", func(ctx SpecContext) {
			a := openParked(ctx, parkA, config("a", 1, v, idxA))
			b := open(ctx, config("b", 2, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			Expect(svc.ControlStates()).To(HaveLen(1))
			MustSucceed(a.finish())
			Expect(batches()).To(Equal([][]string{
				{"v none -> b@2"},
				{"idxA none -> a@1"},
			}))
			expectChain()
		})

		It("Should deliver two waiting opens in the order their Cesium opens "+
			"returned", func(ctx SpecContext) {
			a := openParked(ctx, parkA, config("a", 1, v, idxA))
			b := openParked(ctx, parkB, config("b", 2, v, idxB))
			MustSucceed(b.finish())
			MustSucceed(a.finish())
			Expect(batches()).To(Equal([][]string{
				{"v none -> b@2", "idxB none -> b@2"},
				{"idxA none -> a@1"},
			}))
			expectChain()
		})

		It("Should deliver a set authority while an open waits on Cesium before "+
			"the transfers of that open", func(ctx SpecContext) {
			b := open(ctx, config("b", 1, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			a := openParked(ctx, parkA, config("a", 2, v, idxA))
			Expect(b.SetAuthority(writer.Config{
				Authorities: []control.Authority{3},
			})).To(Succeed())
			MustSucceed(a.finish())
			Expect(batches()).To(Equal([][]string{
				{"v none -> b@1"},
				{"v b@1 -> b@3"},
				{"idxA none -> a@2"},
			}))
			expectChain()
		})

		It("Should deliver a close while an open waits on Cesium before the "+
			"transfers of that open", func(ctx SpecContext) {
			a := openParked(ctx, parkA, config("a", 1, v, idxA))
			b := open(ctx, config("b", 2, v))
			Expect(b.Close()).To(Succeed())
			MustSucceed(a.finish())
			Expect(batches()).To(Equal([][]string{
				{"v none -> b@2"},
				{"v b@2 -> none"},
				{"v none -> a@1", "idxA none -> a@1"},
			}))
			expectChain()
		})

		It("Should deliver nothing for an open that fails in Cesium while a lower "+
			"writer opens", func(ctx SpecContext) {
			failA.Store(true)
			a := openParked(ctx, parkA, config("a", 2, v, idxA))
			b := open(ctx, config("b", 1, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			Expect(a.finish()).Error().To(MatchError(ContainSubstring(
				errDomainOpen.Error(),
			)))
			Expect(batches()).To(Equal([][]string{{"v none -> b@1"}}))
			expectChain()
		})

		It("Should deliver nothing for an open that fails in Cesium after the "+
			"holder of its channel closes", func(ctx SpecContext) {
			b := open(ctx, config("b", 1, v))
			failA.Store(true)
			a := openParked(ctx, parkA, config("a", 2, v, idxA))
			Expect(b.Close()).To(Succeed())
			Expect(a.finish()).Error().To(MatchError(ContainSubstring(
				errDomainOpen.Error(),
			)))
			Expect(batches()).To(Equal([][]string{
				{"v none -> b@1"},
				{"v b@1 -> none"},
			}))
			expectChain()
		})

		It("Should accept and keep the writes of another writer while an open "+
			"waits on Cesium", func(ctx SpecContext) {
			b := open(ctx, config("b", 1, idxB, dataB))
			a := openParked(ctx, parkA, config("a", 2, idxB, dataB, idxA))
			Expect(b.Write(frame.NewMulti(
				channel.Keys{idxB, dataB},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](1),
				},
			))).To(BeTrue())
			end, authorized := MustSucceed2(b.Commit())
			Expect(authorized).To(BeTrue())
			Expect(end).ToNot(BeZero())
			MustSucceed(a.finish())
			Expect(b.Close()).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(dataB)))
			Expect(fr.Get(uint32(dataB)).Len()).To(BeEquivalentTo(1))
		})
	})

	Describe("Opens that fail on a gate", func() {
		It("Should deliver nothing and close the Cesium writer", func(ctx SpecContext) {
			b := open(ctx, config("b", 3, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			cfg := config("a", 1, idxA, v)
			cfg.ErrOnUnauthorized = new(true)
			Expect(svc.Open(ctx, cfg)).Error().To(MatchError(control.ErrUnauthorized))
			Expect(batches()).To(Equal([][]string{{"v none -> b@3"}}))
			expectChain()
			c := open(ctx, config("c", 1, idxA))
			Expect(c.Write(frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(10)))).
				To(BeTrue())
			_, authorized := MustSucceed2(c.Commit())
			Expect(authorized).To(BeTrue())
			Expect(c.Close()).To(Succeed())
		})
	})

	Describe("Closes that persist in Cesium", func() {
		It("Should release and deliver control before the Cesium close, and accept "+
			"the writes of another writer meanwhile", func(ctx SpecContext) {
			cfg := config("a", 2, idxA, v)
			cfg.EnableAutoCommit = new(true)
			cfg.AutoIndexPersistInterval = telem.TimeSpanMax
			a := open(ctx, cfg)
			Expect(a.Write(frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(10, 11)))).
				To(BeTrue())
			b := open(ctx, config("b", 1, v))
			DeferCleanup(func() { Expect(b.Close()).To(Succeed()) })
			holdA.armed.Store(true)
			closed := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				closed <- a.Close()
			}()
			Eventually(ctx, holdA.entered).Should(Receive())
			Expect(delivered()[2:]).To(ConsistOf(
				"idxA a@2 -> none",
				"v a@2 -> b@1",
			))
			Expect(b.Write(frame.NewUnary(v, telem.NewSeriesV[int64](7)))).To(BeTrue())
			Eventually(ctx, writes.Outlet()).Should(Receive(WithTransform(
				func(r relay.Response) int64 { return r.Frame.Get(v).Len() },
				BeEquivalentTo(1),
			)))
			holdA.release()
			var closeErr error
			Eventually(ctx, closed).Should(Receive(&closeErr))
			Expect(closeErr).To(Succeed())
			expectChain()
		})

		It("Should accept and keep the writes of another writer to a group that the "+
			"closing writer shares, while its close persists", func(ctx SpecContext) {
			cfg := config("a", 2, idxA, idxB, dataB)
			cfg.EnableAutoCommit = new(true)
			cfg.AutoIndexPersistInterval = telem.TimeSpanMax
			a := open(ctx, cfg)
			Expect(a.Write(frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(10, 11)))).
				To(BeTrue())
			b := open(ctx, config("b", 1, idxB, dataB))
			holdA.armed.Store(true)
			closed := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				closed <- a.Close()
			}()
			Eventually(ctx, holdA.entered).Should(Receive())
			Expect(b.Write(frame.NewMulti(
				channel.Keys{idxB, dataB},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](1),
				},
			))).To(BeTrue())
			end, authorized := MustSucceed2(b.Commit())
			Expect(authorized).To(BeTrue())
			Expect(end).ToNot(BeZero())
			holdA.release()
			var closeErr error
			Eventually(ctx, closed).Should(Receive(&closeErr))
			Expect(closeErr).To(Succeed())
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
				stream := MustSucceed(svc.NewStream(ctx, config("a", 1, keys...)))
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
			a := open(ctx, config("a", 1, dataA, v, idxA))
			DeferCleanup(func() { Expect(a.Close()).To(Succeed()) })
			Expect(batches()).To(Equal([][]string{
				{"v none -> a@1", "idxA none -> a@1", "dataA none -> a@1"},
			}))
		})

		It("Should deliver a set authority as one batch of the transfers that "+
			"occurred, and nothing when none did", func(ctx SpecContext) {
			a := open(ctx, config("a", 1, idxA, dataA, v))
			DeferCleanup(func() { Expect(a.Close()).To(Succeed()) })
			b := open(ctx, config("b", 2, v))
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
			a := open(ctx, config("a", 2, idxA, v))
			b := open(ctx, config("b", 1, v))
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
				opened <- open(ctx, config("a", 1, v))
			}()
			var a *writer.Writer
			Eventually(ctx, opened).Should(Receive(&a))
			Expect(a.Close()).To(Succeed())
			Expect(seen.Load()).To(BeZero())
		})

		It("Should deliver the transfers of an open before it returns while a "+
			"handler holds another delivery", func(ctx SpecContext) {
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
				xOpened <- open(ctx, config("x", 1, v))
			}()
			Eventually(ctx, entered).Should(BeClosed())
			type returned struct {
				w     *writer.Writer
				lines []string
			}
			yOpened := make(chan returned, 1)
			go func() {
				defer GinkgoRecover()
				w := open(ctx, config("y", 1, v2))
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
					xOpened <- open(ctx, config("x", 1, v))
				}()
				Eventually(ctx, entered).Should(BeClosed())
				states := make(chan int, 1)
				go func() { states <- len(svc.ControlStates()) }()
				var n int
				Eventually(ctx, states).Should(Receive(&n))
				Expect(n).To(Equal(1))
				release()
				var x *writer.Writer
				Eventually(ctx, xOpened).Should(Receive(&x))
				Expect(x.Close()).To(Succeed())
			})
	})
})
