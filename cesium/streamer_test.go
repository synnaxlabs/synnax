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
	"io"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// openStreamer opens a streamer on db with the given config and starts it in a signal
// context derived from ctx, returning the streamer's request inlet, its response
// outlet, and a closer that shuts the streamer down.
func openStreamer(ctx context.Context, db *cesium.DB, cfg cesium.StreamerConfig) (
	confluence.Inlet[cesium.StreamerRequest],
	confluence.Outlet[cesium.StreamerResponse],
	io.Closer,
) {
	GinkgoHelper()
	streamer := MustSucceed(db.NewStreamer(cfg))
	requests := confluence.NewStream[cesium.StreamerRequest](1)
	responses := confluence.NewStream[cesium.StreamerResponse](2)
	streamer.InFrom(requests)
	streamer.OutTo(responses)
	sCtx, cancel := signal.WithCancel(ctx)
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	return requests, responses, signal.NewHardShutdown(sCtx, cancel)
}

// streamWriter writes through a stream writer of a DB, which relays each written frame
// to the streamers of the DB.
type streamWriter struct {
	requests  confluence.Inlet[cesium.WriterRequest]
	responses confluence.Outlet[cesium.WriterResponse]
	closer    io.Closer
}

// openStreamWriter opens a stream writer of cfg on db, started in a signal context
// derived from ctx.
func openStreamWriter(
	ctx context.Context,
	db *cesium.DB,
	cfg cesium.WriterConfig,
) (*streamWriter, error) {
	w, err := db.NewStreamWriter(ctx, cfg)
	if err != nil {
		return nil, err
	}
	requests := confluence.NewStream[cesium.WriterRequest]()
	responses := confluence.NewStream[cesium.WriterResponse]()
	w.InFrom(requests)
	w.OutTo(responses)
	sCtx, cancel := signal.WithCancel(ctx)
	w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	return &streamWriter{
		requests:  requests,
		responses: responses,
		closer:    signal.NewHardShutdown(sCtx, cancel),
	}, nil
}

// Write queues fr for the stream writer and returns it.
func (w *streamWriter) Write(
	ctx context.Context,
	fr cesium.Frame,
) (cesium.Frame, error) {
	select {
	case w.requests.Inlet() <- cesium.WriterRequest{
		Command: cesium.WriterCommandWrite,
		Frame:   fr,
	}:
		return fr, nil
	case <-ctx.Done():
		return fr, ctx.Err()
	}
}

// Commit commits the stream writer and returns the end of the commit.
func (w *streamWriter) Commit(ctx context.Context) (telem.TimeStamp, error) {
	res, err := w.exec(ctx, cesium.WriterRequest{Command: cesium.WriterCommandCommit})
	return res.End, err
}

// WriteSync writes fr through a stream writer opened with Sync, and returns whether the
// write had control.
func (w *streamWriter) WriteSync(ctx context.Context, fr cesium.Frame) (bool, error) {
	res, err := w.exec(ctx, cesium.WriterRequest{
		Command: cesium.WriterCommandWrite,
		Frame:   fr,
	})
	return res.Authorized, err
}

// CommitAuthorized commits the stream writer, and returns the end of the commit and
// whether the commit and the writes before it had control.
func (w *streamWriter) CommitAuthorized(
	ctx context.Context,
) (telem.TimeStamp, bool, error) {
	res, err := w.exec(ctx, cesium.WriterRequest{Command: cesium.WriterCommandCommit})
	return res.End, res.Authorized, err
}

// exec sends req and returns the first response to its command or with an error.
func (w *streamWriter) exec(
	ctx context.Context,
	req cesium.WriterRequest,
) (cesium.WriterResponse, error) {
	select {
	case w.requests.Inlet() <- req:
	case <-ctx.Done():
		return cesium.WriterResponse{}, ctx.Err()
	}
	for res := range w.responses.Outlet() {
		if res.Err != nil || res.Command == req.Command {
			return res, res.Err
		}
	}
	return cesium.WriterResponse{}, io.ErrClosedPipe
}

// Close stops the stream writer and returns the first error of its responses.
func (w *streamWriter) Close() error {
	w.requests.Close()
	var err error
	for res := range w.responses.Outlet() {
		if err == nil {
			err = res.Err
		}
	}
	return errors.Join(err, w.closer.Close())
}

var _ = Describe("Streamer Behavior", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var (
				db *cesium.DB
				fs fs.FS
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				fs = openFS()
				db = mustOpenDBOnFS(ctx, fs)
			})

			Describe("Happy Path", func() {
				It(
					"Should subscribe to written frames for the given channels",
					func(ctx SpecContext) {
						var basic1 cesium.ChannelKey = 1
						By("Creating a channel")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      basic1,
								Name:     "Planck",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						)).To(Succeed())
						w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{basic1},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{basic1},
						})

						d := telem.NewSeriesSecondsTSV(10, 11, 12)
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{basic1},
							[]telem.Series{d},
						)))

						var f cesium.StreamerResponse
						Eventually(o.Outlet()).Should(Receive(&f))
						Expect(f.Frame.Count()).To(Equal(1))
						d.Alignment = telem.NewAlignment(telem.LeadingDomain+1, 0)
						d.TimeRange = (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
						Expect(f.Frame.SeriesAt(0)).To(Equal(d))
						Expect(closer.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should deliver writes issued after a subscription update is sent",
					func(ctx SpecContext) {
						all := []cesium.ChannelKey{
							GenerateChannelKey(),
							GenerateChannelKey(),
							GenerateChannelKey(),
						}
						live, b, c := all[0], all[1], all[2]
						writers := make(map[cesium.ChannelKey]*streamWriter)
						for i, key := range all {
							Expect(db.CreateChannel(ctx, cesium.Channel{
								Key:      key,
								Name:     []string{"Meitner", "Noether", "Franklin"}[i],
								DataType: telem.Int64T,
								Virtual:  true,
							})).To(Succeed())
							cfg := cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{key},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}
							writers[key] = MustOpen(openStreamWriter(ctx, db, cfg))
						}
						write := func(key cesium.ChannelKey) {
							GinkgoHelper()
							MustSucceed(writers[key].Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{key},
								[]telem.Series{telem.NewSeriesV[int64](1)},
							)))
						}
						expectFrame := func(
							o confluence.Outlet[cesium.StreamerResponse],
							key cesium.ChannelKey,
						) {
							GinkgoHelper()
							var res cesium.StreamerResponse
							Eventually(o.Outlet()).Should(Receive(&res))
							Expect(res.Frame.KeysSlice()).To(ConsistOf(key))
						}
						r, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{live},
						})
						DeferClose(closer)
						// The relay hands a frame to streamers in the order they
						// opened, so a frame the observer holds has reached o too.
						_, observer, observerCloser := openStreamer(
							ctx,
							db,
							cesium.StreamerConfig{Channels: all},
						)
						DeferClose(observerCloser)
						for i := range 10 {
							added := []cesium.ChannelKey{b, c}[i%2]
							// Three frames fill the response buffer and block the
							// streamer, so the update and the next frame wait together.
							for range 3 {
								write(live)
								expectFrame(observer, live)
							}
							r.Inlet() <- cesium.StreamerRequest{
								Channels: []cesium.ChannelKey{live, added},
							}
							write(added)
							expectFrame(observer, added)
							for range 3 {
								expectFrame(o, live)
							}
							expectFrame(o, added)
						}
					},
				)
			})

			Describe("Writer is in PersistOnly mode", func() {
				It("Should not receive any frames", func(ctx SpecContext) {
					var basic2 cesium.ChannelKey = 3
					By("Creating a channel")
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      basic2,
							Name:     "Bohr",
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
					)).To(Succeed())
					w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
						Channels:       []cesium.ChannelKey{basic2},
						Start:          10 * telem.SecondTS,
						Mode:           cesium.WriterModePersistOnly,
						ControlSubject: testSubject,
					}))
					_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
						Channels: []cesium.ChannelKey{basic2},
					})

					d := telem.NewSeriesSecondsTSV(10, 11, 12)
					MustSucceed(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{basic2},
						[]telem.Series{d},
					)))

					Consistently(o.Outlet()).ShouldNot(Receive())
					Expect(closer.Close()).To(Succeed())
					Expect(w.Close()).To(Succeed())
				})
			})

			Describe("Virtual Channels", func() {
				It(
					"Should subscribe to written frames for virtual channels",
					func(ctx SpecContext) {
						var basic2 cesium.ChannelKey = 4
						By("Creating a channel")
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      basic2,
								Name:     "Heisenberg",
								DataType: telem.Int64T,
								Virtual:  true,
							},
						)).To(Succeed())
						w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{basic2},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{basic2},
						})

						written := telem.NewSeriesV[int64](1, 2, 3)
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{basic2},
							[]telem.Series{written},
						)))
						var res cesium.StreamerResponse
						Eventually(o.Outlet()).Should(Receive(&res))
						Expect(res.Frame.Count()).To(Equal(1))
						written.Alignment = telem.NewAlignment(telem.LeadingDomain+1, 0)
						Expect(res.Frame.SeriesAt(0)).To(Equal(written))
						Expect(closer.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)
			})

			Describe("Time Range Stamping", func() {
				It(
					"Should stamp streamed series with the index series' time range",
					func(ctx SpecContext) {
						idx := GenerateChannelKey()
						data := GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								Name:     "Noether",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Key:      data,
								Name:     "Germain",
								DataType: telem.Float32T,
								Index:    idx,
							},
						)).To(Succeed())
						w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{idx, data},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{idx, data},
						})
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx, data},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(10, 11, 12),
								telem.NewSeriesV[float32](1, 2, 3),
							},
						)))
						var res cesium.StreamerResponse
						Eventually(o.Outlet()).Should(Receive(&res))
						expected := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
						Expect(
							res.Frame.Get(idx).Series[0].TimeRange,
						).To(Equal(expected))
						Expect(
							res.Frame.Get(data).Series[0].TimeRange,
						).To(Equal(expected))
						Expect(closer.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should leave series unstamped when the frame does not carry the index",
					func(ctx SpecContext) {
						idx := GenerateChannelKey()
						data := GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								Name:     "Franklin",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
							cesium.Channel{
								Key:      data,
								Name:     "Meitner",
								DataType: telem.Float32T,
								Index:    idx,
							},
						)).To(Succeed())
						idxW := MustSucceed(
							openStreamWriter(ctx, db, cesium.WriterConfig{
								Channels:       []cesium.ChannelKey{idx},
								Start:          10 * telem.SecondTS,
								ControlSubject: testSubject,
							}),
						)
						MustSucceed(idxW.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
						)))
						MustSucceed(idxW.Commit(ctx))
						Expect(idxW.Close()).To(Succeed())
						w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{data},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{data},
						})
						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{data},
							[]telem.Series{telem.NewSeriesV[float32](1, 2, 3)},
						)))
						var res cesium.StreamerResponse
						Eventually(o.Outlet()).Should(Receive(&res))
						Expect(res.Frame.Get(data).Series[0].TimeRange).To(
							Equal(telem.TimeRangeZero),
						)
						Expect(closer.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)
			})

			Describe("Group Propagation", func() {
				It(
					"Should propagate the writer's group to the streamer response",
					func(ctx SpecContext) {
						var groupCh cesium.ChannelKey = 7
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      groupCh,
								Name:     "GroupTest",
								DataType: telem.Int64T,
								Virtual:  true,
							},
						)).To(Succeed())
						w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{groupCh},
							Start:    10 * telem.SecondTS,
							ControlSubject: control.Subject{
								Name:  "GroupWriter",
								Group: 42,
							},
						}))
						_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{groupCh},
						})

						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{groupCh},
							[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
						)))
						var res cesium.StreamerResponse
						Eventually(o.Outlet()).Should(Receive(&res))
						Expect(res.Group).To(Equal(uint32(42)))
						Expect(res.Frame.Count()).To(Equal(1))
						Expect(closer.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)
				It(
					"Should set group to zero when the writer has no group",
					func(ctx SpecContext) {
						var noGroupCh cesium.ChannelKey = 8
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      noGroupCh,
								Name:     "NoGroupTest",
								DataType: telem.Int64T,
								Virtual:  true,
							},
						)).To(Succeed())
						w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{noGroupCh},
							Start:          10 * telem.SecondTS,
							ControlSubject: control.Subject{Name: "NoGroupWriter"},
						}))
						_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{noGroupCh},
						})

						MustSucceed(w.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{noGroupCh},
							[]telem.Series{telem.NewSeriesV[int64](4, 5, 6)},
						)))
						var res cesium.StreamerResponse
						Eventually(o.Outlet()).Should(Receive(&res))
						Expect(res.Group).To(Equal(uint32(0)))
						Expect(closer.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)
			})

			Describe("Channel Validation", func() {
				It(
					"Should allow subscription updates for channels that do not exist",
					func(ctx SpecContext) {
						key := GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      key,
								Name:     "Noether",
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						)).To(Succeed())
						w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						r, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{})

						r.Inlet() <- cesium.StreamerRequest{
							Channels: []cesium.ChannelKey{key, GenerateChannelKey()},
						}

						// The subscription update is applied asynchronously, so writes
						// racing ahead of it are dropped. Retry with increasing
						// timestamps
						// until a frame comes through.
						var res cesium.StreamerResponse
						ts := telem.TimeStamp(10)
						Eventually(func(g Gomega) {
							g.Expect(w.Write(
								ctx,
								telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(ts)),
							)).Error().ToNot(HaveOccurred())
							ts++
							g.Expect(o.Outlet()).To(Receive(&res))
						}).Should(Succeed())
						Expect(res.Frame.KeysSlice()).To(ConsistOf(key))
						Expect(closer.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)
			})

			Describe("Slow Consumers", func() {
				It(
					"Should buffer frames for a consumer that stalls during writes",
					func(ctx SpecContext) {
						const bufferSize = 10
						// Writing past the relay's total buffered capacity would force
						// the writer to block until the relay times out and drops
						// frames for the stalled consumer, so undersized buffering
						// surfaces as missing frames in the drain below. The long
						// slow-consumer timeout keeps the relay from dropping a frame
						// when a scheduling stall delays the drain.
						const frameCount int64 = 2 * bufferSize
						subFS := MustSucceed(fs.Sub("slow-consumer"))
						subDB := mustOpenDBOnFS(
							ctx,
							subFS,
							cesium.WithRelayBufferSize(bufferSize),
							cesium.WithStreamBufferSize(bufferSize),
							cesium.WithSlowConsumerTimeout(10*time.Second),
						)
						key := GenerateChannelKey()
						Expect(subDB.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      key,
								Name:     "Feynman",
								DataType: telem.Int64T,
								Virtual:  true,
							},
						)).To(Succeed())
						w := MustOpen(openStreamWriter(ctx, subDB, cesium.WriterConfig{
							Channels:       []cesium.ChannelKey{key},
							Start:          10 * telem.SecondTS,
							ControlSubject: testSubject,
						}))
						_, o, closer := openStreamer(ctx, subDB, cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{key},
						})
						DeferClose(closer)

						for v := range frameCount {
							MustSucceed(
								w.Write(
									ctx,
									telem.UnaryFrame(key, telem.NewSeriesV(v)),
								),
							)
						}
						for v := range frameCount {
							var res cesium.StreamerResponse
							Eventually(o.Outlet()).Should(Receive(&res))
							Expect(res.Frame.Count()).To(Equal(1))
							Expect(res.Frame.SeriesAt(0)).To(MatchSeriesDataV(v))
						}
					},
				)
			})

			Describe("Closed", func() {
				It(
					"Should not allow opening a streamer on a closed db",
					func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(subDB.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							Name:     "Einstein",
							DataType: telem.TimestampT,
							IsIndex:  true,
						})).To(Succeed())
						Expect(subDB.Close()).To(Succeed())
						Expect(subDB.NewStreamer(cesium.StreamerConfig{
							Channels: []cesium.ChannelKey{key},
						})).Error().To(MatchError(cesium.ErrDBClosed))

						Expect(fs.Remove("closed-fs")).To(Succeed())
					},
				)
			})
		})
	}
})

var _ = Describe("Virtual Channel Streaming", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var db *cesium.DB
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				db = mustOpenDBOnFS(ctx, openFS())
			})

			It("Should deliver written frames to streamers", func(ctx SpecContext) {
				key := GenerateChannelKey()
				Expect(
					db.CreateChannel(ctx, virtualChannel(key, "streamed")),
				).To(Succeed())
				w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
					Channels:       []cesium.ChannelKey{key},
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
					Channels: []cesium.ChannelKey{key},
				})

				d := telem.NewSeriesV[int64](1, 2, 3)
				MustSucceed(w.Write(ctx, telem.UnaryFrame(key, d)))

				var res cesium.StreamerResponse
				Eventually(o.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Count()).To(Equal(1))
				d.Alignment = telem.NewAlignment(telem.LeadingDomain+1, 0)
				Expect(res.Frame.SeriesAt(0)).To(Equal(d))
				Expect(closer.Close()).To(Succeed())
				Expect(w.Close()).To(Succeed())
			})
		})
	}
})

var _ = Describe("Streamer after Run stops", func() {
	It("Should end the streamer with a closed DB error", func(ctx SpecContext) {
		db := DeferClose(openDBOnFS(ctx, FileSystems["memFS"]()))
		stop := StartRun(db.Run)
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, virtualChannel(key, "boulder"))).To(Succeed())
		_, o, closer := openStreamer(ctx, db, cesium.StreamerConfig{
			Channels: []cesium.ChannelKey{key},
		})
		stop()
		Eventually(o.Outlet()).Should(BeClosed())
		Expect(closer.Close()).To(MatchError(cesium.ErrDBClosed))
	})
})
