// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the close of the pointer log beside syncs, closes, and "+
	"deletes", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				faults  syncFaults
				base    xfs.FS
				db      *cesium.DB
				ran     chan error
				cancel  context.CancelFunc
				live    bool
				running bool
				runErr  error
				mu      sync.Mutex
				handled []error
				types   map[cesium.ChannelKey]telem.DataType
			)
			BeforeEach(func() {
				DeferCleanup(func() { base, db, ran, types = nil, nil, nil, nil })
			})
			open := func(ctx context.Context) {
				GinkgoHelper()
				db = MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(
						syncFaultFS{FS: base, faults: &faults},
					),
					heldIdentity(base),
					cesium.WithPointerLog(),
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						handled = append(handled, err)
					}),
				))
				var runCtx context.Context
				runCtx, cancel = context.WithCancel(context.Background())
				ran = make(chan error, 1)
				go func() { ran <- db.Run(runCtx) }()
				live, running, runErr = true, true, nil
			}
			// stop stops Run once and returns its error.
			stop := func() error {
				GinkgoHelper()
				if running {
					running = false
					cancel()
					Eventually(ran).
						WithTimeout(10 * time.Second).
						Should(Receive(&runErr))
				}
				return runErr
			}
			// shut stops Run, closes the DB, and returns the errors of both.
			shut := func(ctx context.Context) error {
				GinkgoHelper()
				live = false
				return xerrors.Join(stop(), db.Close(ctx))
			}
			reports := func() []error {
				mu.Lock()
				defer mu.Unlock()
				return append([]error(nil), handled...)
			}
			BeforeEach(func(ctx SpecContext) {
				faults = syncFaults{}
				handled = nil
				types = map[cesium.ChannelKey]telem.DataType{}
				base = makeFS()
				open(ctx)
				DeferCleanup(func() {
					if !live {
						return
					}
					faults.logFull.Store(false)
					if h := faults.segmentHold.Load(); h != nil {
						h.armed.Store(false)
					}
					if err := shut(ctx); err != nil {
						GinkgoWriter.Printf("cleanup: %v\n", err)
					}
				})
			})
			create := func(ctx context.Context) (idx, data cesium.ChannelKey) {
				GinkgoHelper()
				idx, data = GenerateChannelKey(), GenerateChannelKey()
				types[idx], types[data] = telem.TimestampT, telem.Int64T
				return idx, data
			}
			openWriter := func(
				ctx context.Context,
				clock cesium.ChannelKey,
				start int,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    clock,
					Start:    telem.TimeStamp(start) * telem.SecondTS,
					Types:    types,
				}))
			}
			// kept reports whether db holds key as a channel that no delete removes.
			kept := func(key cesium.ChannelKey) bool {
				GinkgoHelper()
				return slices.ContainsFunc(
					MustSucceed(db.Keys()),
					func(k cesium.StoredKey) bool { return k.Key == key && !k.Deleted },
				)
			}
			// reopened requires that a writer of idx and data opens once the delete of
			// data finishes.
			reopened := func(ctx context.Context, idx, data cesium.ChannelKey) {
				GinkgoHelper()
				Eventually(func() error {
					w, err := db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx, data},
						Clock:    idx,
						Start:    30 * telem.SecondTS,
						Types:    types,
					})
					if err != nil {
						return err
					}
					return w.Close(ctx)
				}).Should(Succeed())
			}
			// stampsAt returns the stamps of seconds and the values that equal them.
			stampsAt := func(seconds ...int) ([]telem.TimeStamp, []int64) {
				stamps := make([]telem.TimeStamp, len(seconds))
				values := make([]int64, len(seconds))
				for i, s := range seconds {
					stamps[i], values[i] = telem.TimeStamp(s)*telem.SecondTS, int64(s)
				}
				return stamps, values
			}
			// writeBoth writes a sample of idx and data at each of seconds, with the
			// second as the value, and returns the error of the commit.
			writeBoth := func(
				ctx context.Context,
				w *cesium.Writer,
				idx, data cesium.ChannelKey,
				seconds ...int,
			) error {
				GinkgoHelper()
				stamps, values := stampsAt(seconds...)
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{
						telem.NewSeriesV(stamps...),
						telem.NewSeriesV(values...),
					},
				), nil))
				_, _, err := w.Commit(ctx, nil)
				return err
			}
			values := func(ctx context.Context, key cesium.ChannelKey) []int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				out := make([]int64, 0, 8)
				for _, s := range fr.Get(key).Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			count := func(ctx context.Context, key cesium.ChannelKey) int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				var n int64
				for _, s := range fr.Get(key).Series {
					n += s.Len()
				}
				return n
			}
			// expectNext requires that the pair takes a new write at 30 s after the
			// stored samples got, and that the next open keeps them all.
			expectNext := func(
				ctx context.Context,
				idx, data cesium.ChannelKey,
				got []int64,
			) {
				GinkgoHelper()
				w := openWriter(ctx, idx, 30, idx, data)
				Expect(writeBoth(ctx, w, idx, data, 30, 31)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				want := append(slices.Clone(got), 30, 31)
				Expect(values(ctx, data)).To(Equal(want))
				Expect(shut(ctx)).To(Succeed())
				open(ctx)
				Expect(values(ctx, data)).To(Equal(want))
			}
			// expectPrefix requires that got is a prefix of all.
			expectPrefix := func(got, all []int64, what string) {
				GinkgoHelper()
				Expect(len(got)).To(BeNumerically("<=", len(all)), what)
				Expect(got).To(Equal(all[:len(got)]), what)
			}

			DescribeTable(
				"Should end a wait for stamps at the stop, and keep no sample "+
					"that the next open cannot stamp",
				func(ctx SpecContext, stamped, committed []int) {
					idx, data := create(ctx)
					c := openWriter(ctx, idx, 10, idx)
					stamp := func(seconds []int) {
						stamps, _ := stampsAt(seconds...)
						MustSucceed2(c.Write(ctx, telem.UnaryFrame(
							idx,
							telem.NewSeriesV(stamps...),
						), nil))
						MustSucceed2(c.Commit(ctx, nil))
					}
					if len(stamped) > 0 {
						stamp(stamped)
						Expect(c.Sync(ctx)).To(Succeed())
					}
					stamp(committed)
					w := openWriter(ctx, idx, 10, data)
					MustSucceed2(w.Write(ctx, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](1, 2, 3),
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
					synced := make(chan error, 1)
					go func() { synced <- w.Sync(ctx) }()
					Consistently(synced).
						WithTimeout(50 * time.Millisecond).
						ShouldNot(Receive())
					Expect(stop()).To(Succeed())
					Eventually(synced).Should(Receive(MatchError(cesium.ErrDBClosed)))
					Expect(w.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
					Expect(c.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
					live = false
					Expect(db.Close(ctx)).To(Succeed())
					open(ctx)
					got := values(ctx, data)
					GinkgoWriter.Printf(
						"probe stamp wait %v: stamps %d, data %v, reports %v\n",
						stamped,
						count(ctx, idx),
						got,
						reports(),
					)
					Expect(len(got)).To(BeNumerically("<=", len(stamped)))
					expectPrefix(got, []int64{1, 2, 3}, "data")
					expectNext(ctx, idx, data, got)
				},
				Entry("with no stamp durable", nil, []int{10, 11, 12}),
				Entry(
					"with the first of three stamps durable",
					[]int{10},
					[]int{11, 12},
				),
			)

			It("Should finish a held sync before the log closes, and refuse the "+
				"syncs and closes that start during the stop", func(ctx SpecContext) {
				idx1, data1 := create(ctx)
				idx2, data2 := create(ctx)
				idx3, data3 := create(ctx)
				w1 := openWriter(ctx, idx1, 10, idx1, data1)
				w2 := openWriter(ctx, idx2, 10, idx2, data2)
				w3 := openWriter(ctx, idx3, 10, idx3, data3)
				Expect(writeBoth(ctx, w1, idx1, data1, 10, 11, 12)).To(Succeed())
				Expect(writeBoth(ctx, w2, idx2, data2, 10, 11, 12)).To(Succeed())
				Expect(writeBoth(ctx, w3, idx3, data3, 10, 11, 12)).To(Succeed())
				hold := &syncHold{
					held:    make(chan struct{}),
					release: make(chan struct{}),
				}
				release := sync.OnceFunc(func() { close(hold.release) })
				DeferCleanup(release)
				hold.armed.Store(true)
				faults.segmentHold.Store(hold)
				synced := make(chan error, 1)
				go func() { synced <- w1.Sync(ctx) }()
				Eventually(hold.held).Should(BeClosed())
				hold.armed.Store(false)
				cancel()
				var w2Synced bool
				Eventually(func() error {
					err := w2.Sync(ctx)
					w2Synced = w2Synced || err == nil
					return err
				}).Should(MatchError(cesium.ErrDBClosed))
				Expect(w3.Sync(ctx)).To(MatchError(cesium.ErrDBClosed))
				Expect(w3.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
				Consistently(
					ran,
				).WithTimeout(50 * time.Millisecond).
					ShouldNot(Receive())
				Consistently(synced).
					WithTimeout(10 * time.Millisecond).
					ShouldNot(Receive())
				release()
				Eventually(synced).Should(Receive(Succeed()))
				Expect(stop()).To(Succeed())
				faults.segmentHold.Store(nil)
				Expect(w1.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
				Expect(w2.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
				live = false
				Expect(db.Close(ctx)).To(Succeed())
				open(ctx)
				got1, got2, got3 := values(ctx, data1), values(ctx, data2),
					values(ctx, data3)
				GinkgoWriter.Printf(
					"probe held sync: w2 synced %v; data %v %v %v; reports %v\n",
					w2Synced,
					got1,
					got2,
					got3,
					reports(),
				)
				Expect(got1).To(Equal([]int64{10, 11, 12}))
				if w2Synced {
					Expect(got2).To(Equal([]int64{10, 11, 12}))
				}
				expectPrefix(got2, []int64{10, 11, 12}, "data2")
				expectPrefix(got3, []int64{10, 11, 12}, "data3")
				Expect(count(ctx, idx1)).To(BeEquivalentTo(len(got1)))
				Expect(count(ctx, idx2)).To(BeEquivalentTo(len(got2)))
				Expect(count(ctx, idx3)).To(BeEquivalentTo(len(got3)))
				expectNext(ctx, idx1, data1, got1)
			})

			It("Should keep every acknowledged sync of writers that sync and close "+
				"as Run stops", func(ctx SpecContext) {
				const n = 6
				idxs, datas := make(
					[]cesium.ChannelKey,
					n,
				), make(
					[]cesium.ChannelKey,
					n,
				)
				ws := make([]*cesium.Writer, n)
				for k := range n {
					idxs[k], datas[k] = create(ctx)
					ws[k] = openWriter(ctx, idxs[k], 10, idxs[k], datas[k])
					Expect(writeBoth(ctx, ws[k], idxs[k], datas[k], 10, 11, 12)).
						To(Succeed())
					Expect(ws[k].Sync(ctx)).To(Succeed())
					Expect(writeBoth(ctx, ws[k], idxs[k], datas[k], 13, 14, 15)).
						To(Succeed())
				}
				syncErrs, closeErrs := make([]error, n), make([]error, n)
				start := make(chan struct{})
				var wg sync.WaitGroup
				for k := range n {
					wg.Go(func() {
						<-start
						syncErrs[k] = ws[k].Sync(ctx)
						closeErrs[k] = ws[k].Close(ctx)
					})
				}
				close(start)
				Expect(stop()).To(Succeed())
				done := make(chan struct{})
				go func() {
					wg.Wait()
					close(done)
				}()
				Eventually(done).Should(BeClosed())
				live = false
				Expect(db.Close(ctx)).To(Succeed())
				open(ctx)
				var synced, refused int
				for k := range n {
					Expect(syncErrs[k]).To(
						Or(Succeed(), MatchError(cesium.ErrDBClosed)),
						"the Sync of writer %d",
						k,
					)
					Expect(closeErrs[k]).To(
						Or(Succeed(), MatchError(cesium.ErrDBClosed)),
						"the Close of writer %d",
						k,
					)
					got := values(ctx, datas[k])
					all := []int64{10, 11, 12, 13, 14, 15}
					if syncErrs[k] == nil {
						synced++
						Expect(got).To(Equal(all), "writer %d", k)
					} else {
						refused++
						expectPrefix(got, all, "writer "+strconv.Itoa(k))
						Expect(len(got)).To(BeNumerically(">=", 3), "writer %d", k)
					}
					Expect(count(ctx, idxs[k])).To(
						BeEquivalentTo(len(got)),
						"writer %d",
						k,
					)
				}
				GinkgoWriter.Printf(
					"probe race: %d synced, %d refused; reports %v\n",
					synced,
					refused,
					reports(),
				)
			})

			DescribeTable(
				"Should keep the synced samples of a writer whose Seal a full log "+
					"refuses at the stop",
				func(ctx SpecContext, closeFirst, freeFirst bool) {
					idx, data := create(ctx)
					w := openWriter(ctx, idx, 10, idx, data)
					Expect(writeBoth(ctx, w, idx, data, 10, 11, 12)).To(Succeed())
					Expect(w.Sync(ctx)).To(Succeed())
					faults.logFull.Store(true)
					commitErr := writeBoth(ctx, w, idx, data, 20, 21)
					Expect(xerrors.Join(commitErr, w.Sync(ctx))).
						To(MatchError(syscall.ENOSPC))
					if freeFirst {
						faults.logFull.Store(false)
					}
					var wCloseErr error
					if closeFirst {
						wCloseErr = w.Close(ctx)
					}
					runErr := stop()
					if !closeFirst {
						Expect(w.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
					}
					live = false
					closeErr := db.Close(ctx)
					faults.logFull.Store(false)
					GinkgoWriter.Printf(
						"probe full log: writer close %v; run %v; close %v; "+
							"reports %v\n",
						wCloseErr,
						runErr,
						closeErr,
						reports(),
					)
					for _, err := range []error{wCloseErr, runErr, closeErr} {
						Expect(err).To(Or(Succeed(), MatchError(syscall.ENOSPC)))
					}
					open(ctx)
					got := values(ctx, data)
					Expect(got).To(Equal([]int64{10, 11, 12}))
					Expect(count(ctx, idx)).To(BeEquivalentTo(3))
					expectNext(ctx, idx, data, got)
				},
				Entry("when the writer closes before the stop", true, false),
				Entry("when the writer is open at the stop", false, false),
				Entry("when the log frees before the writer closes", true, true),
			)

			It("Should either keep a channel whole or remove it, when its Delete "+
				"races the stop", func(ctx SpecContext) {
				idx, data := create(ctx)
				w := openWriter(ctx, idx, 10, idx, data)
				Expect(writeBoth(ctx, w, idx, data, 10, 11, 12)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				deleted := make(chan error, 1)
				go func() { deleted <- db.Delete([]cesium.ChannelKey{data}) }()
				Expect(stop()).To(Succeed())
				live = false
				Expect(db.Close(ctx)).To(Succeed())
				var delErr error
				Eventually(deleted).Should(Receive(&delErr))
				if delErr != nil {
					Expect(delErr).To(MatchError(cesium.ErrDBClosed))
				}
				open(ctx)
				found := kept(data)
				GinkgoWriter.Printf(
					"probe delete: delete %v; channel kept %v; reports %v\n",
					delErr,
					found,
					reports(),
				)
				if delErr == nil {
					Expect(found).To(BeFalse())
				}
				if found {
					Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
					expectNext(ctx, idx, data, []int64{10, 11, 12})
					return
				}
				dir := strconv.Itoa(int(data))
				Eventually(func() []string {
					infos, err := base.List(dir)
					if err != nil {
						return nil
					}
					var segs []string
					for _, info := range infos {
						if strings.HasSuffix(info.Name(), ".seg") {
							segs = append(segs, info.Name())
						}
					}
					return segs
				}).Should(BeEmpty())
				reopened(ctx, idx, data)
				Expect(values(ctx, data)).To(BeEmpty())
				expectNext(ctx, idx, data, nil)
			})

			DescribeTable(
				"Should either keep a channel whole or remove its files, when a "+
					"full log refused its Seal and its Delete comes just before the "+
					"stop",
				func(ctx SpecContext, fullAtDelete bool) {
					idx, data := create(ctx)
					w := openWriter(ctx, idx, 10, idx, data)
					Expect(writeBoth(ctx, w, idx, data, 10, 11, 12)).To(Succeed())
					Expect(w.Sync(ctx)).To(Succeed())
					faults.logFull.Store(true)
					commitErr := writeBoth(ctx, w, idx, data, 20, 21)
					Expect(xerrors.Join(commitErr, w.Sync(ctx))).
						To(MatchError(syscall.ENOSPC))
					wCloseErr := w.Close(ctx)
					if !fullAtDelete {
						faults.logFull.Store(false)
					}
					deleted := make(chan error, 1)
					go func() { deleted <- db.Delete([]cesium.ChannelKey{data}) }()
					runErr := stop()
					live = false
					closeErr := db.Close(ctx)
					var delErr error
					Eventually(deleted).Should(Receive(&delErr))
					faults.logFull.Store(false)
					open(ctx)
					found := kept(data)
					GinkgoWriter.Printf(
						"probe refused seal: writer close %v; delete %v; run %v; "+
							"close %v; channel kept %v; reports %v\n",
						wCloseErr,
						delErr,
						runErr,
						closeErr,
						found,
						reports(),
					)
					for _, err := range []error{wCloseErr, runErr, closeErr} {
						if err != nil {
							Expect(err).To(MatchError(syscall.ENOSPC))
						}
					}
					if delErr == nil {
						Expect(found).To(BeFalse())
					}
					if found {
						Expect(values(ctx, data)).To(Equal([]int64{10, 11, 12}))
						Expect(count(ctx, idx)).To(BeEquivalentTo(3))
						expectNext(ctx, idx, data, []int64{10, 11, 12})
						return
					}
					Eventually(func() []string {
						infos, err := base.List(strconv.Itoa(int(data)))
						if err != nil {
							return nil
						}
						var segs []string
						for _, info := range infos {
							if strings.HasSuffix(info.Name(), ".seg") {
								segs = append(segs, info.Name())
							}
						}
						return segs
					}).Should(BeEmpty())
					reopened(ctx, idx, data)
					Expect(values(ctx, data)).To(BeEmpty())
					expectNext(ctx, idx, data, nil)
				},
				Entry("when the log frees before the Delete", false),
				Entry("when the log is still full at the Delete", true),
			)
		})
	}
})
