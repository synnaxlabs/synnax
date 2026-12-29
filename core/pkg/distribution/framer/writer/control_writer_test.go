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
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer control moved from Cesium", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var db *testDB
			BeforeEach(func(ctx SpecContext) { db = mustOpenDBOnFS(ctx, openFS()) })

			It(
				"Should leave the samples of another writer uncommitted when a commit skips them",
				func(ctx SpecContext) {
					x := db.createStored(ctx, telem.Int64T)
					y := db.createStored(ctx, telem.Int64T)
					keys := []cesium.ChannelKey{x, y}
					groups := [][]cesium.ChannelKey{{x}, {y}}
					a := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "a", Name: "a"},
						Channels:       keys,
						TimeGroups:     groups,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
					}))
					MustSucceed(a.Write(ctx, a.frame(keys, 10, 11)))
					b := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "b", Name: "b"},
						Channels:       keys,
						TimeGroups:     groups,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{50, 200},
					}))
					expectUnauthorized(b.Write(ctx, b.frame(keys, 12)))
					MustSucceed(b.Commit(ctx))
					Expect(
						MustSucceed(db.Read(ctx, telem.TimeRangeMax, x)).Get(x).Len(),
					).
						To(BeZero())
					Expect(
						MustSucceed(db.Read(ctx, telem.TimeRangeMax, y)).Get(y).Len(),
					).
						To(Equal(int64(3)))
					MustSucceed(a.Commit(ctx))
					series := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, x),
					).Get(x).
						Series
					Expect(series).To(HaveLen(1))
					Expect(series[0]).To(MatchSeriesDataV[int64](10, 11))
					Expect(b.Close()).To(Succeed())
					Expect(a.Close()).To(Succeed())
				},
			)
			It(
				"Should refuse a commit while samples remain on a channel that "+
					"another writer stored only in part",
				func(ctx SpecContext) {
					x := db.createStored(ctx, telem.Int64T)
					y := db.createStored(ctx, telem.Int64T)
					keys := []cesium.ChannelKey{x, y}
					groups := [][]cesium.ChannelKey{{x}, {y}}
					takeY := func(key string) *storageWriter {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{Key: key, Name: key},
							Channels:       keys,
							TimeGroups:     groups,
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{50, 200},
						}))
					}
					a := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: control.Subject{Key: "a", Name: "a"},
						Channels:       keys,
						TimeGroups:     groups,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
					}))
					MustSucceed(a.Write(ctx, a.frame(keys, 10, 11)))
					b := takeY("b")
					expectUnauthorized(b.Write(ctx, b.frame(keys, 12)))
					MustSucceed(b.Commit(ctx))
					Expect(b.Close()).To(Succeed())
					MustSucceed(a.Write(ctx, a.frame(keys, 13)))
					c := takeY("c")
					Expect(
						a.Commit(ctx),
					).Error().
						To(MatchError(control.ErrUnauthorized))
					Expect(
						DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, y)).Get(y)),
					).To(Equal(telem.NewSeriesV[int64](10, 11, 12).Data))
					Expect(c.Close()).To(Succeed())
					Expect(a.Close()).To(Succeed())
				},
			)

			Describe("Write Authority", func() {
				DescribeTable(
					"Should reject an authority count that does not match the channels",
					func(
						ctx SpecContext,
						channels func(d1, d2 cesium.ChannelKey) []cesium.ChannelKey,
						authorities []control.Authority,
					) {
						d1 := db.createStored(ctx, telem.Int64T)
						d2 := db.createStored(ctx, telem.Int64T)
						w := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{d1, d2},
							Start:          10 * telem.SecondTS,
						}))
						Expect(w.SetAuthority(storageConfig{
							Channels:    channels(d1, d2),
							Authorities: authorities,
						})).To(MatchError(validate.ErrValidation))
						Expect(w.Close()).To(MatchError(validate.ErrValidation))
					},
					Entry(
						"fewer authorities than channels",
						func(d1, d2 cesium.ChannelKey) []cesium.ChannelKey {
							return []cesium.ChannelKey{d1, d2, d1}
						},
						[]control.Authority{10, 200},
					),
					Entry(
						"more authorities than channels",
						func(d1, d2 cesium.ChannelKey) []cesium.ChannelKey {
							return []cesium.ChannelKey{d1, d2}
						},
						[]control.Authority{10, 200, 30},
					),
					Entry(
						"several authorities with no channels",
						func(d1, d2 cesium.ChannelKey) []cesium.ChannelKey {
							return nil
						},
						[]control.Authority{10, 200},
					),
				)

				It("Should set the authority of writers", func(ctx SpecContext) {
					key, key2 := db.createStored(
						ctx,
						telem.Int64T,
					), GenerateChannelKey()
					Expect(db.CreateChannel(ctx, virtualChannel(key2))).To(Succeed())
					w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key, key2},
						Start:          10 * telem.SecondTS,
						Authorities: []control.Authority{
							control.Authority(100),
							control.Authority(110),
						},
					}))

					w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key, key2},
						Start:          10 * telem.SecondTS,
						Authorities: []control.Authority{
							control.Authority(110),
							control.Authority(100),
						},
					}))

					expectUnauthorized(w1.Write(
						ctx,
						w1.frame([]cesium.ChannelKey{key}, 10, 11, 12, 13),
					))

					Expect(w1.SetAuthority(storageConfig{
						Channels: []cesium.ChannelKey{key, key2},
						Authorities: []control.Authority{
							control.AuthorityAbsolute,
							control.Authority(0),
						},
					})).To(Succeed())

					expectUnauthorized(w2.Write(
						ctx,
						w2.frame([]cesium.ChannelKey{key}, 10, 11, 12, 13),
					))

					MustSucceed(w1.Write(
						ctx,
						w1.frame([]cesium.ChannelKey{key}, 10, 11, 12, 13),
					))

					expectUnauthorized(w1.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{key2},
						[]telem.Series{
							telem.NewSeriesV("hehe"),
						},
					)))
					Expect(w1.Close()).To(Succeed())
					Expect(w2.Close()).To(Succeed())
				})

				It(
					"Should judge a virtual write that follows a set authority "+
						"under the new authority before the set authority is "+
						"answered",
					func(ctx SpecContext) {
						key, v := db.createStored(
							ctx,
							telem.Int64T,
						), GenerateChannelKey()
						Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
						holder := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: control.Subject{
								Key:  "holder",
								Name: "holder",
							},
							Channels:    []cesium.ChannelKey{v},
							Start:       10 * telem.SecondTS,
							Authorities: []control.Authority{150},
						}))
						keys := channel.KeysFromUint32([]cesium.ChannelKey{key, v})
						w := MustSucceed(db.svc.NewStream(ctx, writer.Config{
							ControlSubject: testSubject,
							Keys:           keys,
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{100},
							Sync:           new(true),
						}))
						sCtx, cancel := signal.Isolated()
						defer cancel()
						in, out := confluencetestutil.Attach(w, 2)
						w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
						in.Inlet() <- writer.Request{
							Command: writer.CommandSetAuthority,
							Config: writer.Config{
								Authorities: []control.Authority{200},
							},
						}
						in.Inlet() <- writer.Request{
							Command: writer.CommandWrite,
							Frame: frame.NewMulti(
								channel.Keys{keys[1]},
								[]telem.Series{telem.NewSeriesV("start")},
							),
						}
						var res writer.Response
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandSetAuthority))
						Expect(res.Authorized).To(BeTrue())
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandWrite))
						Expect(res.Authorized).To(BeTrue())
						var rel relay.Response
						Eventually(ctx, db.writes.Outlet()).Should(Receive(&rel))
						Expect(rel.Frame.Get(keys[1]).Series).To(HaveLen(1))
						in.Close()
						Expect(sCtx.Wait()).To(Succeed())
						Expect(holder.Close()).To(Succeed())
					},
				)

				It(
					"Should answer every request after a failed set authority of a "+
						"virtual only writer with its error, and close with it",
					func(ctx SpecContext) {
						v := GenerateChannelKey()
						Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
						keys := channel.KeysFromUint32([]cesium.ChannelKey{v})
						w := MustSucceed(db.svc.NewStream(ctx, writer.Config{
							ControlSubject: testSubject,
							Keys:           keys,
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{100},
							Sync:           new(true),
						}))
						sCtx, cancel := signal.Isolated()
						defer cancel()
						in, out := confluencetestutil.Attach(w, 1)
						w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
						in.Inlet() <- writer.Request{
							Command: writer.CommandSetAuthority,
							Config: writer.Config{
								Keys:        keys,
								Authorities: []control.Authority{100, 200},
							},
						}
						var res writer.Response
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandSetAuthority))
						Expect(res.Authorized).To(BeFalse())
						Expect(res.Err).To(MatchError(validate.ErrValidation))
						in.Inlet() <- writer.Request{
							Command: writer.CommandWrite,
							Frame: frame.NewMulti(
								keys,
								[]telem.Series{telem.NewSeriesV("start")},
							),
						}
						Eventually(ctx, out.Outlet()).Should(Receive(&res))
						Expect(res.Command).To(Equal(writer.CommandWrite))
						Expect(res.Authorized).To(BeTrue())
						Expect(res.Err).To(MatchError(validate.ErrValidation))
						in.Close()
						Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
					},
				)

				It(
					"Should serialize writes and commits across a control transfer",
					func(ctx SpecContext) {
						key := db.createStored(ctx, telem.Int64T)
						keys := []cesium.ChannelKey{key}
						w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							Authorities:    []control.Authority{100},
						}))
						started := make(chan struct{})
						stopped := make(chan struct{})
						go func() {
							defer GinkgoRecover()
							defer close(stopped)
							for i := range telem.TimeStamp(1_000_000) {
								if i == 10 {
									close(started)
								}
								if _, err := w1.Write(
									ctx,
									telem.MultiFrame(
										[]cesium.ChannelKey{w1.clock(key), key},
										[]telem.Series{
											telem.NewSeriesV(10*telem.SecondTS + i),
											telem.NewSeriesV(int64(i)),
										},
									),
								); err != nil {
									Expect(
										err,
									).To(MatchError(control.ErrUnauthorized))
									return
								}
								if _, err := w1.Commit(ctx); err != nil {
									Expect(
										err,
									).To(MatchError(control.ErrUnauthorized))
									return
								}
							}
						}()
						Eventually(ctx, started).Should(BeClosed())
						w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          20 * telem.SecondTS,
							Authorities:    []control.Authority{200},
						}))
						for i := range telem.TimeStamp(10) {
							MustSucceed(w2.Write(ctx, w2.frame(keys, 20+i)))
							MustSucceed(w2.Commit(ctx))
						}
						Eventually(ctx, stopped).Should(BeClosed())
						Expect(w1.Close()).To(Succeed())
						Expect(w2.Close()).To(Succeed())
					},
				)

				It(
					"Should commit the samples of a writer that another writer's commit "+
						"stored, after control returns to it",
					func(ctx SpecContext) {
						key := db.createStored(ctx, telem.Int64T)
						keys := []cesium.ChannelKey{key}
						open := func(
							start telem.TimeStamp,
							auth control.Authority,
						) *storageWriter {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: testSubject,
								Channels:       []cesium.ChannelKey{key},
								Start:          start,
								Authorities:    []control.Authority{auth},
							}))
						}
						w1 := open(10*telem.SecondTS, 100)
						MustSucceed(w1.Write(ctx, w1.frame(keys, 10)))
						w2 := open(20*telem.SecondTS, 200)
						MustSucceed(w2.Write(ctx, w2.frame(keys, 20)))
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(20*telem.SecondTS + 1))
						Expect(w2.SetAuthority(storageConfig{
							Authorities: []control.Authority{50},
						})).To(Succeed())
						Expect(
							MustSucceed(w1.Commit(ctx)),
						).To(Equal(10*telem.SecondTS + 1))
						Expect(w1.Close()).To(Succeed())
						Expect(w2.Close()).To(Succeed())
						Expect(db.stamps(ctx, key)).To(Equal([]telem.TimeStamp{
							10 * telem.SecondTS,
							20 * telem.SecondTS,
						}))
					},
				)

				It(
					"Should write below its start in a claim that another writer has written",
					func(ctx SpecContext) {
						key := db.createStored(ctx, telem.Int64T)
						keys := []cesium.ChannelKey{key}
						w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							Authorities: []control.Authority{
								control.AuthorityAbsolute - 1,
							},
						}))
						MustSucceed(w1.Write(ctx, w1.frame(keys, 10, 11)))
						w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: testSubject,
							Channels:       []cesium.ChannelKey{key},
							Start:          20 * telem.SecondTS,
							Authorities: []control.Authority{
								control.AuthorityAbsolute,
							},
						}))
						MustSucceed(w2.Write(ctx, w2.frame(keys, 12, 13)))
						Expect(
							MustSucceed(w2.Commit(ctx)),
						).To(Equal(13*telem.SecondTS + 1))
						Expect(w2.Close()).To(Succeed())
						Expect(w1.Close()).To(Succeed())
						series := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, key),
						).Get(key).
							Series
						// Each writer keeps its own segment, so each reads as its own
						// series.
						Expect(series).To(HaveExactElements(
							MatchSeriesDataV[int64](10, 11),
							MatchSeriesDataV[int64](12, 13),
						))
					},
				)

				It("Should finish writes while control moves between writers", func(
					ctx SpecContext,
				) {
					key := db.createStored(ctx, telem.Int64T)
					low := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key},
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
					}))
					high := MustSucceed(db.OpenWriter(ctx, storageConfig{
						ControlSubject: testSubject,
						Channels:       []cesium.ChannelKey{key},
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{50},
					}))
					done := make(chan struct{})
					go func() {
						defer GinkgoRecover()
						defer close(done)
						for i := range telem.TimeStamp(200) {
							if _, err := low.Write(
								ctx,
								low.frame([]cesium.ChannelKey{key}, 10+i),
							); err != nil {
								Expect(err).To(MatchError(control.ErrUnauthorized))
							}
						}
					}()
					for i := range 200 {
						auth := control.Authority(50)
						if i%2 == 0 {
							auth = 200
						}
						Expect(high.SetAuthority(storageConfig{
							Authorities: []control.Authority{auth},
						})).To(Succeed())
					}
					Eventually(ctx, done).Should(BeClosed())
					Expect(high.Close()).To(Succeed())
					Expect(low.Close()).To(Succeed())
				})
			})

			Describe("Error On ErrUnauthorized Open", func() {
				var (
					key cesium.ChannelKey
					w2  *storageWriter
				)
				BeforeEach(func(ctx SpecContext) {
					key = db.createStored(ctx, telem.Int64T)
					MustOpen(
						db.OpenWriter(
							ctx,
							storageConfig{
								ControlSubject: testSubject,
								Channels:       []cesium.ChannelKey{key},
								Start:          1 * telem.SecondTS,
							},
						),
					)
				})
				Context("False", func() {
					It(
						"Should refuse writes and stay open if writer is not authorized to write",
						func(ctx SpecContext) {
							w2 = MustSucceed(
								db.OpenWriter(
									ctx,
									storageConfig{
										ControlSubject: testSubject,
										Channels:       []cesium.ChannelKey{key},
										Start:          1 * telem.SecondTS,
									},
								),
							)
							Consistently(func() error {
								_, err := w2.Write(
									ctx,
									w2.frame([]cesium.ChannelKey{key}, 1, 2, 3, 4),
								)
								return err
							}).Should(MatchError(control.ErrUnauthorized))
							Expect(w2.Close()).To(Succeed())
						},
					)
				})
				Context("True", func() {
					It(
						"Should return an error if writer is not authorized to write",
						func(ctx SpecContext) {
							updates, disconnect := observeControl(db)
							defer disconnect()
							w2, err := db.OpenWriter(
								ctx,
								storageConfig{
									ControlSubject:    testSubject,
									Channels:          []cesium.ChannelKey{key},
									Start:             1 * telem.SecondTS,
									ErrOnUnauthorized: new(true),
								},
							)
							Expect(err).To(MatchError(control.ErrUnauthorized))
							Expect(w2).To(BeNil())
							Consistently(updates).ShouldNot(Receive())
						},
					)

					It(
						"Should refuse the open of a channel that another writer holds as "+
							"held",
						func(ctx SpecContext) {
							Expect(db.OpenWriter(ctx, storageConfig{
								ControlSubject: control.Subject{
									Key:  "other",
									Name: "other",
								},
								Channels: []cesium.ChannelKey{key},
								Start:    1 * telem.SecondTS,
								Authorities: []control.Authority{
									control.AuthorityAbsolute - 1,
								},
								ErrOnUnauthorized: new(true),
							})).Error().To(SatisfyAll(
								MatchError(control.ErrHeld),
								MatchError(control.ErrUnauthorized),
								MatchError(ContainSubstring(
									"[other]<other> has no control authority - it is currently held by",
								)),
							))
						},
					)
				})
			})
		})
	}
})

// hold blocks the first call once armed, until release.
type hold struct {
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *hold) free() { h.once.Do(func() { close(h.release) }) }

func (h *hold) block() {
	if !h.armed.CompareAndSwap(true, false) {
		return
	}
	close(h.entered)
	select {
	case <-h.release:
	case <-time.After(10 * time.Second):
	}
}

// writeHoldFS holds the first WriteAt to a segment of the pointer log in one of the
// directories dirs once armed, until release.
type writeHoldFS struct {
	xfs.FS
	*hold
	dirs []string
}

func newWriteHoldFS(dirs ...string) *writeHoldFS {
	return &writeHoldFS{
		FS:   xfs.NewMem(),
		hold: &hold{entered: make(chan struct{}), release: make(chan struct{})},
		dirs: dirs,
	}
}

func (f *writeHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &writeHoldFS{FS: sub, hold: f.hold, dirs: f.dirs}, nil
}

func (f *writeHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return file, err
	}
	m := segmentFile.FindStringSubmatch(name)
	if m == nil || !slices.Contains(f.dirs, m[1]) {
		return file, nil
	}
	return segmentHoldFile{File: file, hold: f.hold}, nil
}

// segmentFile matches the name of a segment of the pointer log, with the directory of
// its channel as the first group.
var segmentFile = regexp.MustCompile(`^(\d+)/[0-9a-f]+\.seg$`)

// segmentHoldFile holds a WriteAt, which each write of samples to a segment makes.
type segmentHoldFile struct {
	xfs.File
	*hold
}

func (f segmentHoldFile) WriteAt(p []byte, off int64) (int, error) {
	f.block()
	return f.File.WriteAt(p, off)
}

var _ = Describe("Calls while control moves", func() {
	var d1, d2 cesium.ChannelKey
	BeforeEach(func() { d1, d2 = GenerateChannelKey(), GenerateChannelKey() })
	dirOf := func(key cesium.ChannelKey) string { return strconv.Itoa(int(key)) }
	openWriter := func(
		ctx SpecContext,
		db *testDB,
		name string,
		auth control.Authority,
		channels ...cesium.ChannelKey,
	) *storageWriter {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: name, Name: name},
			Channels:       channels,
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{auth},
		}))
	}
	openLow := func(ctx SpecContext, db *testDB) *storageWriter {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{Key: d1, DataType: telem.Int64T},
			cesiumtestutil.Channel{Key: d2, DataType: telem.Int64T},
		)).To(Succeed())
		return openWriter(ctx, db, "low", 2, d1, d2)
	}
	// handOff raises high over channels in the background, and returns a channel that
	// closes once the handoff lands.
	handOff := func(high *storageWriter, channels ...cesium.ChannelKey) chan struct{} {
		handed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			Expect(high.SetAuthority(storageConfig{
				Channels:    channels,
				Authorities: []control.Authority{3},
			})).To(Succeed())
			close(handed)
		}()
		return handed
	}
	// expectStored expects one sample of each channel at each of seconds, at the second
	// that is its value.
	expectStored := func(ctx SpecContext, db *testDB, seconds ...int64) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		for i, s := range seconds {
			stamps[i] = telem.TimeStamp(s) * telem.SecondTS
		}
		for _, key := range []cesium.ChannelKey{d1, d2} {
			Expect(db.values(ctx, telem.TimeRangeMax, key)).To(Equal(seconds))
			Expect(db.stamps(ctx, key)).To(Equal(stamps))
		}
	}

	DescribeTable(
		"Should hold a handoff until a write in progress ends, and keep each channel "+
			"of the write",
		func(ctx SpecContext, highChannels func() []cesium.ChannelKey) {
			fs := newWriteHoldFS(dirOf(d1), dirOf(d2))
			DeferCleanup(fs.free)
			db := mustOpenDBOnFS(ctx, fs)
			low := openLow(ctx, db)
			high := openWriter(ctx, db, "high", 1, highChannels()...)
			MustSucceed(low.Write(ctx, low.frame([]cesium.ChannelKey{d1, d2}, 10)))
			MustSucceed(low.Commit(ctx))
			fs.armed.Store(true)
			written := make(chan cesium.Frame, 1)
			go func() {
				defer GinkgoRecover()
				written <- MustSucceed(low.Write(ctx, low.frame([]cesium.ChannelKey{d1, d2}, 11)))
			}()
			Eventually(ctx, fs.entered).Should(BeClosed())
			handed := handOff(high, highChannels()...)
			Consistently(handed, 100*time.Millisecond).ShouldNot(BeClosed())
			fs.free()
			Eventually(ctx, written).Should(Receive())
			Eventually(ctx, handed).Should(BeClosed())
			Expect(high.Close()).To(Succeed())
			MustSucceed(low.Commit(ctx))
			expectStored(ctx, db, 10, 11)
			Expect(low.Close()).To(Succeed())
		},
		Entry(
			"from a session that writes the same channels",
			func() []cesium.ChannelKey { return []cesium.ChannelKey{d1, d2} },
		),
		Entry(
			"from a session that writes one of the channels",
			func() []cesium.ChannelKey { return []cesium.ChannelKey{d1} },
		),
	)

	It("Should let control move and the new holder write while a session that only "+
		"persists is in a write of the same channels", func(ctx SpecContext) {
		fs := newWriteHoldFS(dirOf(d1), dirOf(d2))
		DeferCleanup(fs.free)
		db := mustOpenDBOnFS(ctx, fs)
		low := openLow(ctx, db)
		high := openWriter(ctx, db, "high", 1, d1, d2)
		fill := MustSucceed(db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: "fill", Name: "fill"},
			Channels:       []cesium.ChannelKey{d1, d2},
			Start:          1 * telem.SecondTS,
			Mode:           writer.ModePersistOnly,
		}))
		fs.armed.Store(true)
		filled := make(chan cesium.Frame, 1)
		go func() {
			defer GinkgoRecover()
			filled <- MustSucceed(
				fill.Write(ctx, fill.frame([]cesium.ChannelKey{d1, d2}, 1, 2)),
			)
		}()
		Eventually(ctx, fs.entered).Should(BeClosed())
		Eventually(ctx, handOff(high, d1, d2)).Should(BeClosed())
		MustSucceed(high.Write(ctx, high.frame([]cesium.ChannelKey{d1, d2}, 10)))
		MustSucceed(high.Commit(ctx))
		Expect(filled).ToNot(Receive())
		fs.free()
		Eventually(ctx, filled).Should(Receive())
		MustSucceed(fill.Commit(ctx))
		Expect(fill.Close()).To(Succeed())
		Expect(high.Close()).To(Succeed())
		Expect(low.Close()).To(Succeed())
		expectStored(ctx, db, 1, 2, 10)
	})

	It(
		"Should hold the next holder's handoff until a write in progress ends, and "+
			"keep each sample of its write at its time",
		func(ctx SpecContext) {
			fs := newWriteHoldFS(dirOf(d1))
			DeferCleanup(fs.free)
			db := mustOpenDBOnFS(ctx, fs)
			low := openLow(ctx, db)
			high := openWriter(ctx, db, "high", 1, d1, d2)
			MustSucceed(low.Write(ctx, low.frame([]cesium.ChannelKey{d1, d2}, 10)))
			MustSucceed(low.Commit(ctx))
			fs.armed.Store(true)
			lowWritten := make(chan cesium.Frame, 1)
			go func() {
				defer GinkgoRecover()
				lowWritten <- MustSucceed(low.Write(ctx, low.frame([]cesium.ChannelKey{d1, d2}, 11)))
			}()
			Eventually(ctx, fs.entered).Should(BeClosed())
			handed := handOff(high, d1, d2)
			Consistently(handed, 100*time.Millisecond).ShouldNot(BeClosed())
			fs.free()
			Eventually(ctx, lowWritten).Should(Receive())
			Eventually(ctx, handed).Should(BeClosed())
			MustSucceed(high.Write(ctx, high.frame([]cesium.ChannelKey{d2, d1}, 12)))
			MustSucceed(high.Commit(ctx))
			Expect(high.Close()).To(Succeed())
			MustSucceed(low.Commit(ctx))
			Expect(low.Close()).To(Succeed())
			expectStored(ctx, db, 10, 11, 12)
		},
	)
})

// recordTransfers records the transfers on the channels of names in the order that db
// notifies them. Each reads "<name>: <from>-><to>" with subject keys, and an empty key
// for no holder.
func recordTransfers(db *testDB, names map[cesium.ChannelKey]string) func() []string {
	var (
		mu        sync.Mutex
		transfers []string
	)
	DeferCleanup(db.OnControlUpdate(func(u controlUpdate) {
		mu.Lock()
		defer mu.Unlock()
		for _, t := range u.Transfers {
			var (
				from, to string
				key      cesium.ChannelKey
			)
			if t.From != nil {
				from, key = t.From.Subject.Key, t.From.Resource
			}
			if t.To != nil {
				to, key = t.To.Subject.Key, t.To.Resource
			}
			if name, ok := names[key]; ok {
				transfers = append(transfers, name+": "+from+"->"+to)
			}
		}
	}))
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(transfers)
	}
}

var _ = Describe("Control order", func() {
	var (
		db     *testDB
		c1, c2 cesium.ChannelKey
	)
	BeforeEach(func() { c1, c2 = GenerateChannelKey(), GenerateChannelKey() })
	// openDB opens db on fs with the stored channels c1 and c2.
	openDB := func(ctx SpecContext, fs xfs.FS) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fs)
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{Key: c1, DataType: telem.Int64T},
			cesiumtestutil.Channel{Key: c2, DataType: telem.Int64T},
		)).To(Succeed())
	}
	open := func(
		ctx SpecContext,
		subject string,
		auth control.Authority,
		channels ...cesium.ChannelKey,
	) (*storageWriter, error) {
		return db.OpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: subject, Name: subject},
			Channels:       channels,
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{auth},
		})
	}
	Context("Open", func() {
		BeforeEach(func(ctx SpecContext) { openDB(ctx, xfs.NewMem()) })
		It(
			"Should notify nothing and close the Cesium writer when a gate refuses "+
				"the open",
			func(ctx SpecContext) {
				c := MustSucceed(open(ctx, "c", 20, c2))
				transfers := recordTransfers(
					db,
					map[cesium.ChannelKey]string{c1: "c1", c2: "c2"},
				)
				Expect(db.OpenWriter(ctx, storageConfig{
					ControlSubject:    control.Subject{Key: "a", Name: "a"},
					Channels:          []cesium.ChannelKey{c1, c2},
					Start:             10 * telem.SecondTS,
					Authorities:       []control.Authority{10},
					ErrOnUnauthorized: new(true),
				})).Error().To(MatchError(control.ErrUnauthorized))
				Expect(transfers()).To(BeEmpty())
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{c1},
					nil,
					telem.TimeRangeMax,
				)).To(Succeed())
				Expect(c.Close()).To(Succeed())
			},
		)
	})
})

var _ = Describe("Writer control on the pointer log", func() {
	DescribeTable(
		"Should keep a writer open after another writer commits its samples",
		func(ctx SpecContext, refused bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			data := db.createStored(ctx, telem.Int64T)
			keys := []cesium.ChannelKey{data}
			open := func(name string, auth control.Authority) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       keys,
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{auth},
				}))
			}
			low := open("low", 1)
			MustSucceed(low.Write(ctx, low.frame(keys, 10)))
			high := open("high", 2)
			if refused {
				expectUnauthorized(low.Write(ctx, low.frame(keys, 11)))
			}
			MustSucceed(high.Write(ctx, high.frame(keys, 12)))
			Expect(MustSucceed(high.Commit(ctx))).To(Equal(12*telem.SecondTS + 1))
			Expect(high.Close()).To(Succeed())
			Expect(MustSucceed(low.Commit(ctx))).To(Equal(10*telem.SecondTS + 1))
			MustSucceed(low.Write(ctx, low.frame(keys, 13)))
			Expect(MustSucceed(low.Commit(ctx))).To(Equal(13*telem.SecondTS + 1))
			Expect(low.Close()).To(Succeed())
			Expect(
				db.values(ctx, telem.TimeRangeMax, data),
			).To(Equal([]int64{10, 12, 13}))
			Expect(db.stamps(ctx, data)).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 12 * telem.SecondTS, 13 * telem.SecondTS,
			}))
		},
		Entry("after a refused write", true),
		Entry("with no refused write", false),
	)

	It(
		"Should store the samples that a writer sends after the stored data that its "+
			"start sits in, once it takes the clock",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			key := db.createStored(ctx, telem.Int64T)
			keys := []cesium.ChannelKey{key}
			backfill := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "backfill", Name: "backfill"},
				Channels:       keys,
				Start:          19 * telem.SecondTS,
			}))
			MustSucceed(backfill.Write(ctx, backfill.frame(keys, 19, 20, 21)))
			MustSucceed(backfill.Commit(ctx))
			Expect(backfill.Close()).To(Succeed())
			w1 := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "w1", Name: "w1"},
				Channels:       []cesium.ChannelKey{key},
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{control.AuthorityAbsolute},
			}))
			w2 := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "w2", Name: "w2"},
				Channels:       []cesium.ChannelKey{key},
				Start:          20 * telem.SecondTS,
				Authorities: []control.Authority{
					control.AuthorityAbsolute - 1,
				},
			}))
			Expect(w1.Close()).To(Succeed())
			MustSucceed(w2.Write(ctx, w2.frame(keys, 22)))
			MustSucceed(w2.Commit(ctx))
			Expect(w2.Close()).To(Succeed())
			Expect(db.values(ctx, telem.TimeRangeMax, key)).
				To(Equal([]int64{19, 20, 21, 22}))
		},
	)

	It(
		"Should refuse a commit of the next holder of a clock over stored data, and keep "+
			"that data",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			key := db.createStored(ctx, telem.Int64T)
			keys := []cesium.ChannelKey{key}
			backfill := MustSucceed(db.OpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "backfill", Name: "backfill"},
				Channels:       keys,
				Start:          19 * telem.SecondTS,
			}))
			MustSucceed(backfill.Write(ctx, backfill.frame(keys, 19, 20, 21)))
			MustSucceed(backfill.Commit(ctx))
			Expect(backfill.Close()).To(Succeed())
			open := func(
				name string,
				start telem.TimeStamp,
				auth control.Authority,
			) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       []cesium.ChannelKey{key},
					Start:          start,
					Authorities:    []control.Authority{auth},
				}))
			}
			holder := open("holder", 10*telem.SecondTS, control.AuthorityAbsolute)
			next := open("next", 20*telem.SecondTS, control.AuthorityAbsolute-1)
			Expect(holder.Close()).To(Succeed())
			overlap := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("overlaps its stored data")),
			)
			MustSucceed(next.Write(ctx, next.frame(keys, 20)))
			Expect(next.Commit(ctx)).Error().To(overlap)
			Expect(next.Close()).To(overlap)
			Expect(db.values(ctx, telem.TimeRangeMax, key)).
				To(Equal([]int64{19, 20, 21}))
		},
	)

	It(
		"Should open a writer for the next holder of a clock when a failed write "+
			"broke the writer of the old holder",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			key := db.createStored(ctx, telem.Int64T)
			keys := []cesium.ChannelKey{key}
			open := func(name string, auth control.Authority) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       []cesium.ChannelKey{key},
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{auth},
				}))
			}
			holder := open("holder", control.AuthorityAbsolute)
			next := DeferClose(open("next", control.AuthorityAbsolute-1))
			outOfOrder := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("time out of order")),
			)
			Expect(holder.Write(ctx, holder.frame(keys, 11, 10))).Error().To(outOfOrder)
			Expect(holder.Close()).To(outOfOrder)
			MustSucceed(next.Write(ctx, next.frame(keys, 10, 11)))
			Expect(next.Commit(ctx)).To(Equal(11*telem.SecondTS + 1))
		},
	)

	It("Should store the samples of a writer that takes control of one channel of a "+
		"group at their own times",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			y := db.createStored(ctx, telem.Int64T)
			z := db.createStored(ctx, telem.Int64T)
			open := func(
				name string,
				auth control.Authority,
				keys ...cesium.ChannelKey,
			) *storageWriter {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: name, Name: name},
					Channels:       keys,
					Start:          1 * telem.SecondTS,
					Authorities:    []control.Authority{auth},
				}))
			}
			w1 := open("w1", 100, y, z)
			MustSucceed(w1.Write(ctx, w1.frame([]cesium.ChannelKey{y, z}, 1)))
			MustSucceed(w1.Commit(ctx))
			w2 := open("w2", 200, z)
			MustSucceed(w2.Write(ctx, w2.frame([]cesium.ChannelKey{z}, 2, 3)))
			MustSucceed(w2.Commit(ctx))
			Expect(w2.SetAuthority(storageConfig{
				Authorities: []control.Authority{50},
			})).To(Succeed())
			MustSucceed(w1.Write(ctx, w1.frame([]cesium.ChannelKey{y, z}, 4)))
			MustSucceed(w1.Commit(ctx))
			Expect(w1.Close()).To(Succeed())
			Expect(w2.Close()).To(Succeed())
			Expect(db.values(ctx, telem.TimeRangeMax, y)).To(Equal([]int64{1, 4}))
			Expect(db.values(ctx, telem.TimeRangeMax, z)).To(Equal([]int64{1, 2, 3, 4}))
			Expect(db.values(ctx, telem.NewRangeSeconds(2, 4), z)).
				To(Equal([]int64{2, 3}))
		},
	)
})
