// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
	runsv2 "github.com/sift-stack/sift/go/gen/sift/runs/v2"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xuuid "github.com/synnaxlabs/x/uuid"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// recorder collects what an engine reports.
type recorder struct {
	mu          sync.Mutex
	checkpoints []ingest.Checkpoint
	retries     []error
	runRetries  []error
}

func (r *recorder) onCheckpoint(_ context.Context, cp ingest.Checkpoint) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkpoints = append(r.checkpoints, cp)
	return nil
}

func (r *recorder) onRetry(_ context.Context, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retries = append(r.retries, err)
}

func (r *recorder) onRunRetry(_ context.Context, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runRetries = append(r.runRetries, err)
}

func (r *recorder) last() ingest.Checkpoint {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.checkpoints) == 0 {
		return ingest.Checkpoint{}
	}
	return r.checkpoints[len(r.checkpoints)-1]
}

// positions returns the position of index in each checkpoint.
func (r *recorder) positions(index channel.Key) []telem.TimeStamp {
	r.mu.Lock()
	defer r.mu.Unlock()
	positions := make([]telem.TimeStamp, len(r.checkpoints))
	for i, cp := range r.checkpoints {
		positions[i] = cp.Positions[index]
	}
	return positions
}

// count returns how many checkpoints the engine reported.
func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.checkpoints)
}

func (r *recorder) samples() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n uint64
	for _, cp := range r.checkpoints {
		n += cp.Samples
	}
	return n
}

func (r *recorder) retryErrors() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.retries...)
}

func (r *recorder) runRetryErrors() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.runRetries...)
}

// at returns the timestamp s seconds after the epoch.
func at(s int) telem.TimeStamp { return telem.TimeStamp(s) * telem.SecondTS }

// point returns the point Sift stores for a value written at ts.
func point(ts telem.TimeStamp, v any) fake.Point {
	return fake.Point{Time: time.Unix(0, int64(ts)).UTC(), Value: v}
}

// racingConn creates each run on its own just before the engine does, as a second
// engine for the same asset would.
type racingConn struct{ grpc.ClientConnInterface }

func (c racingConn) Invoke(
	ctx context.Context,
	method string,
	args, reply any,
	opts ...grpc.CallOption,
) error {
	if method == "/sift.runs.v2.RunService/CreateAdhocRun" {
		var first runsv2.CreateAdhocRunResponse
		if err := c.ClientConnInterface.Invoke(
			ctx,
			method,
			args,
			&first,
			opts...,
		); err != nil {
			return err
		}
	}
	return c.ClientConnInterface.Invoke(ctx, method, args, reply, opts...)
}

// stallConn holds each call that lists ingestion configs until release closes or the
// context of the call ends.
type stallConn struct {
	grpc.ClientConnInterface
	release <-chan struct{}
	// stalled counts the calls held.
	stalled *atomic.Int32
}

func (c stallConn) Invoke(
	ctx context.Context,
	method string,
	args, reply any,
	opts ...grpc.CallOption,
) error {
	if method == "/sift.ingestion_configs.v2.IngestionConfigService/ListIngestionConfigs" {
		c.stalled.Add(1)
		select {
		case <-c.release:
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		}
	}
	return c.ClientConnInterface.Invoke(ctx, method, args, reply, opts...)
}

var _ = Describe("DefaultConfig", func() {
	It("Should retry after 1 s, doubling to a cap of 30 s, without a limit", func() {
		Expect(ingest.DefaultConfig.Retry).To(And(
			HaveField("BaseInterval", time.Second),
			HaveField("Scale", 2.0),
			HaveField("MaxInterval", 30*time.Second),
			HaveField("MaxRetries", breaker.InfiniteRetries),
		))
	})
})

var _ = Describe("Engine", func() {
	var (
		server *fake.Server
		conn   *grpc.ClientConn
		rec    *recorder
	)

	BeforeEach(func() {
		server = MustOpen(fake.Open(fake.Config{}))
		conn = MustOpen(grpc.NewClient(
			server.Address(),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		rec = &recorder{}
	})

	open := func(
		ctx context.Context,
		keys channel.Keys,
		cfgs ...ingest.Config,
	) *ingest.Engine {
		GinkgoHelper()
		return MustSucceed(ingest.New(ctx, append([]ingest.Config{{
			DB:           db,
			Framer:       framerSvc,
			Channel:      channelSvc,
			Conn:         conn,
			Asset:        "stand",
			Keys:         keys,
			OnCheckpoint: rec.onCheckpoint,
			OnRetry:      rec.onRetry,
			OnRunRetry:   rec.onRunRetry,
			Retry: breaker.Config{
				BaseInterval: 5 * time.Millisecond,
				MaxRetries:   breaker.InfiniteRetries,
			},
		}}, cfgs...)...))
	}

	Describe("DefaultConfig", func() {
		It("Should read 100,000 index samples at a time", func() {
			Expect(ingest.DefaultConfig.ChunkSize).To(BeEquivalentTo(100_000))
		})
	})

	Describe("New", func() {
		It("Should reject a negative chunk size", func(ctx SpecContext) {
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Asset:        "stand",
				Keys:         channel.Keys{1},
				OnCheckpoint: rec.onCheckpoint,
				ChunkSize:    -1,
			})).Error().To(MatchError(ContainSubstring("chunk_size")))
		})

		It("Should reject a config without an asset", func(ctx SpecContext) {
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Keys:         channel.Keys{1},
				OnCheckpoint: rec.onCheckpoint,
			})).Error().To(MatchError(ContainSubstring("asset: required")))
		})

		It("Should reject a virtual channel", func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     "virtual_" + uuid.New().String()[:8],
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Asset:        "stand",
				Keys:         channel.Keys{ch.Key()},
				OnCheckpoint: rec.onCheckpoint,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("channel "+ch.Name+" is virtual, and the Core stores no "+
					"data for virtual channels"),
			))
		})

		It("Should reject a calculated channel", func(ctx SpecContext) {
			data := createData(ctx, createIndex(ctx), telem.Float64T)
			ch := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calculated_" + uuid.New().String()[:8],
				DataType:   telem.Float64T,
				Expression: "return " + data.Name + " * 2",
			}))
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Asset:        "stand",
				Keys:         channel.Keys{ch.Key()},
				OnCheckpoint: rec.onCheckpoint,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("channel "+ch.Name+" is virtual, and the Core stores no "+
					"data for virtual channels"),
			))
		})

		DescribeTable("Should reject a channel with a name Sift cannot take",
			func(ctx SpecContext, longIndex bool) {
				name := strings.Repeat("a", 248) + uuid.New().String()[:8]
				idx := channel.Channel{
					Name:     "time_" + uuid.New().String()[:8],
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				data := channel.Channel{
					Name:     "data_" + uuid.New().String()[:8],
					DataType: telem.Float64T,
				}
				if longIndex {
					idx.Name = name
				} else {
					data.Name = name
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					if err := w.Create(ctx, &idx); err != nil {
						return err
					}
					data.LocalIndex = idx.LocalKey
					return w.Create(ctx, &data)
				})).To(Succeed())
				Expect(ingest.New(ctx, ingest.Config{
					DB:           db,
					Framer:       framerSvc,
					Channel:      channelSvc,
					Conn:         conn,
					Asset:        "stand",
					Keys:         channel.Keys{data.Key()},
					OnCheckpoint: rec.onCheckpoint,
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("channel "+name+" has a name longer than the 255 "+
						"characters Sift allows"),
				))
			},
			Entry("a data channel", false),
			Entry("an index", true),
		)

		It("Should reject a set of only index channels", func(ctx SpecContext) {
			idx := createIndex(ctx)
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Asset:        "stand",
				Keys:         channel.Keys{idx.Key()},
				OnCheckpoint: rec.onCheckpoint,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("select at least one channel that is not an index"),
			))
		})

		It("Should return not found for a channel that does not exist",
			func(ctx SpecContext) {
				Expect(ingest.New(ctx, ingest.Config{
					DB:           db,
					Framer:       framerSvc,
					Channel:      channelSvc,
					Conn:         conn,
					Asset:        "stand",
					Keys:         channel.Keys{channel.Key(1<<16 | 60000)},
					OnCheckpoint: rec.onCheckpoint,
				})).Error().To(MatchError(query.ErrNotFound))
			})
	})

	Describe("Data types", func() {
		// writeAs writes one sample of s to ch at the given second, in the type of s.
		writeAs := func(
			ctx context.Context,
			idx, ch channel.Channel,
			second int,
			s telem.Series,
		) {
			GinkgoHelper()
			keys := channel.Keys{idx.Key(), ch.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          at(second),
				ControlSubject: testSubject,
				DataTypes:      map[channel.Key]telem.DataType{ch.Key(): s.DataType},
			}))
			Expect(MustSucceed(w.Write(frame.NewMulti(
				keys,
				[]telem.Series{telem.NewSeriesV(at(second)), s},
			)))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		all := telem.TimeRange{Start: at(0), End: at(10)}

		It("Should send a channel in the one type that holds each of its stored "+
			"types", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float32T)
			writeAs(ctx, idx, ch, 1, telem.NewSeriesV[float32](1.5))
			writeAs(ctx, idx, ch, 2, telem.NewSeriesV[int32](7))
			e := open(ctx, channel.Keys{ch.Key()})
			Expect(e.Dropped()).To(BeEmpty())
			Expect(e.Upload(ctx, all, nil)).To(Succeed())
			Expect(server.Points("stand", ch.Name)).To(Equal([]fake.Point{
				point(at(1), 1.5),
				point(at(2), 7.0),
			}))
		})

		It("Should take only the stored types in its time range", func(
			ctx SpecContext,
		) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float32T)
			writeAs(ctx, idx, ch, 1, telem.NewSeriesV[int32](7))
			writeAs(ctx, idx, ch, 2, telem.NewSeriesV[float32](2.5))
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				TimeRange: telem.TimeRange{Start: at(2), End: at(10)},
			})
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(2), End: at(10)}, nil)).
				To(Succeed())
			Expect(server.Points("stand", ch.Name)).To(Equal([]fake.Point{
				point(at(2), float32(2.5)),
			}))
		})

		It("Should leave out a channel with text and numbers, and send the others",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				mixed := createData(ctx, idx, telem.Float32T)
				kept := createData(ctx, idx, telem.Float64T)
				writeAs(ctx, idx, mixed, 1, telem.NewSeriesV[float32](1.5))
				writeAs(ctx, idx, mixed, 2, telem.NewSeriesV("open"))
				write(ctx, idx, []telem.TimeStamp{at(3)},
					map[channel.Key]telem.Series{kept.Key(): telem.NewSeriesV(3.0)})
				e := open(ctx, channel.Keys{mixed.Key(), kept.Key()})
				Expect(e.Dropped()).To(HaveExactElements(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"channel %s holds samples of the data types float32, string",
						mixed.Name,
					)),
				)))
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(server.Points("stand", kept.Name)).To(Equal([]fake.Point{
					point(at(3), 3.0),
				}))
				Expect(server.Points("stand", mixed.Name)).To(BeEmpty())
			},
		)

		It("Should fail a new engine that leaves out every channel", func(
			ctx SpecContext,
		) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float32T)
			writeAs(ctx, idx, ch, 1, telem.NewSeriesV("open"))
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Asset:        "stand",
				Keys:         channel.Keys{ch.Key()},
				OnCheckpoint: rec.onCheckpoint,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"channel %s holds samples of the data types float32, string",
					ch.Name,
				)),
			))
		})

		It("Should end an upload with no retry on a sample that does not convert",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float32T)
				writeAs(ctx, idx, ch, 1, telem.NewSeriesV[float32](1.5))
				e := open(ctx, channel.Keys{ch.Key()})
				writeAs(ctx, idx, ch, 2, telem.NewSeriesV("open"))
				Expect(e.Upload(ctx, all, nil)).To(MatchError(ContainSubstring(
					"channel %s: cannot convert a string series to float32",
					ch.Name,
				)))
				Expect(rec.retryErrors()).To(BeEmpty())
			},
		)

		It("Should end an upload with no retry on a sample that converts with loss",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Int32T)
				writeAs(ctx, idx, ch, 1, telem.NewSeriesV[int32](1))
				e := open(ctx, channel.Keys{ch.Key()})
				writeAs(ctx, idx, ch, 2, telem.NewSeriesV[float32](1.5))
				Expect(e.Upload(ctx, all, nil)).To(MatchError(ContainSubstring(
					"channel %s: value 1.5 of a float32 series is not a whole number",
					ch.Name,
				)))
				Expect(rec.retryErrors()).To(BeEmpty())
			},
		)

		It("Should send a sample of a new type that converts exactly",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Int32T)
				writeAs(ctx, idx, ch, 1, telem.NewSeriesV[int32](1))
				e := open(ctx, channel.Keys{ch.Key()})
				writeAs(ctx, idx, ch, 2, telem.NewSeriesV[float32](2))
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(server.Points("stand", ch.Name)).To(Equal([]fake.Point{
					point(at(1), int32(1)),
					point(at(2), int32(2)),
				}))
			},
		)
	})

	Describe("Validate", func() {
		It("Should accept stored channels", func(ctx SpecContext) {
			ch := createData(ctx, createIndex(ctx), telem.Float64T)
			Expect(ingest.Validate(ctx, db, channelSvc, channel.Keys{ch.Key()})).
				To(Succeed())
		})

		It("Should reject a channel that New rejects", func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     "virtual_" + uuid.New().String()[:8],
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(ingest.Validate(ctx, db, channelSvc, channel.Keys{ch.Key()})).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("channel "+ch.Name+" is virtual")),
				))
		})

		It("Should return not found for a channel that does not exist",
			func(ctx SpecContext) {
				Expect(ingest.Validate(
					ctx,
					db,
					channelSvc,
					channel.Keys{channel.Key(1<<16 | 60000)},
				)).To(MatchError(query.ErrNotFound))
			})
	})

	Describe("Indexes", func() {
		It("Should return the index of each channel in key order",
			func(ctx SpecContext) {
				idxA, idxB := createIndex(ctx), createIndex(ctx)
				a := createData(ctx, idxA, telem.Float64T)
				b := createData(ctx, idxB, telem.Float64T)
				e := open(ctx, channel.Keys{b.Key(), a.Key(), idxA.Key()})
				Expect(e.Indexes()).To(Equal(channel.Keys{idxA.Key(), idxB.Key()}))
			})
	})

	Describe("Upload", func() {
		It("Should send the samples in the time range", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(1), at(2), at(3), at(4)},
				map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeriesV(1.0, 2.0, 3.0, 4.0),
				})
			e := open(ctx, channel.Keys{ch.Key()})
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(2), End: at(4)}, nil)).
				To(Succeed())
			Expect(server.Points("stand", ch.Name)).To(Equal([]fake.Point{
				point(at(2), 2.0),
				point(at(3), 3.0),
			}))
			Expect(rec.last().Positions).To(Equal(ingest.Positions{idx.Key(): at(4)}))
			Expect(rec.samples()).To(Equal(uint64(2)))
		})

		DescribeTable("Should convert each data type",
			func(ctx SpecContext, s telem.Series, expected any) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, s.DataType)
				write(ctx, idx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): s})
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", ch.Name)).To(Equal([]fake.Point{
					point(at(1), expected),
				}))
			},
			Entry("float64", telem.NewSeriesV(1.5), 1.5),
			Entry("float32", telem.NewSeriesV[float32](1.5), float32(1.5)),
			Entry("int8", telem.NewSeriesV[int8](-8), int32(-8)),
			Entry("int16", telem.NewSeriesV[int16](-16), int32(-16)),
			Entry("int32", telem.NewSeriesV[int32](-32), int32(-32)),
			Entry("int64", telem.NewSeriesV[int64](-64), int64(-64)),
			Entry("uint8", telem.NewSeriesV[uint8](8), uint32(8)),
			Entry("uint16", telem.NewSeriesV[uint16](16), uint32(16)),
			Entry("uint32", telem.NewSeriesV[uint32](32), uint32(32)),
			Entry("uint64", telem.NewSeriesV[uint64](64), uint64(64)),
			Entry("timestamp", telem.NewSeriesV(at(5)), int64(at(5))),
			Entry("boolean", telem.NewSeriesV(true), true),
			Entry("string", telem.NewSeriesV("open"), "open"),
			Entry("json", MustSucceed(telem.NewJSONSeriesV(map[string]int{"a": 1})),
				`{"a":1}`),
			Entry(
				"uuid",
				telem.NewSeriesV(
					uuid.MustParse("1b4e28ba-2fa1-11d2-883f-0016d3cca427"),
				),
				"1b4e28ba-2fa1-11d2-883f-0016d3cca427",
			),
			Entry("bytes", telem.NewSeriesV([]byte{1, 2}), []byte{1, 2}),
		)

		It("Should send every sample of a channel that starts after its index",
			func(ctx SpecContext) {
				const chunkSize, before, count = 100, 150, 120
				idx := createIndex(ctx)
				stamps := make([]telem.TimeStamp, before)
				for i := range before {
					stamps[i] = at(1) + telem.TimeStamp(i)
				}
				write(ctx, idx, stamps, nil)
				ch := createData(ctx, idx, telem.Float64T)
				later := make([]telem.TimeStamp, count)
				values := make([]float64, count)
				for i := range count {
					later[i] = at(2) + telem.TimeStamp(i)
					values[i] = float64(i)
				}
				write(ctx, idx, later,
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeries(values)})
				e := open(
					ctx,
					channel.Keys{ch.Key()},
					ingest.Config{ChunkSize: chunkSize},
				)
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)).
					To(Succeed())
				points := server.Points("stand", ch.Name)
				Expect(points).To(HaveLen(count))
				Expect(
					points[count-1],
				).To(Equal(point(later[count-1], float64(count-1))))
			})

		It("Should send one flow per index", func(ctx SpecContext) {
			idxA, idxB := createIndex(ctx), createIndex(ctx)
			a := createData(ctx, idxA, telem.Float64T)
			b := createData(ctx, idxB, telem.Int32T)
			write(ctx, idxA, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{a.Key(): telem.NewSeriesV(1.0)})
			write(ctx, idxB, []telem.TimeStamp{at(2)},
				map[channel.Key]telem.Series{b.Key(): telem.NewSeriesV[int32](2)})
			e := open(ctx, channel.Keys{a.Key(), b.Key()})
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)).
				To(Succeed())
			Expect(server.Points("stand", a.Name)).To(Equal([]fake.Point{
				point(at(1), 1.0),
			}))
			Expect(server.Points("stand", b.Name)).To(Equal([]fake.Point{
				point(at(2), int32(2)),
			}))
			Expect(server.IngestionConfigs()).To(HaveLen(1))
		})

		It("Should start each index at its position", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(1), at(2), at(3)},
				map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeriesV(1.0, 2.0, 3.0),
				})
			e := open(ctx, channel.Keys{ch.Key()})
			Expect(e.Upload(
				ctx,
				telem.TimeRange{Start: at(0), End: at(4)},
				ingest.Positions{idx.Key(): at(2) + 1},
			)).To(Succeed())
			Expect(server.Points("stand", ch.Name)).To(Equal([]fake.Point{
				point(at(3), 3.0),
			}))
		})

		It("Should send an empty value where a channel has no sample",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				a := createData(ctx, idx, telem.Float64T)
				b := createData(ctx, idx, telem.Float64T)
				write(ctx, idx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{a.Key(): telem.NewSeriesV(1.0)})
				write(ctx, idx, []telem.TimeStamp{at(2)},
					map[channel.Key]telem.Series{
						a.Key(): telem.NewSeriesV(2.0),
						b.Key(): telem.NewSeriesV(20.0),
					})
				e := open(ctx, channel.Keys{a.Key(), b.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", a.Name)).To(HaveLen(2))
				Expect(server.Points("stand", b.Name)).To(Equal([]fake.Point{
					point(at(2), 20.0),
				}))
				Expect(server.Invalid()).To(BeEmpty())
			})

		It("Should reuse the ingestion config of an earlier engine",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				write(ctx, idx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				tr := telem.TimeRange{Start: at(0), End: at(2)}
				Expect(open(ctx, channel.Keys{ch.Key()}).Upload(ctx, tr, nil)).
					To(Succeed())
				Expect(open(ctx, channel.Keys{ch.Key()}).Upload(ctx, tr, nil)).
					To(Succeed())
				Expect(server.IngestionConfigs()).To(HaveLen(1))
			})

		It("Should retry when Sift reports an ingestion config that it does not list",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				write(ctx, idx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				server.FailConfigs(status.Error(codes.AlreadyExists, "exists"))
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", ch.Name)).To(HaveLen(1))
				Expect(rec.retryErrors()).To(HaveExactElements(MatchError(
					"Sift reported an ingestion config that it does not list",
				)))
			})

		It("Should retry a temporary failure from the confirmed positions",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				write(ctx, idx, []telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0, 2.0)})
				server.Fail(status.Error(codes.Unavailable, "down"))
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", ch.Name)).To(HaveLen(2))
				Expect(rec.retryErrors()).To(HaveExactElements(
					MatchError(ContainSubstring("down")),
				))
			})

		It("Should return the last error once it runs out of retries",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				write(ctx, idx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				server.Fail(
					status.Error(codes.Unavailable, "down"),
					status.Error(codes.Unavailable, "down"),
				)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					Retry: breaker.Config{MaxRetries: 1},
				})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
					To(MatchError(ContainSubstring("down")))
				Expect(server.Points("stand", ch.Name)).To(BeEmpty())
			})

		It("Should return an error that retrying cannot fix", func(ctx SpecContext) {
			secured := MustOpen(fake.Open(fake.Config{APIKey: "secret"}))
			securedConn := MustOpen(grpc.NewClient(
				secured.Address(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{Conn: securedConn})
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(1)}, nil)).
				To(MatchError(ContainSubstring("Sift rejected the API key")))
			Expect(rec.retryErrors()).To(BeEmpty())
		})

		It("Should return the context error when cancelled", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			server.Fail(
				status.Error(codes.Unavailable, "down"),
				status.Error(codes.Unavailable, "down"),
			)
			cancelCtx, cancel := context.WithCancel(ctx)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				OnRetry: func(context.Context, error) { cancel() },
			})
			write(ctx, idx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			Expect(e.Upload(cancelCtx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
				To(MatchError(context.Canceled))
		})

		It("Should stop sending and confirm what it sent when stopped",
			func(ctx SpecContext) {
				const count = 200_000
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				stamps := make([]telem.TimeStamp, count)
				values := make([]float64, count)
				for i := range count {
					stamps[i] = at(1) + telem.TimeStamp(i)
					values[i] = float64(i)
				}
				write(ctx, idx, stamps,
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeries(values)})
				e := open(ctx, channel.Keys{ch.Key()})
				done := make(chan error, 1)
				go func() {
					done <- e.Upload(
						ctx,
						telem.TimeRange{Start: at(0), End: at(2)},
						nil,
					)
				}()
				Eventually(server.Received).Should(BeNumerically(">", 1000))
				e.Stop()
				Eventually(done).Should(Receive(MatchError(context.Canceled)))
				points := server.Points("stand", ch.Name)
				Expect(len(points)).To(BeNumerically("<", count))
				Expect(rec.samples()).To(BeEquivalentTo(len(points)))
				Expect(rec.last().Positions).To(Equal(ingest.Positions{
					idx.Key(): stamps[len(points)-1] + 1,
				}))
			})

		It("Should send nothing after a stop", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			e := open(ctx, channel.Keys{ch.Key()})
			e.Stop()
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
				To(MatchError(context.Canceled))
			Expect(server.Received()).To(BeZero())
		})

		It("Should stop while it waits to retry", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			server.Fail(status.Error(codes.Unavailable, "down"))
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				Retry: breaker.Config{BaseInterval: time.Hour, MaxInterval: time.Hour},
			})
			done := make(chan error, 1)
			go func() {
				done <- e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)
			}()
			Eventually(rec.retryErrors).Should(HaveLen(1))
			e.Stop()
			Eventually(done).Should(Receive(MatchError(context.Canceled)))
		})
	})

	Describe("SetRun", func() {
		var (
			ch  channel.Channel
			run ingest.Run
		)

		BeforeEach(func(ctx SpecContext) {
			ch = createData(ctx, createIndex(ctx), telem.Float64T)
			run = ingest.Run{
				Key:       uuid.New().String(),
				Name:      "hotfire 1",
				TimeRange: telem.TimeRange{Start: at(1), End: at(5)},
				Tags:      []string{"hot"},
			}
		})

		It("Should create an ad hoc run of the asset", func(ctx SpecContext) {
			e := open(ctx, channel.Keys{ch.Key()})
			id := MustSucceed(e.SetRun(ctx, run))
			Expect(server.Runs()).To(HaveExactElements(SatisfyAll(
				HaveField("RunId", id),
				HaveField("Name", "hotfire 1"),
				HaveField("AssetIds", ConsistOf("asset-stand")),
				HaveField("Tags", ConsistOf("hot")),
				HaveField("StartTime.AsTime()", time.Unix(1, 0).UTC()),
				HaveField("StopTime.AsTime()", time.Unix(5, 0).UTC()),
			)))
		})

		It("Should make a run on the asset of a config that another engine created",
			func(ctx SpecContext) {
				MustSucceed(open(ctx, channel.Keys{ch.Key()}).SetRun(ctx, run))
				second := run
				second.Key = uuid.New().String()
				id := MustSucceed(open(ctx, channel.Keys{ch.Key()}).SetRun(ctx, second))
				Expect(server.IngestionConfigs()).To(HaveLen(1))
				Expect(server.Runs()).To(ContainElement(SatisfyAll(
					HaveField("RunId", id),
					HaveField("AssetIds", ConsistOf("asset-stand")),
				)))
			})

		It("Should update the run that already has the key", func(ctx SpecContext) {
			e := open(ctx, channel.Keys{ch.Key()})
			id := MustSucceed(e.SetRun(ctx, run))
			run.Name = "renamed"
			run.TimeRange.End = at(9)
			run.Tags = nil
			Expect(e.SetRun(ctx, run)).To(Equal(id))
			Expect(server.Runs()).To(HaveExactElements(SatisfyAll(
				HaveField("RunId", id),
				HaveField("Name", "renamed"),
				HaveField("StopTime.AsTime()", time.Unix(9, 0).UTC()),
				HaveField("Tags", BeEmpty()),
			)))
		})

		It("Should keep one run of a range for each asset", func(ctx SpecContext) {
			stand := open(ctx, channel.Keys{ch.Key()})
			bench := open(ctx, channel.Keys{ch.Key()}, ingest.Config{Asset: "bench"})
			standID := MustSucceed(stand.SetRun(ctx, run))
			benchID := MustSucceed(bench.SetRun(ctx, run))
			rng := uuid.MustParse(run.Key)
			Expect(server.Runs()).To(ConsistOf(
				SatisfyAll(
					HaveField("RunId", standID),
					HaveField("AssetIds", ConsistOf("asset-stand")),
					HaveField("ClientKey", HaveValue(Equal(
						xuuid.NewV5(rng, "stand").String(),
					))),
				),
				SatisfyAll(
					HaveField("RunId", benchID),
					HaveField("AssetIds", ConsistOf("asset-bench")),
					HaveField("ClientKey", HaveValue(Equal(
						xuuid.NewV5(rng, "bench").String(),
					))),
				),
			))
			run.Name = "renamed"
			Expect(stand.SetRun(ctx, run)).To(Equal(standID))
			Expect(server.Runs()).To(ConsistOf(
				SatisfyAll(HaveField("RunId", standID), HaveField("Name", "renamed")),
				SatisfyAll(HaveField("RunId", benchID), HaveField("Name", "hotfire 1")),
			))
			Expect(bench.SetRun(ctx, run)).To(Equal(benchID))
			Expect(server.Runs()).To(ConsistOf(
				SatisfyAll(HaveField("RunId", standID), HaveField("Name", "renamed")),
				SatisfyAll(HaveField("RunId", benchID), HaveField("Name", "renamed")),
			))
		})

		DescribeTable("Should name a run with no name by its key",
			func(ctx SpecContext, update bool) {
				e := open(ctx, channel.Keys{ch.Key()})
				if update {
					MustSucceed(e.SetRun(ctx, run))
				}
				run.Name = ""
				MustSucceed(e.SetRun(ctx, run))
				Expect(server.Runs()).To(HaveExactElements(HaveField("Name", run.Key)))
			},
			Entry("on create", false),
			Entry("on update", true),
		)

		DescribeTable("Should grow a span with no length to one nanosecond",
			func(ctx SpecContext, update bool) {
				e := open(ctx, channel.Keys{ch.Key()})
				if update {
					MustSucceed(e.SetRun(ctx, run))
				}
				run.TimeRange = telem.TimeRange{Start: at(2), End: at(2)}
				MustSucceed(e.SetRun(ctx, run))
				Expect(server.Runs()).To(HaveExactElements(SatisfyAll(
					HaveField("StartTime.AsTime()", time.Unix(2, 0).UTC()),
					HaveField("StopTime.AsTime()", time.Unix(2, 1).UTC()),
				)))
			},
			Entry("on create", false),
			Entry("on update", true),
		)

		It("Should reject a run key that is not a UUID", func(ctx SpecContext) {
			e := open(ctx, channel.Keys{ch.Key()})
			run.Key = "hotfire"
			Expect(e.SetRun(ctx, run)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(`run key "hotfire" is not a UUID`),
			))
			Expect(server.Runs()).To(BeEmpty())
		})

		It("Should leave a run that already matches", func(ctx SpecContext) {
			e := open(ctx, channel.Keys{ch.Key()})
			id := MustSucceed(e.SetRun(ctx, run))
			before := server.Runs()[0]
			Expect(e.SetRun(ctx, run)).To(Equal(id))
			Expect(server.Runs()[0]).To(BeIdenticalTo(before))
		})

		It(
			"Should update a run that another engine created first",
			func(ctx SpecContext) {
				e := open(
					ctx,
					channel.Keys{ch.Key()},
					ingest.Config{Conn: racingConn{conn}},
				)
				id := MustSucceed(e.SetRun(ctx, run))
				Expect(rec.runRetryErrors()).To(BeEmpty())
				Expect(server.Runs()).To(HaveExactElements(SatisfyAll(
					HaveField("RunId", id),
					HaveField("Name", "hotfire 1"),
				)))
			},
		)

		It(
			"Should retry when Sift reports a run that it does not list",
			func(ctx SpecContext) {
				server.FailRuns(status.Error(codes.AlreadyExists, "run exists"))
				e := open(ctx, channel.Keys{ch.Key()})
				id := MustSucceed(e.SetRun(ctx, run))
				Expect(rec.runRetryErrors()).To(HaveExactElements(
					MatchError("Sift reported a run that it does not list"),
				))
				Expect(server.Runs()).To(HaveExactElements(HaveField("RunId", id)))
			},
		)

		It("Should report a temporary failure to OnRunRetry", func(ctx SpecContext) {
			server.FailRuns(status.Error(codes.Unavailable, "sift is down"))
			e := open(ctx, channel.Keys{ch.Key()})
			MustSucceed(e.SetRun(ctx, run))
			Expect(rec.runRetryErrors()).To(HaveExactElements(
				MatchError(ContainSubstring("sift is down")),
			))
			Expect(rec.retryErrors()).To(BeEmpty())
			Expect(server.Runs()).To(HaveLen(1))
		})

		It("Should retry a temporary failure to update a run", func(ctx SpecContext) {
			e := open(ctx, channel.Keys{ch.Key()})
			id := MustSucceed(e.SetRun(ctx, run))
			server.FailRunUpdates(status.Error(codes.Unavailable, "sift is down"))
			run.Name = "renamed"
			Expect(e.SetRun(ctx, run)).To(Equal(id))
			Expect(rec.runRetryErrors()).To(HaveExactElements(
				MatchError(ContainSubstring("sift is down")),
			))
			Expect(server.Runs()).To(HaveExactElements(HaveField("Name", "renamed")))
		})

		It("Should look up a run again when it is gone at the update",
			func(ctx SpecContext) {
				e := open(ctx, channel.Keys{ch.Key()})
				id := MustSucceed(e.SetRun(ctx, run))
				server.FailRunUpdates(status.Error(codes.NotFound, "run not found"))
				run.Name = "renamed"
				Expect(e.SetRun(ctx, run)).To(Equal(id))
				Expect(rec.runRetryErrors()).To(BeEmpty())
				Expect(
					server.Runs(),
				).To(HaveExactElements(HaveField("Name", "renamed")))
			})

		It("Should retry when a run it looked up twice is gone at each update",
			func(ctx SpecContext) {
				e := open(ctx, channel.Keys{ch.Key()})
				id := MustSucceed(e.SetRun(ctx, run))
				server.FailRunUpdates(
					status.Error(codes.NotFound, "run not found"),
					status.Error(codes.NotFound, "run not found"),
				)
				run.Name = "renamed"
				Expect(e.SetRun(ctx, run)).To(Equal(id))
				Expect(rec.runRetryErrors()).To(HaveExactElements(
					MatchError("Sift could not find a run that it listed"),
				))
				Expect(
					server.Runs(),
				).To(HaveExactElements(HaveField("Name", "renamed")))
			})

		It("Should set a run while Upload runs", func(ctx SpecContext) {
			idx := createIndex(ctx)
			data := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(1), at(2)},
				map[channel.Key]telem.Series{data.Key(): telem.NewSeriesV(1.0, 2.0)})
			e := open(ctx, channel.Keys{data.Key()})
			done := make(chan error, 1)
			go func() {
				done <- e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)
			}()
			id := MustSucceed(e.SetRun(ctx, run))
			Eventually(done).Should(Receive(Succeed()))
			Expect(server.Points("stand", data.Name)).To(HaveLen(2))
			Expect(server.Runs()).To(HaveExactElements(HaveField("RunId", id)))
		})

		It("Should return the last error once it runs out of retries",
			func(ctx SpecContext) {
				server.FailRuns(
					status.Error(codes.Unavailable, "sift is down"),
					status.Error(codes.Unavailable, "sift is down"),
				)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					Retry: breaker.Config{MaxRetries: 1},
				})
				Expect(e.SetRun(ctx, run)).Error().
					To(MatchError(ContainSubstring("sift is down")))
				Expect(server.Runs()).To(BeEmpty())
			})

		Describe("A slow ingestion config", func() {
			var (
				release chan struct{}
				stalled *atomic.Int32
				e       *ingest.Engine
			)

			BeforeEach(func(ctx SpecContext) {
				release, stalled = make(chan struct{}), &atomic.Int32{}
				e = open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					Conn: stallConn{
						ClientConnInterface: conn,
						release:             release,
						stalled:             stalled,
					},
				})
			})

			// startUpload starts an upload that waits for the ingestion config.
			startUpload := func(ctx context.Context) <-chan error {
				GinkgoHelper()
				upload := make(chan error, 1)
				go func() {
					upload <- e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)
				}()
				Eventually(stalled.Load).Should(BeEquivalentTo(1))
				return upload
			}

			It("Should not hold a SetRun that is cancelled", func(ctx SpecContext) {
				upload := startUpload(ctx)
				sCtx, cancel := context.WithCancel(ctx)
				set := make(chan error, 1)
				go func() {
					_, err := e.SetRun(sCtx, run)
					set <- err
				}()
				Eventually(stalled.Load).Should(BeEquivalentTo(2))
				cancel()
				Eventually(set).Should(Receive(MatchError(context.Canceled)))
				close(release)
				Eventually(upload).Should(Receive(Succeed()))
			})

			It("Should make one ingestion config for two calls at once",
				func(ctx SpecContext) {
					upload := startUpload(ctx)
					set := make(chan error, 1)
					go func() {
						_, err := e.SetRun(ctx, run)
						set <- err
					}()
					Eventually(stalled.Load).Should(BeEquivalentTo(2))
					close(release)
					Eventually(upload).Should(Receive(Succeed()))
					Eventually(set).Should(Receive(Succeed()))
					Expect(server.IngestionConfigs()).To(HaveLen(1))
					Expect(server.Runs()).To(HaveExactElements(
						HaveField("AssetIds", ConsistOf("asset-stand")),
					))
				})
		})

		It("Should name no single cause when Sift cannot find a thing",
			func(ctx SpecContext) {
				server.FailRuns(status.Error(codes.NotFound, "run not found"))
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.SetRun(ctx, run)).Error().To(MatchError(
					"Sift could not find what the request names: rpc error: " +
						"code = NotFound desc = run not found",
				))
			})

		It("Should stop at a permanent failure", func(ctx SpecContext) {
			server.FailRuns(status.Error(codes.PermissionDenied, "no runs for you"))
			e := open(ctx, channel.Keys{ch.Key()})
			Expect(e.SetRun(ctx, run)).Error().
				To(MatchError(ContainSubstring("no permission")))
			Expect(rec.runRetryErrors()).To(BeEmpty())
		})
	})

	Describe("UpdateRun", func() {
		var (
			e   *ingest.Engine
			run ingest.Run
		)

		BeforeEach(func(ctx SpecContext) {
			ch := createData(ctx, createIndex(ctx), telem.Float64T)
			e = open(ctx, channel.Keys{ch.Key()})
			run = ingest.Run{
				Key:       uuid.New().String(),
				Name:      "hotfire 1",
				TimeRange: telem.TimeRange{Start: at(1), End: at(5)},
			}
		})

		It("Should create nothing when the asset has no run", func(ctx SpecContext) {
			Expect(e.UpdateRun(ctx, run)).To(BeFalse())
			Expect(server.Runs()).To(BeEmpty())
		})

		It("Should update the run that has the key", func(ctx SpecContext) {
			id := MustSucceed(e.SetRun(ctx, run))
			run.Tags = []string{"cold"}
			Expect(e.UpdateRun(ctx, run)).To(BeTrue())
			Expect(server.Runs()).To(HaveExactElements(SatisfyAll(
				HaveField("RunId", id),
				HaveField("Tags", ConsistOf("cold")),
			)))
		})

		It("Should reject a run key that is not a UUID", func(ctx SpecContext) {
			run.Key = "hotfire"
			Expect(e.UpdateRun(ctx, run)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(`run key "hotfire" is not a UUID`),
			))
		})

		It("Should retry a temporary failure", func(ctx SpecContext) {
			id := MustSucceed(e.SetRun(ctx, run))
			server.FailRunUpdates(status.Error(codes.Unavailable, "sift is down"))
			run.Tags = []string{"cold"}
			Expect(e.UpdateRun(ctx, run)).To(BeTrue())
			Expect(rec.runRetryErrors()).To(HaveExactElements(
				MatchError(ContainSubstring("sift is down")),
			))
			Expect(server.Runs()).To(HaveExactElements(SatisfyAll(
				HaveField("RunId", id),
				HaveField("Tags", ConsistOf("cold")),
			)))
		})
	})

	Describe("Stream", func() {
		stream := func(
			ctx context.Context,
			e *ingest.Engine,
			from ingest.Positions,
		) (stop func() error) {
			GinkgoHelper()
			done := make(chan error, 1)
			go func() { done <- e.Stream(ctx, from, nil) }()
			return func() error {
				e.Stop()
				var err error
				Eventually(done).Should(Receive(&err))
				return err
			}
		}

		It("Should send stored samples after the positions, then live samples",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				write(ctx, idx, []telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0, 2.0)})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(2)})
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Name)
				}).Should(Equal([]fake.Point{point(at(2), 2.0)}))
				write(ctx, idx, []telem.TimeStamp{at(3)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0)})
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Name)
				}).Should(Equal([]fake.Point{
					point(at(2), 2.0),
					point(at(3), 3.0),
				}))
				Expect(stop()).To(Succeed())
				Expect(rec.last().Positions).To(Equal(ingest.Positions{
					idx.Key(): at(3) + 1,
				}))
			})

		It("Should start an index without a position at the current time",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				write(ctx, idx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, nil)
				// Stream reads the current time on its own goroutine, so write later.
				later := telem.Now() + telem.SecondTS
				write(ctx, idx, []telem.TimeStamp{later},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(2.0)})
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Name)
				}).Should(Equal([]fake.Point{point(later, 2.0)}))
				Expect(stop()).To(Succeed())
			})

		It("Should report the latest live position, though an index gets no samples",
			func(ctx SpecContext) {
				idleIdx := createIndex(ctx)
				idle := createData(ctx, idleIdx, telem.Float64T)
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{idle.Key(), ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{
					idleIdx.Key(): at(0),
					idx.Key():     at(0),
				})
				// A sample written before the live stream opens arrives in a catch-up,
				// where the idle index holds the position back, so write until one
				// arrives live.
				i := 0
				Eventually(func() telem.TimeStamp {
					i++
					write(ctx, idx, []telem.TimeStamp{at(i)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
					return rec.last().Through
				}).Should(BeNumerically(">", at(0)))
				Expect(stop()).To(Succeed())
				last := rec.last()
				Expect(last.Through).To(BeNumerically(">=", last.Positions[idx.Key()]))
				Expect(last.Positions[idleIdx.Key()]).To(Equal(at(0)))
			})

		It("Should report the time it caught up to while it gets no samples",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				start := telem.Now()
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				Eventually(func() telem.TimeStamp { return rec.last().Through }).
					Should(BeNumerically(">", start))
				Expect(stop()).To(Succeed())
				Expect(
					rec.last().Positions,
				).To(Equal(ingest.Positions{idx.Key(): at(0)}))
				Expect(rec.samples()).To(BeZero())
			})

		It("Should send samples that a writer streamed before the live stream opened "+
			"and stored after the catch-up", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:             channel.Keys{idx.Key(), ch.Key()},
				Start:            at(1),
				ControlSubject:   testSubject,
				EnableAutoCommit: new(false),
			}))
			Expect(MustSucceed(w.Write(frame.NewMulti(
				channel.Keys{idx.Key(), ch.Key()},
				[]telem.Series{telem.NewSeriesV(at(1)), telem.NewSeriesV(1.0)},
			)))).To(BeTrue())
			start := telem.Now()
			stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
			Eventually(func() telem.TimeStamp { return rec.last().Through }).
				Should(BeNumerically(">", start))
			Expect(MustSucceed(w.Write(frame.NewMulti(
				channel.Keys{idx.Key(), ch.Key()},
				[]telem.Series{telem.NewSeriesV(at(2)), telem.NewSeriesV(2.0)},
			)))).To(BeTrue())
			written := telem.Now()
			Eventually(func() telem.TimeStamp { return rec.last().Through }).
				Should(BeNumerically(">", written))
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Name)
			}).Should(Equal([]fake.Point{point(at(1), 1.0), point(at(2), 2.0)}))
			Expect(stop()).To(Succeed())
		})

		It("Should send the live samples of a stream-only writer that started before "+
			"the live stream opened", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			keys := channel.Keys{idx.Key(), ch.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          at(1),
				Mode:           framer.WriterModeStreamOnly,
				ControlSubject: testSubject,
			}))
			Expect(MustSucceed(w.Write(frame.NewMulti(
				keys,
				[]telem.Series{telem.NewSeriesV(at(1)), telem.NewSeriesV(1.0)},
			)))).To(BeTrue())
			start := telem.Now()
			stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
			Eventually(func() telem.TimeStamp { return rec.last().Through }).
				Should(BeNumerically(">", start))
			Expect(MustSucceed(w.Write(frame.NewMulti(
				keys,
				[]telem.Series{telem.NewSeriesV(at(2)), telem.NewSeriesV(2.0)},
			)))).To(BeTrue())
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Name)
			}).Should(Equal([]fake.Point{point(at(2), 2.0)}))
			Expect(w.Close()).To(Succeed())
			Expect(stop()).To(Succeed())
		})

		It("Should close its live stream when the context ends", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			before := gleak.Goroutines()
			sCtx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- e.Stream(sCtx, ingest.Positions{idx.Key(): at(0)}, nil) }()
			write(ctx, idx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Name)
			}).Should(Equal([]fake.Point{point(at(1), 1.0)}))
			cancel()
			Eventually(done).Should(Receive(MatchError(context.Canceled)))
			// The connection to Sift stays open until the spec ends.
			Eventually(gleak.Goroutines).ShouldNot(gleak.HaveLeaked(
				before,
				gleak.IgnoringCreator("google.golang.org/grpc/internal/transport..."),
				gleak.IgnoringCreator("google.golang.org/grpc.(*Server).handleRawConn"),
			))
		})

		It("Should return an error when it cannot open its live stream",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				Expect(e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil)).
					To(MatchError(query.ErrNotFound))
				Expect(server.Streams()).To(BeZero())
			})

		It("Should return nil when stopped while its live stream fails to open",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				e.Stop()
				Expect(e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil)).
					To(Succeed())
				Expect(server.Streams()).To(BeZero())
			})

		It("Should return nil when stopped while its live stream opens",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				e.Stop()
				Expect(e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil)).
					To(Succeed())
				Expect(server.Streams()).To(BeZero())
			})

		It("Should not open its live stream when the context has ended",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				sCtx, cancel := context.WithCancel(ctx)
				cancel()
				Expect(e.Stream(sCtx, ingest.Positions{idx.Key(): at(0)}, nil)).
					To(MatchError(context.Canceled))
				Expect(server.Streams()).To(BeZero())
			})

		It("Should confirm what it sent when stopped", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()})
			stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
			write(ctx, idx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			Eventually(server.Received).Should(Equal(1))
			Expect(server.Points("stand", ch.Name)).To(BeEmpty())
			Expect(stop()).To(Succeed())
			Expect(server.Points("stand", ch.Name)).To(Equal([]fake.Point{
				point(at(1), 1.0),
			}))
			Expect(rec.last().Positions).To(Equal(ingest.Positions{
				idx.Key(): at(1) + 1,
			}))
		})

		It("Should not report what Sift did not confirm when stopped during a confirm",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: telem.Millisecond,
				})
				server.Pause()
				server.Fail(status.Error(codes.Unavailable, "down"))
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil) }()
				write(ctx, idx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				Eventually(server.Streams).Should(Equal(1))
				// Gives the engine time to start waiting for the confirm.
				Consistently(done, 50*time.Millisecond).ShouldNot(Receive())
				e.Stop()
				server.Resume()
				Eventually(done).Should(Receive())
				// An idle tick may report the start, but never the unconfirmed sample.
				Expect(rec.last().Positions[idx.Key()]).To(Equal(at(0)))
				Expect(server.Points("stand", ch.Name)).To(BeEmpty())
			})

		It("Should stop within the confirm timeout when Sift stops reading",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				write(ctx, idx, stamps, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeries(make([]float64, count)),
				})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					ConfirmTimeout: 100 * telem.Millisecond,
				})
				server.Pause()
				DeferCleanup(server.Resume)
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil) }()
				Eventually(server.Streams).Should(Equal(1))
				Consistently(done, 200*time.Millisecond).ShouldNot(Receive())
				e.Stop()
				// The stop returns nil when a blocked send fails first, and the error
				// of the final confirm otherwise.
				Eventually(done).WithTimeout(2 * time.Second).Should(Receive(Or(
					BeNil(),
					WithTransform(status.Code, BeElementOf(
						codes.Canceled,
						codes.DeadlineExceeded,
					)),
				)))
				Expect(rec.last().Positions[idx.Key()]).To(Equal(at(0)))
			})

		It("Should stop within the stop timeout when Sift stops reading",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				write(ctx, idx, stamps, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeries(make([]float64, count)),
				})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					StopTimeout: 100 * telem.Millisecond,
				})
				server.Pause()
				DeferCleanup(server.Resume)
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil) }()
				Eventually(server.Streams).Should(Equal(1))
				Consistently(done, 200*time.Millisecond).ShouldNot(Receive())
				e.Stop()
				// The stop returns nil when a blocked send fails first, and the error
				// of the final confirm otherwise.
				Eventually(done).WithTimeout(2 * time.Second).Should(Receive(Or(
					BeNil(),
					WithTransform(status.Code, BeElementOf(
						codes.Canceled,
						codes.DeadlineExceeded,
					)),
				)))
			})

		It("Should end at once when ctx ends, whatever the stop timeout",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				write(ctx, idx, stamps, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeries(make([]float64, count)),
				})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					StopTimeout: telem.Minute,
				})
				server.Pause()
				DeferCleanup(server.Resume)
				runCtx, cancel := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() {
					done <- e.Stream(runCtx, ingest.Positions{idx.Key(): at(0)}, nil)
				}()
				Eventually(server.Streams).Should(Equal(1))
				cancel()
				Eventually(done).WithTimeout(2 * time.Second).Should(Receive(
					MatchError(context.Canceled),
				))
				Expect(rec.last().Positions[idx.Key()]).To(BeNumerically("<=", at(0)))
			})

		It("Should read from storage when it falls behind the live samples",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				server.Pause()
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				const count = 1500
				for i := range count {
					write(ctx, idx, []telem.TimeStamp{at(i + 1)},
						map[channel.Key]telem.Series{
							ch.Key(): telem.NewSeriesV(float64(i)),
						})
				}
				server.Resume()
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Name)
				}).WithTimeout(10 * time.Second).Should(HaveLen(count))
				Expect(stop()).To(Succeed())
			})

		Describe("Samples missing from the live stream", func() {
			// live waits until the engine sends live samples, which it reports as a
			// position at the current time while no samples arrive.
			live := func() {
				GinkgoHelper()
				start := telem.Now()
				Eventually(func() telem.TimeStamp {
					return rec.last().Through
				}).Should(BeNumerically(">", start))
			}

			openWriter := func(
				ctx context.Context,
				keys channel.Keys,
				cfg framer.WriterConfig,
			) func(...telem.Series) {
				GinkgoHelper()
				cfg.Keys = keys
				cfg.EnableAutoCommit = new(true)
				w := MustSucceed(framerSvc.OpenWriter(ctx, cfg))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				return func(series ...telem.Series) {
					GinkgoHelper()
					Expect(MustSucceed(w.Write(frame.NewMulti(keys, series)))).
						To(BeTrue())
				}
			}

			It("Should send a stored frame that the live stream did not carry",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					write(ctx, idx, []telem.TimeStamp{at(1)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
					Eventually(func() []fake.Point {
						return server.Points("stand", ch.Name)
					}).Should(HaveLen(1))
					keys := channel.Keys{idx.Key(), ch.Key()}
					stored := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           keys,
						Start:          at(2),
						Mode:           framer.WriterModePersistOnly,
						ControlSubject: testSubject,
					}))
					Expect(MustSucceed(stored.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeries([]telem.TimeStamp{at(2)}),
						telem.NewSeriesV(2.0),
					})))).To(BeTrue())
					Expect(stored.Close()).To(Succeed())
					write(ctx, idx, []telem.TimeStamp{at(3)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0)})
					Eventually(func() []fake.Point {
						return server.Points("stand", ch.Name)
					}).Should(Equal([]fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
						point(at(3), 3.0),
					}))
					Expect(stop()).To(Succeed())
					Expect(server.Invalid()).To(BeEmpty())
				})

			DescribeTable(
				"Should send samples stored behind the last sample sent, once "+
					"each, within two checkpoints",
				func(
					ctx SpecContext,
					mode framer.WriterMode,
					liveOpen bool,
				) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					keys := channel.Keys{idx.Key(), ch.Key()}
					e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					sent := func() []fake.Point { return server.Points("stand", ch.Name) }
					if liveOpen {
						openWriter(ctx, keys, framer.WriterConfig{
							Start:          at(100),
							ControlSubject: testSubject,
						})(
							telem.NewSeries([]telem.TimeStamp{at(100)}),
							telem.NewSeriesV(100.0),
						)
					} else {
						write(
							ctx,
							idx,
							[]telem.TimeStamp{at(100)},
							map[channel.Key]telem.Series{
								ch.Key(): telem.NewSeriesV(100.0),
							},
						)
					}
					Eventually(func() telem.TimeStamp {
						return rec.last().Positions[idx.Key()]
					}).Should(Equal(at(100) + 1))
					Expect(sent()).To(Equal([]fake.Point{point(at(100), 100.0)}))

					var (
						stamps []telem.TimeStamp
						values []float64
						want   []fake.Point
					)
					for s := 50; s <= 60; s++ {
						stamps = append(stamps, at(s))
						values = append(values, float64(s))
						want = append(want, point(at(s), float64(s)))
					}
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:             keys,
						Start:            at(50),
						Mode:             mode,
						ControlSubject:   testSubject,
						EnableAutoCommit: new(false),
					}))
					Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeries(stamps),
						telem.NewSeries(values),
					})))).To(BeTrue())
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(BeTrue())
					committed := rec.count()
					Expect(w.Close()).To(Succeed())

					// Storage holds every value, so only Sift can miss one.
					it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
						Keys:   channel.Keys{ch.Key()},
						Bounds: telem.TimeRangeMax,
					}))
					var stored []float64
					next := it.SeekFirst() && it.Next(framer.IteratorAutoSpan)
					for next {
						for _, s := range it.Value().Get(ch.Key()).Series {
							stored = append(stored, s.Unmarshal[float64]()...)
						}
						next = it.Next(framer.IteratorAutoSpan)
					}
					Expect(it.Close()).To(Succeed())
					Expect(stored).To(Equal(append(values, 100)))

					// The checkpoint in progress at the commit can miss it.
					Eventually(rec.count).Should(BeNumerically(">=", committed+2))
					early := sent()
					// Many checkpoints later, a value that Sift lacks is missing, not
					// late.
					Eventually(rec.count).WithTimeout(10 * time.Second).
						Should(BeNumerically(">=", committed+50))
					want = append(want, point(at(100), 100.0))
					Expect(sent()).To(ConsistOf(want))
					Expect(early).To(ConsistOf(want))
					Expect(stop()).To(Succeed())
					Expect(server.Invalid()).To(BeEmpty())
				},
				Entry("by a persist only writer behind an open live writer",
					framer.WriterModePersistOnly, true),
				Entry("by a writer that also streams them",
					framer.WriterModePersistStream, false),
			)

			It("Should send the values of a channel written without its index",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					other := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					openWriter(
						ctx,
						channel.Keys{idx.Key(), other.Key()},
						framer.WriterConfig{Start: at(1), ControlSubject: testSubject},
					)(
						telem.NewSeries([]telem.TimeStamp{at(1), at(2)}),
						telem.NewSeriesV(10.0, 20.0),
					)
					Eventually(func() []fake.Point {
						return server.Points("stand", other.Name)
					}).Should(HaveLen(2))
					openWriter(
						ctx,
						channel.Keys{ch.Key()},
						framer.WriterConfig{Start: at(1), ControlSubject: testSubject},
					)(telem.NewSeriesV(1.0, 2.0))
					Eventually(func() []fake.Point {
						return server.Points("stand", ch.Name)
					}).Should(Equal([]fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
					}))
					Expect(stop()).To(Succeed())
					Expect(server.Points("stand", other.Name)).To(HaveLen(2))
					Expect(server.Invalid()).To(BeEmpty())
				})

			It("Should send the values of a channel that go past the stamps of an "+
				"open writer of its index", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				keys := channel.Keys{idx.Key(), other.Key()}
				clock := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           keys,
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(clock.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries([]telem.TimeStamp{at(1), at(2)}),
					telem.NewSeriesV(10.0, 20.0),
				})))).To(BeTrue())
				Eventually(func() []fake.Point {
					return server.Points("stand", other.Name)
				}).Should(HaveLen(2))
				// The frame of ch carries the stamps of its first two values, which the
				// engine sent past, and no stamp of its third value.
				values := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(values.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				)))).To(BeTrue())
				Expect(MustSucceed(clock.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries([]telem.TimeStamp{at(3)}),
					telem.NewSeriesV(30.0),
				})))).To(BeTrue())
				// A writer commits only the values whose stamps storage holds, so the
				// stamp of the third value must be stored first.
				Expect(clock.Close()).To(Succeed())
				Expect(values.Close()).To(Succeed())
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Name)
				}).Should(Equal([]fake.Point{
					point(at(1), 1.0),
					point(at(2), 2.0),
					point(at(3), 3.0),
				}))
				Expect(stop()).To(Succeed())
				Expect(server.Points("stand", other.Name)).To(HaveLen(3))
				Expect(server.Invalid()).To(BeEmpty())
			})

			It("Should stop holding a channel whose values arrived before their stamps",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					other := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					values := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						Start:          at(1),
						ControlSubject: testSubject,
					}))
					writeValues := func(series telem.Series) {
						GinkgoHelper()
						Expect(
							MustSucceed(values.Write(frame.NewUnary(ch.Key(), series))),
						).
							To(BeTrue())
						MustSucceed2(values.Commit())
					}
					// Storage holds no stamp yet, so these values stream in the leading
					// domain.
					writeValues(telem.NewSeriesV(1.0, 2.0))
					write(
						ctx,
						idx,
						[]telem.TimeStamp{at(1), at(2), at(3), at(4)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(10.0, 20.0, 30.0, 40.0),
						},
					)
					writeValues(telem.NewSeriesV(3.0, 4.0))
					Expect(values.Close()).To(Succeed())
					want := []fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
						point(at(3), 3.0),
						point(at(4), 4.0),
					}
					Eventually(func() []fake.Point {
						return server.Points("stand", ch.Name)
					}).Should(Equal(want))
					Eventually(func() ingest.ChannelPositions {
						return rec.last().Behind
					}).ShouldNot(HaveKey(ch.Key()))
					Expect(stop()).To(Succeed())
					Expect(server.Points("stand", ch.Name)).To(Equal(want))
					Expect(server.Invalid()).To(BeEmpty())
				})

			It("Should send each value written before its stamps once, at its "+
				"stamp, once storage holds the stamp", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				chPoints := func() []fake.Point { return server.Points("stand", ch.Name) }
				values := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(values.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				)))).To(BeTrue())
				Consistently(chPoints, 200*time.Millisecond, 10*time.Millisecond).
					Should(BeEmpty())
				stamps := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{idx.Key()},
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(stamps.Write(frame.NewUnary(
					idx.Key(),
					telem.NewSeries([]telem.TimeStamp{at(1), at(2), at(3)}),
				)))).To(BeTrue())
				_, authorized := MustSucceed2(stamps.Commit())
				Expect(authorized).To(BeTrue())
				_, authorized = MustSucceed2(values.Commit())
				Expect(authorized).To(BeTrue())
				Expect(values.Close()).To(Succeed())
				Expect(stamps.Close()).To(Succeed())
				want := []fake.Point{
					point(at(1), 1.0),
					point(at(2), 2.0),
					point(at(3), 3.0),
				}
				Eventually(chPoints).Should(Equal(want))
				Expect(stop()).To(Succeed())
				Expect(chPoints()).To(Equal(want))
				// Points keeps one value per time, so the count shows each value went
				// once.
				Expect(rec.samples()).To(BeEquivalentTo(len(want)))
				Expect(server.Invalid()).To(BeEmpty())
			})

			It("Should stop holding a channel whose values a writer dropped before "+
				"their stamps at its next value", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				values := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(values.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				)))).To(BeTrue())
				behind := func() ingest.ChannelPositions { return rec.last().Behind }
				Eventually(behind).Should(HaveKey(ch.Key()))
				Expect(values.Close()).To(SatisfyAll(
					MatchError(cesium.ErrSamplesDropped),
					MatchError(ContainSubstring("count 3")),
				))
				write(ctx, idx, []telem.TimeStamp{at(1), at(2), at(3)},
					map[channel.Key]telem.Series{
						other.Key(): telem.NewSeriesV(10.0, 20.0, 30.0),
					})
				write(ctx, idx, []telem.TimeStamp{at(4)}, map[channel.Key]telem.Series{
					ch.Key():    telem.NewSeriesV(4.0),
					other.Key(): telem.NewSeriesV(40.0),
				})
				want := []fake.Point{point(at(4), 4.0)}
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Name)
				}).Should(Equal(want))
				Eventually(behind).ShouldNot(HaveKey(ch.Key()))
				Expect(stop()).To(Succeed())
				Expect(server.Points("stand", ch.Name)).To(Equal(want))
				Expect(server.Invalid()).To(BeEmpty())
			})

			It("Should send none of the values that a writer drops when it closes "+
				"before their stamps", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				values := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(values.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				)))).To(BeTrue())
				Expect(values.Close()).To(SatisfyAll(
					MatchError(cesium.ErrSamplesDropped),
					MatchError(ContainSubstring("count 3")),
				))
				// The stamps of the dropped values come after the close.
				write(ctx, idx, []telem.TimeStamp{at(1), at(2), at(3)},
					map[channel.Key]telem.Series{
						other.Key(): telem.NewSeriesV(10.0, 20.0, 30.0),
					})
				otherPoints := func() []fake.Point {
					return server.Points("stand", other.Name)
				}
				Eventually(otherPoints).Should(HaveLen(3))
				Expect(stop()).To(Succeed())
				Expect(server.Points("stand", ch.Name)).To(BeEmpty())
				Expect(rec.samples()).To(BeEquivalentTo(3))
				Expect(server.Invalid()).To(BeEmpty())
			})

			DescribeTable(
				"Should send the values of a channel that its writer commits "+
					"late",
				func(
					ctx SpecContext,
					writes int,
					interval telem.TimeSpan,
					stretch time.Duration,
				) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					other := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
						CheckpointInterval: interval,
					})
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					for i := range writes {
						write(ctx, idx, []telem.TimeStamp{at(2*i + 1), at(2*i + 2)},
							map[channel.Key]telem.Series{
								other.Key(): telem.NewSeriesV(10.0, 20.0),
							})
					}
					Eventually(func() []fake.Point {
						return server.Points("stand", other.Name)
					}).Should(HaveLen(2 * writes))
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:             channel.Keys{ch.Key()},
						Start:            at(1),
						ControlSubject:   testSubject,
						EnableAutoCommit: new(false),
					}))
					Expect(MustSucceed(w.Write(frame.NewUnary(
						ch.Key(),
						telem.NewSeriesV(1.0, 2.0),
					)))).To(BeTrue())
					behind := func() ingest.ChannelPositions { return rec.last().Behind }
					Eventually(behind).Should(HaveKey(ch.Key()))
					Consistently(behind, stretch, interval.Duration()).
						Should(HaveKey(ch.Key()))
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					Eventually(func() []fake.Point {
						return server.Points("stand", ch.Name)
					}).Should(Equal([]fake.Point{point(at(1), 1.0), point(at(2), 2.0)}))
					Eventually(behind).ShouldNot(HaveKey(ch.Key()))
					Expect(stop()).To(Succeed())
					Expect(server.Invalid()).To(BeEmpty())
				},
				Entry(
					"after a checkpoint",
					1,
					10*telem.Millisecond,
					100*time.Millisecond,
				),
				Entry("after a long stretch of checkpoints", 1, telem.Millisecond,
					time.Second),
				Entry("when the values lag their index by several writes", 3,
					10*telem.Millisecond, 100*time.Millisecond),
			)

			It("Should send every stored value of a channel that a writer takes from "+
				"a writer that has not committed", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				write(ctx, idx, []telem.TimeStamp{at(1), at(2), at(3), at(4)},
					map[channel.Key]telem.Series{
						other.Key(): telem.NewSeriesV(10.0, 20.0, 30.0, 40.0),
					})
				Eventually(func() []fake.Point {
					return server.Points("stand", other.Name)
				}).Should(HaveLen(4))
				a := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{ch.Key()},
					Start:            at(1),
					ControlSubject:   control.Subject{Name: "a"},
					Authorities:      []control.Authority{100},
					EnableAutoCommit: new(false),
				}))
				Expect(MustSucceed(a.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(1.0, 2.0),
				)))).To(BeTrue())
				behind := func() ingest.ChannelPositions { return rec.last().Behind }
				Eventually(behind).Should(HaveKey(ch.Key()))
				b := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(3),
					ControlSubject: control.Subject{Name: "b"},
				}))
				Expect(MustSucceed(b.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(3.0, 4.0),
				)))).To(BeTrue())
				Expect(b.Close()).To(Succeed())
				_, authorized := MustSucceed2(a.Commit())
				Expect(authorized).To(BeTrue())
				Expect(a.Close()).To(Succeed())
				it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
					Keys:   channel.Keys{ch.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				var stored []float64
				for it.SeekFirst(); it.Next(framer.IteratorAutoSpan); {
					for _, s := range it.Value().Get(ch.Key()).Series {
						stored = append(stored, s.Unmarshal[float64]()...)
					}
				}
				Expect(it.Error()).To(Succeed())
				Expect(it.Close()).To(Succeed())
				Eventually(behind).ShouldNot(HaveKey(ch.Key()))
				Expect(stop()).To(Succeed())
				points := server.Points("stand", ch.Name)
				sent := make([]float64, len(points))
				for i, p := range points {
					v, ok := p.Value.(float64)
					Expect(ok).To(BeTrue())
					sent[i] = v
				}
				Expect(stored).To(Equal([]float64{1, 2, 3, 4}))
				Expect(sent).To(Equal(stored))
			})

			It("Should send the values that a writer commits after the stream falls "+
				"behind", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				tick := func(i int) {
					GinkgoHelper()
					write(ctx, idx, []telem.TimeStamp{at(i)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(float64(i)),
						})
				}
				tick(1)
				tick(2)
				Eventually(func() []fake.Point {
					return server.Points("stand", other.Name)
				}).Should(HaveLen(2))
				server.Pause()
				// More frames than the live buffer holds, so the stream falls behind.
				for i := 3; i <= 3000; i++ {
					tick(i)
				}
				values := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{ch.Key()},
					Start:            at(1),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(false),
				}))
				Expect(MustSucceed(values.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(1.0, 2.0),
				)))).To(BeTrue())
				_, authorized := MustSucceed2(values.Commit())
				Expect(authorized).To(BeTrue())
				Expect(MustSucceed(values.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(3.0, 4.0),
				)))).To(BeTrue())
				server.Resume()
				chPoints := func() []fake.Point { return server.Points("stand", ch.Name) }
				Eventually(chPoints).WithTimeout(5 * time.Second).Should(HaveLen(2))
				behind := func() ingest.ChannelPositions { return rec.last().Behind }
				Consistently(behind, 100*time.Millisecond, 10*time.Millisecond).
					Should(HaveKey(ch.Key()))
				_, authorized = MustSucceed2(values.Commit())
				Expect(authorized).To(BeTrue())
				Expect(values.Close()).To(Succeed())
				Eventually(chPoints).WithTimeout(5 * time.Second).Should(Equal(
					[]fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
						point(at(3), 3.0),
						point(at(4), 4.0),
					},
				))
				Eventually(behind).ShouldNot(HaveKey(ch.Key()))
				Expect(stop()).To(Succeed())
				Expect(server.Invalid()).To(BeEmpty())
			})

			It("Should retry when it cannot read whether storage holds the values of "+
				"a held channel", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				keys := channel.Keys{idx.Key(), other.Key()}
				clock := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           keys,
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(clock.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries([]telem.TimeStamp{at(1), at(2)}),
					telem.NewSeriesV(10.0, 20.0),
				})))).To(BeTrue())
				Eventually(func() []fake.Point {
					return server.Points("stand", other.Name)
				}).Should(HaveLen(2))
				// The writer of the index commits none of its stamps, so storage holds
				// none of these values, and the third value has no stamp.
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(1),
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(w.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				)))).To(BeTrue())
				behind := func() ingest.ChannelPositions { return rec.last().Behind }
				Eventually(behind).Should(HaveKey(ch.Key()))
				// The close drops the one value past the stamps of the writer of the
				// index.
				Expect(w.Close()).To(SatisfyAll(
					MatchError(cesium.ErrSamplesDropped),
					MatchError(ContainSubstring("count 1")),
				))
				Expect(rec.retryErrors()).To(BeEmpty())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				Eventually(rec.retryErrors).Should(ContainElement(
					MatchError(query.ErrNotFound),
				))
				Expect(behind()).To(HaveKey(ch.Key()))
				Expect(stop()).To(Succeed())
				Expect(clock.Close()).To(Succeed())
			})

			It("Should resend the values of a channel written without its index",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					other := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
						Retry: breaker.Config{
							BaseInterval: 300 * time.Millisecond,
						},
					})
					points := func(name string) func() []fake.Point {
						return func() []fake.Point { return server.Points("stand", name) }
					}
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					write(
						ctx,
						idx,
						[]telem.TimeStamp{at(1), at(2)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(1.0, 2.0),
						},
					)
					Eventually(points(other.Name)).Should(HaveLen(2))
					server.Fail(status.Error(codes.Unavailable, "sift is down"))
					keys := channel.Keys{ch.Key()}
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           keys,
						Start:          at(1),
						ControlSubject: testSubject,
					}))
					Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV(1.0, 2.0),
					})))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					Eventually(rec.retryErrors).Should(HaveLen(1))
					// The next attempt catches up past this value of the channel.
					write(ctx, idx, []telem.TimeStamp{at(3)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0)})
					want := []fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
						point(at(3), 3.0),
					}
					Eventually(points(ch.Name)).Should(Equal(want))
					Expect(stop()).To(Succeed())
					Expect(server.Points("stand", ch.Name)).To(Equal(want))
					Expect(server.Points("stand", other.Name)).To(HaveLen(2))
					Expect(server.Invalid()).To(BeEmpty())
				})

			It("Should send the values of a marked channel before a later value of it",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					other := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
						CheckpointInterval: 300 * telem.Millisecond,
					})
					points := func(name string) func() []fake.Point {
						return func() []fake.Point { return server.Points("stand", name) }
					}
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					write(
						ctx,
						idx,
						[]telem.TimeStamp{at(1), at(2)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(1.0, 2.0),
						},
					)
					Eventually(points(other.Name)).Should(HaveLen(2))
					keys := channel.Keys{ch.Key()}
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           keys,
						Start:          at(1),
						ControlSubject: testSubject,
					}))
					Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV(1.0, 2.0),
					})))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					write(ctx, idx, []telem.TimeStamp{at(3)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0)})
					want := []fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
						point(at(3), 3.0),
					}
					Eventually(points(ch.Name)).Should(Equal(want))
					Expect(stop()).To(Succeed())
					Expect(server.Points("stand", ch.Name)).To(Equal(want))
					Expect(server.Invalid()).To(BeEmpty())
				})

			It(
				"Should resend the values of a channel written without its index after a restart",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					other := createData(ctx, idx, telem.Float64T)
					keys := channel.Keys{ch.Key(), other.Key()}
					cfg := ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
						Retry: breaker.Config{
							BaseInterval: 10 * time.Second,
						},
					}
					points := func(name string) func() []fake.Point {
						return func() []fake.Point { return server.Points("stand", name) }
					}
					stop := stream(
						ctx,
						open(ctx, keys, cfg),
						ingest.Positions{idx.Key(): at(0)},
					)
					live()
					write(
						ctx,
						idx,
						[]telem.TimeStamp{at(1), at(2)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(1.0, 2.0),
						},
					)
					Eventually(points(other.Name)).Should(HaveLen(2))
					Expect(rec.last().Behind).To(BeEmpty())
					server.Fail(status.Error(codes.Unavailable, "sift is down"))
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						Start:          at(1),
						ControlSubject: testSubject,
					}))
					Expect(MustSucceed(w.Write(frame.NewMulti(
						channel.Keys{ch.Key()},
						[]telem.Series{telem.NewSeriesV(1.0, 2.0)},
					)))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					Eventually(rec.retryErrors).Should(HaveLen(1))
					Expect(stop()).To(Succeed())
					cp := rec.last()
					Expect(
						cp.Behind,
					).To(Equal(ingest.ChannelPositions{ch.Key(): at(0)}))
					e := open(ctx, keys, cfg)
					done := make(chan error, 1)
					go func() { done <- e.Stream(ctx, cp.Positions, cp.Behind) }()
					want := []fake.Point{point(at(1), 1.0), point(at(2), 2.0)}
					Eventually(points(ch.Name)).Should(Equal(want))
					Eventually(func() ingest.ChannelPositions {
						return rec.last().Behind
					}).Should(BeEmpty())
					e.Stop()
					Eventually(done).Should(Receive(Succeed()))
					Expect(server.Points("stand", ch.Name)).To(Equal(want))
					Expect(server.Points("stand", other.Name)).To(HaveLen(2))
				},
			)

			Describe("Marks that an attempt did not report", func() {
				var (
					idx, ch, other channel.Channel
					cfg            ingest.Config
				)
				BeforeEach(func(ctx SpecContext) {
					idx = createIndex(ctx)
					ch = createData(ctx, idx, telem.Float64T)
					other = createData(ctx, idx, telem.Float64T)
					cfg = ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
						Retry: breaker.Config{
							BaseInterval: 10 * time.Second,
						},
					}
				})

				// sendOther returns once the engine reports that Sift confirmed other.
				// The engine then has no open stream that closing Sift could fail.
				sendOther := func(ctx context.Context) {
					GinkgoHelper()
					live()
					write(ctx, idx, []telem.TimeStamp{at(1), at(2)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(1.0, 2.0),
						})
					Eventually(rec.samples).Should(BeEquivalentTo(2))
				}

				It("Should report a mark that OnCheckpoint failed to report",
					func(ctx SpecContext) {
						failed := false
						cfg.OnCheckpoint = func(
							ctx context.Context,
							cp ingest.Checkpoint,
						) error {
							if len(cp.Behind) > 0 && !failed {
								failed = true
								return errors.New("the store is down")
							}
							return rec.onCheckpoint(ctx, cp)
						}
						e := open(ctx, channel.Keys{ch.Key(), other.Key()}, cfg)
						stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
						sendOther(ctx)
						openWriter(
							ctx,
							channel.Keys{ch.Key()},
							framer.WriterConfig{
								Start:          at(1),
								ControlSubject: testSubject,
							},
						)(
							telem.NewSeriesV(1.0, 2.0),
						)
						Eventually(rec.retryErrors).Should(HaveExactElements(
							MatchError("the store is down"),
						))
						Expect(stop()).To(Succeed())
						Expect(rec.last().Behind).
							To(Equal(ingest.ChannelPositions{ch.Key(): at(0)}))
					})

				It("Should report a mark in a frame that fails to send",
					func(ctx SpecContext) {
						// The spec closes this server, so that every send fails.
						sift := MustSucceed(fake.Open(fake.Config{}))
						cfg.Conn = MustOpen(grpc.NewClient(
							sift.Address(),
							grpc.WithTransportCredentials(insecure.NewCredentials()),
						))
						failing := createIndex(ctx)
						data := createData(ctx, failing, telem.Float64T)
						e := open(
							ctx,
							channel.Keys{ch.Key(), other.Key(), data.Key()},
							cfg,
						)
						stop := stream(ctx, e, ingest.Positions{
							idx.Key():     at(0),
							failing.Key(): at(0),
						})
						sendOther(ctx)
						Expect(sift.Close()).To(Succeed())
						openWriter(
							ctx,
							channel.Keys{ch.Key(), failing.Key(), data.Key()},
							framer.WriterConfig{
								Start:          at(1),
								ControlSubject: testSubject,
							},
						)(
							telem.NewSeriesV(1.0, 2.0),
							telem.NewSeries([]telem.TimeStamp{at(1)}),
							telem.NewSeriesV(1.0),
						)
						Eventually(rec.retryErrors).Should(HaveLen(1))
						Expect(stop()).To(Succeed())
						Expect(rec.last().Behind).
							To(Equal(ingest.ChannelPositions{ch.Key(): at(0)}))
					})
			})

			It("Should send the values of a channel written without its index in a "+
				"frame the live stream dropped", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				points := func(name string) func() []fake.Point {
					return func() []fake.Point { return server.Points("stand", name) }
				}
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				write(
					ctx,
					idx,
					[]telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{
						other.Key(): telem.NewSeriesV(1.0, 2.0),
					},
				)
				Eventually(points(other.Name)).Should(HaveLen(2))
				server.Pause()
				const count = 1100
				writeOther := func(i int) {
					GinkgoHelper()
					write(ctx, idx, []telem.TimeStamp{at(i + 3)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(float64(i)),
						})
				}
				writeOther(0)
				// Gives the engine time to wait for a confirm, so that the live frames
				// fill its buffer.
				Consistently(points(other.Name), 50*time.Millisecond).Should(HaveLen(2))
				for i := 1; i < count; i++ {
					writeOther(i)
				}
				openWriter(
					ctx,
					channel.Keys{ch.Key()},
					framer.WriterConfig{Start: at(1), ControlSubject: testSubject},
				)(telem.NewSeriesV(1.0, 2.0))
				server.Resume()
				Eventually(points(ch.Name)).WithTimeout(10 * time.Second).Should(Equal(
					[]fake.Point{point(at(1), 1.0), point(at(2), 2.0)},
				))
				Expect(stop()).To(Succeed())
				Expect(server.Points("stand", other.Name)).To(HaveLen(count + 2))
			})

			It("Should send the values of a channel written without its index while "+
				"Sift is unavailable", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
					Retry: breaker.Config{
						BaseInterval: 300 * time.Millisecond,
					},
				})
				points := func(name string) func() []fake.Point {
					return func() []fake.Point { return server.Points("stand", name) }
				}
				stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
				live()
				write(
					ctx,
					idx,
					[]telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{
						other.Key(): telem.NewSeriesV(1.0, 2.0),
					},
				)
				Eventually(points(other.Name)).Should(HaveLen(2))
				server.Fail(status.Error(codes.Unavailable, "sift is down"))
				write(ctx, idx, []telem.TimeStamp{at(3)},
					map[channel.Key]telem.Series{other.Key(): telem.NewSeriesV(3.0)})
				Eventually(rec.retryErrors).Should(HaveLen(1))
				// The engine waits to try again, and Sift confirmed these stamps.
				openWriter(
					ctx,
					channel.Keys{ch.Key()},
					framer.WriterConfig{Start: at(1), ControlSubject: testSubject},
				)(telem.NewSeriesV(1.0, 2.0))
				want := []fake.Point{point(at(1), 1.0), point(at(2), 2.0)}
				Eventually(points(ch.Name)).Should(Equal(want))
				Expect(stop()).To(Succeed())
				Expect(server.Points("stand", ch.Name)).To(Equal(want))
				Expect(server.Points("stand", other.Name)).To(Equal([]fake.Point{
					point(at(1), 1.0),
					point(at(2), 2.0),
					point(at(3), 3.0),
				}))
				Expect(server.Invalid()).To(BeEmpty())
			})

			It("Should send the values of a channel written without its index while "+
				"catching up", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				other := createData(ctx, idx, telem.Float64T)
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				write(ctx, idx, stamps, map[channel.Key]telem.Series{
					other.Key(): telem.NewSeries(make([]float64, count)),
				})
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				server.Pause()
				DeferCleanup(server.Resume)
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil) }()
				Eventually(server.Streams).Should(Equal(1))
				// Gives the sends time to fill the stream that Sift does not read.
				Consistently(done, 200*time.Millisecond).ShouldNot(Receive())
				openWriter(
					ctx,
					channel.Keys{ch.Key()},
					framer.WriterConfig{Start: at(1), ControlSubject: testSubject},
				)(telem.NewSeriesV(1.0, 2.0))
				server.Resume()
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Name)
				}).WithTimeout(10 * time.Second).Should(Equal([]fake.Point{
					point(stamps[0], 1.0),
					point(stamps[1], 2.0),
				}))
				e.Stop()
				Eventually(done).Should(Receive(Succeed()))
			})

			Describe("A frame that streamed while the stream caught up", func() {
				const count = 10_000
				var (
					idx    channel.Channel
					ch     channel.Channel
					keys   channel.Keys
					points func() []fake.Point
				)

				BeforeEach(func(ctx SpecContext) {
					idx = createIndex(ctx)
					ch = createData(ctx, idx, telem.Float64T)
					keys = channel.Keys{idx.Key(), ch.Key()}
					stamps := make([]telem.TimeStamp, count)
					for i := range stamps {
						stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
					}
					write(ctx, idx, stamps, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeries(make([]float64, count)),
					})
					points = func() []fake.Point {
						return server.Points("stand", ch.Name)
					}
				})

				// dropWhileCatchingUp streams e from positions and writes a frame at
				// at(2) with a writer that does not commit, while Sift does not read
				// and the stream still catches up, so the stream drops it. It returns
				// the writer once Sift holds the stored samples and the stream had a
				// stretch to go live.
				dropWhileCatchingUp := func(
					ctx context.Context,
					e *ingest.Engine,
					positions ingest.Positions,
				) (*framer.Writer, func() error) {
					GinkgoHelper()
					server.Pause()
					DeferCleanup(server.Resume)
					stop := stream(ctx, e, positions)
					Eventually(server.Streams).Should(Equal(1))
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:             keys,
						Start:            at(2),
						ControlSubject:   testSubject,
						EnableAutoCommit: new(false),
					}))
					Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeries([]telem.TimeStamp{at(2)}),
						telem.NewSeriesV(1.0),
					})))).To(BeTrue())
					server.Resume()
					Eventually(
						points,
					).WithTimeout(10 * time.Second).
						Should(HaveLen(count))
					Consistently(points).WithTimeout(250 * time.Millisecond).
						Should(HaveLen(count))
					return w, stop
				}

				commit := func(w *framer.Writer) {
					GinkgoHelper()
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(BeTrue())
					Expect(w.Close()).To(Succeed())
				}

				It(
					"Should send the dropped frame once storage holds it, with no later frame",
					func(ctx SpecContext) {
						e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
							CheckpointInterval: 10 * telem.Millisecond,
						})
						w, stop := dropWhileCatchingUp(
							ctx,
							e,
							ingest.Positions{idx.Key(): at(0)},
						)
						commit(w)
						Eventually(points).Should(HaveLen(count + 1))
						Expect(points()[count]).To(Equal(point(at(2), 1.0)))
						Expect(stop()).To(Succeed())
						Expect(server.Invalid()).To(BeEmpty())
					},
				)

				It("Should hold a later live frame until storage holds the dropped one",
					func(ctx SpecContext) {
						e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
							CheckpointInterval: 10 * telem.Millisecond,
						})
						w, stop := dropWhileCatchingUp(
							ctx,
							e,
							ingest.Positions{idx.Key(): at(0)},
						)
						Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
							telem.NewSeries([]telem.TimeStamp{at(3)}),
							telem.NewSeriesV(2.0),
						})))).To(BeTrue())
						Consistently(points).WithTimeout(250 * time.Millisecond).
							Should(HaveLen(count))
						Expect(rec.positions(idx.Key())).
							To(HaveEach(BeNumerically("<=", at(2))))
						commit(w)
						Eventually(points).Should(HaveLen(count + 2))
						Expect(points()[count:]).To(Equal([]fake.Point{
							point(at(2), 1.0),
							point(at(3), 2.0),
						}))
						Expect(stop()).To(Succeed())
						Expect(server.Invalid()).To(BeEmpty())
					})
			})

			It(
				"Should send samples that a writer that only persists stores behind the "+
					"time reported while no samples arrived",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					first := telem.Now()
					write(ctx, idx, []telem.TimeStamp{first},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
					points := func() []fake.Point { return server.Points("stand", ch.Name) }
					Eventually(points).Should(Equal([]fake.Point{point(first, 1.0)}))
					behind := first + 10*telem.MillisecondTS
					Eventually(func() telem.TimeStamp {
						return rec.last().Through
					}).Should(BeNumerically(">", behind))
					keys := channel.Keys{idx.Key(), ch.Key()}
					stored := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:             keys,
						Start:            behind,
						Mode:             framer.WriterModePersistOnly,
						ControlSubject:   testSubject,
						EnableAutoCommit: new(false),
					}))
					Expect(MustSucceed(stored.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeries([]telem.TimeStamp{behind}),
						telem.NewSeriesV(2.0),
					})))).To(BeTrue())
					_, authorized := MustSucceed2(stored.Commit())
					Expect(authorized).To(BeTrue())
					Expect(stored.Close()).To(Succeed())
					Eventually(points).Should(Equal([]fake.Point{
						point(first, 1.0),
						point(behind, 2.0),
					}))
					Expect(stop()).To(Succeed())
					Expect(server.Invalid()).To(BeEmpty())
				},
			)

			It("Should stop reading the stored values of a channel once it sent them",
				func(ctx SpecContext) {
					idx := createIndex(ctx)
					ch := createData(ctx, idx, telem.Float64T)
					other := createData(ctx, idx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					writeCh := func(start telem.TimeStamp, mode framer.WriterMode) {
						GinkgoHelper()
						keys := channel.Keys{ch.Key()}
						w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
							Keys:           keys,
							Start:          start,
							Mode:           mode,
							ControlSubject: testSubject,
						}))
						Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
							telem.NewSeriesV(1.0, 2.0),
						})))).To(BeTrue())
						Expect(w.Close()).To(Succeed())
					}
					writeOther := func(stamps ...telem.TimeStamp) {
						GinkgoHelper()
						write(ctx, idx, stamps, map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(1.0, 2.0),
						})
					}
					points := func(name string) func() []fake.Point {
						return func() []fake.Point { return server.Points("stand", name) }
					}
					stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
					live()
					writeOther(at(1), at(2))
					Eventually(points(other.Name)).Should(HaveLen(2))
					writeCh(at(1), framer.WriterModePersistStream)
					Eventually(points(ch.Name)).Should(HaveLen(2))
					writeOther(at(3), at(4))
					Eventually(points(other.Name)).Should(HaveLen(4))
					// Only a read of the stored values of ch can find this write.
					writeCh(at(3), framer.WriterModePersistOnly)
					Consistently(points(ch.Name)).Should(HaveLen(2))
					Expect(stop()).To(Succeed())
				})

			It("Should stop within the confirm timeout when Sift stops reading the "+
				"values of a channel written without its index", func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 500 * telem.Millisecond,
					ConfirmTimeout:     100 * telem.Millisecond,
				})
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{idx.Key(): at(0)}, nil) }()
				live()
				// The index alone sends nothing, so no stream is open at the stop.
				write(ctx, idx, stamps, nil)
				server.Pause()
				DeferCleanup(server.Resume)
				keys := channel.Keys{ch.Key()}
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           keys,
					Start:          stamps[0],
					ControlSubject: testSubject,
				}))
				Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries(make([]float64, count)),
				})))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				behind := ingest.ChannelPositions{ch.Key(): at(0)}
				Eventually(func() ingest.ChannelPositions { return rec.last().Behind }).
					Should(Equal(behind))
				e.Stop()
				// The stop reads no more samples, so it leaves the values of ch to the
				// next start, unless a checkpoint had begun to send them.
				Eventually(done).WithTimeout(2 * time.Second).Should(Receive(Or(
					BeNil(),
					WithTransform(status.Code, Equal(codes.DeadlineExceeded)),
				)))
				// An idle checkpoint can confirm the index before ch arrives, but the
				// stop never confirms the values of ch.
				Expect(rec.last().Behind).To(Equal(behind))
			})
		})

		It("Should retry a temporary failure", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			server.Fail(status.Error(codes.Unavailable, "down"))
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			stop := stream(ctx, e, ingest.Positions{idx.Key(): at(0)})
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Name)
			}).Should(Equal([]fake.Point{point(at(1), 1.0)}))
			Expect(stop()).To(Succeed())
			Expect(rec.retryErrors()).To(HaveExactElements(
				MatchError(ContainSubstring("down")),
			))
		})
	})
})
