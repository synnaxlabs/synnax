// Copyright 2027 Synnax Labs, Inc.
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
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
	ingestv1 "github.com/sift-stack/sift/go/gen/sift/ingest/v1"
	ingestionconfigsv2 "github.com/sift-stack/sift/go/gen/sift/ingestion_configs/v2"
	runsv2 "github.com/sift-stack/sift/go/gen/sift/runs/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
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

// persist stores one frame of data at stamps with a writer that streams nothing.
func persist(
	ctx context.Context,
	stamps []telem.TimeStamp,
	data map[channel.Key]telem.Series,
) {
	GinkgoHelper()
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           slices.Collect(maps.Keys(data)),
		Start:          stamps[0],
		Mode:           framer.WriterModePersistOnly,
		ControlSubject: testSubject,
	}))
	Expect(MustSucceed(w.Write(timed(w, stamps, data)))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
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

// configConn keeps each request that creates an ingestion config.
type configConn struct {
	grpc.ClientConnInterface
	created *[]*ingestionconfigsv2.CreateIngestionConfigRequest
}

func (c configConn) Invoke(
	ctx context.Context,
	method string,
	args, reply any,
	opts ...grpc.CallOption,
) error {
	if req, ok := args.(*ingestionconfigsv2.CreateIngestionConfigRequest); ok {
		*c.created = append(*c.created, req)
	}
	return c.ClientConnInterface.Invoke(ctx, method, args, reply, opts...)
}

// sentConn records the time of each value that a client sends on an ingest stream, by
// the name of its channel. The client must make its ingestion config through it.
type sentConn struct {
	grpc.ClientConnInterface
	mu sync.Mutex
	// channels holds the names of the channels of each flow, by the name of the flow.
	channels map[string][]string
	sent     map[string][]telem.TimeStamp
}

func newSentConn(conn grpc.ClientConnInterface) *sentConn {
	return &sentConn{
		ClientConnInterface: conn,
		channels:            make(map[string][]string),
		sent:                make(map[string][]telem.TimeStamp),
	}
}

func (c *sentConn) Invoke(
	ctx context.Context,
	method string,
	args, reply any,
	opts ...grpc.CallOption,
) error {
	if req, ok := args.(*ingestionconfigsv2.CreateIngestionConfigRequest); ok {
		c.mu.Lock()
		for _, f := range req.Flows {
			names := make([]string, len(f.Channels))
			for i, ch := range f.Channels {
				names[i] = ch.Name
			}
			c.channels[f.Name] = names
		}
		c.mu.Unlock()
	}
	return c.ClientConnInterface.Invoke(ctx, method, args, reply, opts...)
}

func (c *sentConn) NewStream(
	ctx context.Context,
	desc *grpc.StreamDesc,
	method string,
	opts ...grpc.CallOption,
) (grpc.ClientStream, error) {
	s, err := c.ClientConnInterface.NewStream(ctx, desc, method, opts...)
	if err != nil {
		return nil, err
	}
	return sentStream{ClientStream: s, conn: c}, nil
}

// times returns the time of each value sent for ch, in the order that the client sent
// them.
func (c *sentConn) times(ch channel.Channel) []telem.TimeStamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sent[ch.Handle])
}

type sentStream struct {
	grpc.ClientStream
	conn *sentConn
}

func (s sentStream) SendMsg(m any) error {
	if req, ok := m.(*ingestv1.IngestWithConfigDataStreamRequest); ok {
		s.conn.mu.Lock()
		for i, v := range req.ChannelValues {
			if v.GetEmpty() == nil {
				ts := telem.TimeStamp(req.Timestamp.AsTime().UnixNano())
				name := s.conn.channels[req.Flow][i]
				s.conn.sent[name] = append(s.conn.sent[name], ts)
			}
		}
		s.conn.mu.Unlock()
	}
	return s.ClientStream.SendMsg(m)
}

// openStallConn holds each open of a stream until its context ends, as a client does
// that waits for a connection.
type openStallConn struct {
	grpc.ClientConnInterface
	stalled chan<- struct{}
}

func (c openStallConn) NewStream(
	ctx context.Context,
	_ *grpc.StreamDesc,
	_ string,
	_ ...grpc.CallOption,
) (grpc.ClientStream, error) {
	c.stalled <- struct{}{}
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

// confirmStallConn holds the confirm of each stream until the context of the stream
// ends. The confirm then fails while the contexts next to that of the stream can still
// be open.
type confirmStallConn struct {
	grpc.ClientConnInterface
	stalled chan<- struct{}
}

func (c confirmStallConn) NewStream(
	ctx context.Context,
	desc *grpc.StreamDesc,
	method string,
	opts ...grpc.CallOption,
) (grpc.ClientStream, error) {
	s, err := c.ClientConnInterface.NewStream(ctx, desc, method, opts...)
	if err != nil {
		return nil, err
	}
	// A context ends its children one at a time, so many children of ctx hold up the
	// end of the contexts next to it.
	cancels := make([]context.CancelFunc, 10_000)
	for i := range cancels {
		_, cancels[i] = context.WithCancel(ctx)
	}
	DeferCleanup(func() {
		for _, cancel := range cancels {
			cancel()
		}
	})
	return confirmStallStream{ClientStream: s, ctx: ctx, stalled: c.stalled}, nil
}

type confirmStallStream struct {
	grpc.ClientStream
	ctx     context.Context
	stalled chan<- struct{}
}

func (s confirmStallStream) RecvMsg(any) error {
	s.stalled <- struct{}{}
	<-s.ctx.Done()
	return status.FromContextError(s.ctx.Err()).Err()
}

// errHookCtx calls hook before each Err. The engine calls Err on the context of the
// caller only between the end of an attempt and its next step.
type errHookCtx struct {
	context.Context
	hook func()
}

func (c errHookCtx) Err() error {
	c.hook()
	return c.Context.Err()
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

	stream := func(
		ctx context.Context,
		e *ingest.Engine,
		from ingest.Positions,
	) (stop func() error) {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- e.Stream(ctx, from) }()
		return func() error {
			e.Stop()
			var err error
			Eventually(done).Should(Receive(&err))
			return err
		}
	}

	// live waits until the engine sends live samples, which it reports as a position at
	// the current time while no samples arrive.
	live := func() {
		GinkgoHelper()
		start := telem.Now()
		Eventually(func() telem.TimeStamp {
			return rec.last().Through
		}).Should(BeNumerically(">", start))
	}

	// liveConfig returns a config with which only the live path sends samples once the
	// engine is live, since no checkpoint reads from storage. The connection records
	// what the engine sends.
	liveConfig := func() (ingest.Config, *sentConn) {
		sent := newSentConn(conn)
		return ingest.Config{
			Conn:               sent,
			CheckpointInterval: telem.Hour,
		}, sent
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
				Handle:   "virtual_" + uuid.New().String()[:8],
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
				MatchError("channel "+ch.Handle+" is virtual, and the Core stores no "+
					"data for virtual channels"),
			))
		})

		It("Should reject a calculated channel", func(ctx SpecContext) {
			data := createData(ctx, telem.Float64T)
			ch := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calculated_" + uuid.New().String()[:8],
				DataType:   telem.Float64T,
				Expression: "return " + data.Handle + " * 2",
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
				MatchError("channel "+ch.Handle+" is virtual, and the Core stores no "+
					"data for virtual channels"),
			))
		})

		It("Should reject a channel with a name Sift cannot take",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				ch.Handle = strings.Repeat("a", 248) + uuid.New().String()[:8]
				store(ctx, &ch)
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
					MatchError("channel "+ch.Handle+" has a name longer than the 255 "+
						"characters Sift allows"),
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
			ch channel.Channel,
			second int,
			s telem.Series,
		) {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{ch.Key()},
				Start:          at(second),
				ControlSubject: testSubject,
				DataTypes:      map[channel.Key]telem.DataType{ch.Key(): s.DataType},
			}))
			Expect(MustSucceed(w.Write(timed(
				w,
				[]telem.TimeStamp{at(second)},
				map[channel.Key]telem.Series{ch.Key(): s},
			)))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		all := telem.TimeRange{Start: at(0), End: at(10)}

		It("Should send a channel in the one type that holds each of its stored "+
			"types", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float32T)
			writeAs(ctx, ch, 1, telem.NewSeriesV[float32](1.5))
			writeAs(ctx, ch, 2, telem.NewSeriesV[int32](7))
			e := open(ctx, channel.Keys{ch.Key()})
			Expect(e.Dropped()).To(BeEmpty())
			Expect(e.Upload(ctx, all, nil)).To(Succeed())
			Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
				point(at(1), 1.5),
				point(at(2), 7.0),
			}))
		})

		It("Should take only the stored types in its time range", func(
			ctx SpecContext,
		) {
			ch := createData(ctx, telem.Float32T)
			writeAs(ctx, ch, 1, telem.NewSeriesV[int32](7))
			writeAs(ctx, ch, 2, telem.NewSeriesV[float32](2.5))
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				TimeRange: telem.TimeRange{Start: at(2), End: at(10)},
			})
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(2), End: at(10)}, nil)).
				To(Succeed())
			Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
				point(at(2), float32(2.5)),
			}))
		})

		DescribeTable("Should take the stored types of a channel from its own start",
			func(
				ctx SpecContext,
				since func(ch, idle channel.Channel) channel.Key,
				dropped int,
			) {
				ch, idle := createData(
					ctx,
					telem.Float32T,
				), createData(
					ctx,
					telem.Float32T,
				)
				writeAs(ctx, ch, 1, telem.NewSeriesV("open"))
				writeAs(ctx, ch, 3, telem.NewSeriesV[float32](2.5))
				e := open(ctx, channel.Keys{ch.Key(), idle.Key()}, ingest.Config{
					TimeRange: telem.TimeRange{Start: at(2), End: at(10)},
					Since:     ingest.Positions{since(ch, idle): at(0)},
				})
				Expect(e.Dropped()).To(HaveLen(dropped))
			},
			Entry("With an earlier start of its own",
				func(ch, _ channel.Channel) channel.Key { return ch.Key() }, 1),
			Entry("With an earlier start of another channel",
				func(_, idle channel.Channel) channel.Key { return idle.Key() }, 0),
		)

		It("Should take the stored types of a channel from the start of its fill",
			func(ctx SpecContext) {
				mixed := createData(ctx, telem.Float32T)
				kept := createData(ctx, telem.Float32T)
				writeAs(ctx, mixed, 1, telem.NewSeriesV("open"))
				keys := channel.Keys{mixed.Key(), kept.Key()}
				fills := ingest.NewFills()
				fills.Track(keys)
				fills.Start(at(0), ingest.Fill{
					Channel:   mixed.Key(),
					TimeRange: telem.TimeRange{Start: at(1), End: at(2)},
				})
				e := open(ctx, keys, ingest.Config{
					TimeRange: telem.TimeRange{Start: at(2), End: at(10)},
					Fills:     fills,
				})
				Expect(e.Dropped()).To(HaveExactElements(
					MatchError(ContainSubstring(mixed.Handle)),
				))
			},
		)

		It("Should leave out a channel with text and numbers, and send the others",
			func(ctx SpecContext) {
				mixed := createData(ctx, telem.Float32T)
				kept := createData(ctx, telem.Float64T)
				writeAs(ctx, mixed, 1, telem.NewSeriesV[float32](1.5))
				writeAs(ctx, mixed, 2, telem.NewSeriesV("open"))
				write(ctx, []telem.TimeStamp{at(3)},
					map[channel.Key]telem.Series{kept.Key(): telem.NewSeriesV(3.0)})
				e := open(ctx, channel.Keys{mixed.Key(), kept.Key()})
				Expect(e.Dropped()).To(HaveExactElements(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"channel %s holds samples of the data types float32, string",
						mixed.Handle,
					)),
				)))
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(server.Points("stand", kept.Handle)).To(Equal([]fake.Point{
					point(at(3), 3.0),
				}))
				Expect(server.Points("stand", mixed.Handle)).To(BeEmpty())
			},
		)

		Describe("Units", func() {
			var ch channel.Channel
			BeforeEach(func(ctx SpecContext) {
				ch = channel.Channel{
					Handle:   "units_" + uuid.New().String()[:8],
					DataType: telem.Float64T,
					Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "kPa"},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
			})
			// writeIn writes value to ch at the given second, in unit.
			writeIn := func(ctx context.Context, second int, value float64, unit string) {
				GinkgoHelper()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(second),
					ControlSubject: testSubject,
					Units:          map[channel.Key]string{ch.Key(): unit},
				}))
				Expect(MustSucceed(w.Write(timed(
					w,
					[]telem.TimeStamp{at(second)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(value)},
				)))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}

			move := func(ctx context.Context, unit string) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(ctx, ch.Key(),
						channel.NewSetUnitAction(channel.SetUnitPayload{Unit: unit}),
					)
					return err
				})).To(Succeed())
			}
			upload := func(ctx context.Context, tr telem.TimeRange) {
				GinkgoHelper()
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Upload(ctx, tr, nil)).To(Succeed())
			}

			It("Should send each stored sample in the unit of its channel", func(
				ctx SpecContext,
			) {
				writeIn(ctx, 1, 150, "kPa")
				writeIn(ctx, 2, 2, "bar")
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Dropped()).To(BeEmpty())
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
					point(at(1), 150.0),
					point(at(2), 200.0),
				}))
			})

			It(
				"Should send a channel that got another unit to a config of its own",
				func(
					ctx SpecContext,
				) {
					writeIn(ctx, 1, 150, "kPa")
					upload(ctx, all)
					move(ctx, "bar")
					upload(ctx, all)
					Expect(server.Points("stand", ch.Handle)).
						To(Equal([]fake.Point{point(at(1), 150.0)}))
					Expect(server.PointsIn("stand", ch.Handle, "bar")).
						To(Equal([]fake.Point{point(at(1), 1.5)}))
					By("Going back to the first unit")
					move(ctx, "kPa")
					upload(ctx, all)
					Expect(server.IngestionConfigs()).To(HaveLen(2))
				},
			)

			DescribeTable("Should send a channel that lost its unit in its first one",
				func(ctx SpecContext, twice bool) {
					rest := all
					writeIn(ctx, 1, 150, "kPa")
					if twice {
						upload(ctx, all)
						rest.Start = at(2)
					}
					move(ctx, "bar")
					writeIn(ctx, 2, 2, "bar")
					move(ctx, "")
					upload(ctx, rest)
					Expect(server.IngestionConfigs()).To(HaveLen(1))
					Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
						point(at(1), 150.0),
						point(at(2), 200.0),
					}))
				},
				Entry("in one upload", false),
				Entry("in an upload before the change and one after it", true),
			)

			It("Should send a channel that gets its first unit to the config that it "+
				"had", func(ctx SpecContext) {
				plain := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{plain.Key(): telem.NewSeriesV(3.0)})
				e := open(ctx, channel.Keys{plain.Key()})
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(ctx, plain.Key(),
						channel.NewLabelUnitAction(channel.LabelUnitPayload{
							Key: channel.UnlabeledUnit, Unit: "psi",
						}),
					)
					return err
				})).To(Succeed())
				e = open(ctx, channel.Keys{plain.Key()})
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(server.IngestionConfigs()).To(HaveLen(1))
			})

			It("Should leave out a channel with samples that do not convert, and send "+
				"the others", func(ctx SpecContext) {
				kept := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(3)},
					map[channel.Key]telem.Series{kept.Key(): telem.NewSeriesV(3.0)})
				writeIn(ctx, 1, 150, "kPa")
				writeIn(ctx, 2, 5, "V")
				e := open(ctx, channel.Keys{ch.Key(), kept.Key()})
				Expect(e.Dropped()).To(HaveExactElements(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"channel %s (%d) has samples in V, which do not convert to kPa",
						ch.Handle, ch.Key(),
					)),
				)))
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(server.Points("stand", kept.Handle)).To(Equal([]fake.Point{
					point(at(3), 3.0),
				}))
				Expect(server.Points("stand", ch.Handle)).To(BeEmpty())
			})

			It("Should end an upload with no retry on a later sample that does not "+
				"convert", func(ctx SpecContext) {
				writeIn(ctx, 1, 150, "kPa")
				e := open(ctx, channel.Keys{ch.Key()})
				writeIn(ctx, 2, 5, "V")
				Expect(e.Upload(ctx, all, nil)).To(MatchError(ContainSubstring(
					"has samples in V, which do not convert to kPa",
				)))
				Expect(rec.retryErrors()).To(BeEmpty())
			})

			It("Should send a whole-number channel with converted samples as decimals",
				func(ctx SpecContext) {
					count := channel.Channel{
						Handle:   "units_" + uuid.New().String()[:8],
						DataType: telem.Int32T,
						Units: map[channel.UnitKey]string{
							channel.UnlabeledUnit: "m",
						},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &count)
					})).To(Succeed())
					for i, unit := range []string{"m", "cm"} {
						w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
							Keys:           channel.Keys{count.Key()},
							Start:          at(i + 1),
							ControlSubject: testSubject,
							Units:          map[channel.Key]string{count.Key(): unit},
						}))
						Expect(MustSucceed(w.Write(timed(
							w,
							[]telem.TimeStamp{at(i + 1)},
							map[channel.Key]telem.Series{
								count.Key(): telem.NewSeriesV[int32](50),
							},
						)))).To(BeTrue())
						Expect(w.Close()).To(Succeed())
					}
					e := open(ctx, channel.Keys{count.Key()})
					Expect(e.Dropped()).To(BeEmpty())
					Expect(e.Upload(ctx, all, nil)).To(Succeed())
					Expect(server.Points("stand", count.Handle)).To(Equal([]fake.Point{
						point(at(1), 50.0),
						point(at(2), 0.5),
					}))
				},
			)
		})

		It("Should fail a new engine that leaves out every channel", func(
			ctx SpecContext,
		) {
			ch := createData(ctx, telem.Float32T)
			writeAs(ctx, ch, 1, telem.NewSeriesV("open"))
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
					ch.Handle,
				)),
			))
		})

		It("Should end an upload with no retry on a sample that does not convert",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float32T)
				writeAs(ctx, ch, 1, telem.NewSeriesV[float32](1.5))
				e := open(ctx, channel.Keys{ch.Key()})
				writeAs(ctx, ch, 2, telem.NewSeriesV("open"))
				Expect(e.Upload(ctx, all, nil)).To(MatchError(ContainSubstring(
					"channel %s: cannot convert a string series to float32",
					ch.Handle,
				)))
				Expect(rec.retryErrors()).To(BeEmpty())
			},
		)

		It("Should end an upload with no retry on a sample that converts with loss",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Int32T)
				writeAs(ctx, ch, 1, telem.NewSeriesV[int32](1))
				e := open(ctx, channel.Keys{ch.Key()})
				writeAs(ctx, ch, 2, telem.NewSeriesV[float32](1.5))
				Expect(e.Upload(ctx, all, nil)).To(MatchError(ContainSubstring(
					"channel %s: value 1.5 of a float32 series is not a whole number",
					ch.Handle,
				)))
				Expect(rec.retryErrors()).To(BeEmpty())
			},
		)

		It("Should send a sample of a new type that converts exactly",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Int32T)
				writeAs(ctx, ch, 1, telem.NewSeriesV[int32](1))
				e := open(ctx, channel.Keys{ch.Key()})
				writeAs(ctx, ch, 2, telem.NewSeriesV[float32](2))
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
					point(at(1), int32(1)),
					point(at(2), int32(2)),
				}))
			},
		)
	})

	Describe("Validate", func() {
		It("Should name the projects of two channels at one path", func(
			ctx SpecContext,
		) {
			keys := make(channel.Keys, 0, 2)
			stands := make([]string, 0, 2)
			for range 2 {
				p := project.Project{
					Key: uuid.New(), Name: "stand_" + uuid.New().String()[:8],
				}
				Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
					To(Succeed())
				ch := channel.Channel{
					Handle: "pt_01", DataType: telem.Float64T, Project: &p.Key,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				keys = append(keys, ch.Key())
				stands = append(stands, "pt_01 in project "+p.Name)
			}
			Expect(ingest.Validate(ctx, db, channelSvc, keys)).To(MatchError(SatisfyAll(
				ContainSubstring(stands[0]),
				ContainSubstring(stands[1]),
				ContainSubstring("have one name"),
			)))
		})

		It("Should refuse two channels with one name, by their paths", func(
			ctx SpecContext,
		) {
			east, west := createFolder(ctx), createFolder(ctx)
			a, b := createIn(ctx, east), createIn(ctx, west)
			other := createData(ctx, telem.Float64T)
			keys := channel.Keys{a.Key(), other.Key(), b.Key()}
			Expect(ingest.Validate(ctx, db, channelSvc, keys)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(SatisfyAll(
					ContainSubstring(east.Name+".temp"),
					ContainSubstring(west.Name+".temp"),
					ContainSubstring("have one name, and Sift would store them as one "+
						"channel. Rename one of them, or send only one."),
				)),
			))
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Asset:        "stand",
				Keys:         keys,
				OnCheckpoint: rec.onCheckpoint,
			})).Error().To(MatchError(ContainSubstring("have one name")))
			Expect(ingest.Validate(
				ctx, db, channelSvc, channel.Keys{a.Key(), other.Key()},
			)).To(Succeed())
		})

		It("Should accept stored channels", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			Expect(ingest.Validate(ctx, db, channelSvc, channel.Keys{ch.Key()})).
				To(Succeed())
		})

		It("Should accept a stored channel with no index", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			Expect(ingest.Validate(ctx, db, channelSvc, channel.Keys{ch.Key()})).
				To(Succeed())
		})

		It("Should reject a channel that New rejects", func(ctx SpecContext) {
			ch := channel.Channel{
				Handle:   "virtual_" + uuid.New().String()[:8],
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(ingest.Validate(ctx, db, channelSvc, channel.Keys{ch.Key()})).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("channel "+ch.Handle+" is virtual")),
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

	Describe("Positions", func() {
		It("Should give a channel its own position, else the start",
			func(ctx SpecContext) {
				a, b := createData(ctx, telem.Float64T), createData(ctx, telem.Float64T)
				other := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{a.Key(), b.Key()})
				Expect(e.Positions(ingest.Positions{
					a.Key():     at(3),
					other.Key(): at(2),
				}, at(5))).To(Equal(ingest.Positions{
					a.Key(): at(3),
					b.Key(): at(5),
				}))
			})
	})

	Describe("Upload", func() {
		It("Should send the samples in the time range", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			write(ctx, []telem.TimeStamp{at(1), at(2), at(3), at(4)},
				map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeriesV(1.0, 2.0, 3.0, 4.0),
				})
			e := open(ctx, channel.Keys{ch.Key()})
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(2), End: at(4)}, nil)).
				To(Succeed())
			Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
				point(at(2), 2.0),
				point(at(3), 3.0),
			}))
			Expect(rec.last().Positions).To(Equal(ingest.Positions{ch.Key(): at(4)}))
			Expect(rec.samples()).To(Equal(uint64(2)))
		})

		DescribeTable("Should convert each data type",
			func(ctx SpecContext, s telem.Series, expected any) {
				ch := createData(ctx, s.DataType)
				write(ctx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): s})
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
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

		It("Should send an empty value where a channel has no sample",
			func(ctx SpecContext) {
				a := createData(ctx, telem.Float64T)
				b := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{a.Key(): telem.NewSeriesV(1.0)})
				write(ctx, []telem.TimeStamp{at(2)},
					map[channel.Key]telem.Series{
						a.Key(): telem.NewSeriesV(2.0),
						b.Key(): telem.NewSeriesV(20.0),
					})
				e := open(ctx, channel.Keys{a.Key(), b.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", a.Handle)).To(HaveLen(2))
				Expect(server.Points("stand", b.Handle)).To(Equal([]fake.Point{
					point(at(2), 20.0),
				}))
				Expect(server.Invalid()).To(BeEmpty())
			})

		It("Should reuse the ingestion config of an earlier engine",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1)},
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
				ch := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				server.FailConfigs(status.Error(codes.AlreadyExists, "exists"))
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", ch.Handle)).To(HaveLen(1))
				Expect(rec.retryErrors()).To(HaveExactElements(MatchError(
					"Sift reported an ingestion config that it does not list",
				)))
			})

		It("Should retry a temporary failure from the confirmed positions",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0, 2.0)})
				server.Fail(status.Error(codes.Unavailable, "down"))
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)).
					To(Succeed())
				Expect(server.Points("stand", ch.Handle)).To(HaveLen(2))
				Expect(rec.retryErrors()).To(HaveExactElements(
					MatchError(ContainSubstring("down")),
				))
			})

		It("Should return the last error once it runs out of retries",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1)},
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
				Expect(server.Points("stand", ch.Handle)).To(BeEmpty())
			})

		It("Should return an error that retrying cannot fix", func(ctx SpecContext) {
			secured := MustOpen(fake.Open(fake.Config{APIKey: "secret"}))
			securedConn := MustOpen(grpc.NewClient(
				secured.Address(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			ch := createData(ctx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{Conn: securedConn})
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(1)}, nil)).
				To(MatchError(ContainSubstring("Sift rejected the API key")))
			Expect(rec.retryErrors()).To(BeEmpty())
		})

		It("Should return the context error when cancelled", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			server.Fail(
				status.Error(codes.Unavailable, "down"),
				status.Error(codes.Unavailable, "down"),
			)
			cancelCtx, cancel := context.WithCancel(ctx)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				OnRetry: func(context.Context, error) { cancel() },
			})
			write(ctx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			Expect(e.Upload(cancelCtx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
				To(MatchError(context.Canceled))
		})

		It("Should stop sending and confirm what it sent when stopped",
			func(ctx SpecContext) {
				const count = 200_000
				ch := createData(ctx, telem.Float64T)
				stamps := make([]telem.TimeStamp, count)
				values := make([]float64, count)
				for i := range count {
					stamps[i] = at(1) + telem.TimeStamp(i)
					values[i] = float64(i)
				}
				write(ctx, stamps,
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
				points := server.Points("stand", ch.Handle)
				Expect(len(points)).To(BeNumerically("<", count))
				Expect(rec.samples()).To(BeEquivalentTo(len(points)))
				Expect(rec.last().Positions).To(Equal(ingest.Positions{
					ch.Key(): stamps[len(points)-1] + 1,
				}))
			})

		It("Should send nothing after a stop", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			write(ctx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			e := open(ctx, channel.Keys{ch.Key()})
			e.Stop()
			Expect(e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(2)}, nil)).
				To(MatchError(context.Canceled))
			Expect(server.Received()).To(BeZero())
		})

		It("Should stop while it waits to retry", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			write(ctx, []telem.TimeStamp{at(1)},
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

	Describe("Clocks of the channels", func() {
		all := telem.TimeRange{Start: at(0), End: at(100)}

		free := func(ctx context.Context) channel.Channel {
			GinkgoHelper()
			return createData(ctx, telem.Float64T)
		}

		// openGroups opens a writer that starts at the given second and gives each of
		// groups its own clock.
		openGroups := func(
			ctx context.Context,
			second int,
			groups ...channel.Keys,
		) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:             slices.Concat(groups...),
				TimeGroups:       groups,
				Start:            at(second),
				ControlSubject:   testSubject,
				EnableAutoCommit: new(true),
				Sync:             new(true),
			}))
		}

		// put writes data, whose channels share one clock of w, at the given seconds.
		// It names the clock on each series, as the framer service does for its
		// callers.
		put := func(
			w *writer.Writer,
			seconds []int,
			data map[channel.Key]telem.Series,
		) {
			GinkgoHelper()
			var (
				stamps = make([]telem.TimeStamp, len(seconds))
				clock  channel.Key
				keys   = make(channel.Keys, 1, len(data)+1)
				series = make([]telem.Series, 1, len(data)+1)
			)
			for i, s := range seconds {
				stamps[i] = at(s)
			}
			for key, s := range data {
				clock = w.Clocks()[key]
				s.Clock = uint32(clock)
				keys, series = append(keys, key), append(series, s)
			}
			keys[0], series[0] = clock, telem.NewSeries(stamps)
			series[0].Clock = uint32(clock)
			Expect(MustSucceed(w.Write(frame.NewMulti(keys, series)))).To(BeTrue())
		}

		// points returns the points Sift stores for ch.
		points := func(ch channel.Channel) func() []fake.Point {
			return func() []fake.Point { return server.Points("stand", ch.Handle) }
		}

		It("Should refuse one name in two folders, on two clocks", func(
			ctx SpecContext,
		) {
			east, west := createFolder(ctx), createFolder(ctx)
			a, b := createIn(ctx, east), createIn(ctx, west)
			w := openGroups(ctx, 1, channel.Keys{a.Key()}, channel.Keys{b.Key()})
			Expect(w.Clocks()[a.Key()]).ToNot(Equal(w.Clocks()[b.Key()]))
			for _, key := range []channel.Key{a.Key(), b.Key()} {
				put(w, []int{1}, map[channel.Key]telem.Series{
					key: telem.NewSeriesV(1.0),
				})
			}
			Expect(w.Close()).To(Succeed())
			Expect(ingest.New(ctx, ingest.Config{
				DB:           db,
				Framer:       framerSvc,
				Channel:      channelSvc,
				Conn:         conn,
				Asset:        "stand",
				Keys:         channel.Keys{a.Key(), b.Key()},
				TimeRange:    all,
				OnCheckpoint: rec.onCheckpoint,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(east.Name+".temp")),
				MatchError(ContainSubstring(west.Name+".temp")),
			))
			Expect(server.IngestionConfigs()).To(BeEmpty())
		})

		It("Should send a flow for each clock, with the name of its first channel",
			func(ctx SpecContext) {
				a, b, c := free(ctx), free(ctx), free(ctx)
				w := openGroups(
					ctx,
					1,
					channel.Keys{a.Key(), c.Key()},
					channel.Keys{b.Key()},
				)
				Expect(w.Clocks()[a.Key()]).ToNot(Equal(w.Clocks()[b.Key()]))
				put(w, []int{1, 3}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0, 3.0),
					c.Key(): telem.NewSeriesV(10.0, 30.0),
				})
				put(w, []int{2, 3}, map[channel.Key]telem.Series{
					b.Key(): telem.NewSeriesV(2.0, 4.0),
				})
				Expect(w.Close()).To(Succeed())
				var created []*ingestionconfigsv2.CreateIngestionConfigRequest
				e := open(
					ctx,
					channel.Keys{c.Key(), b.Key(), a.Key()},
					ingest.Config{
						Conn: configConn{
							ClientConnInterface: conn,
							created:             &created,
						},
						TimeRange: all,
					},
				)
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(created).To(HaveLen(1))
				Expect(created[0].Flows).To(HaveExactElements(
					SatisfyAll(
						HaveField("Name", a.Handle),
						HaveField("Channels", HaveExactElements(
							HaveField("Name", a.Handle),
							HaveField("Name", c.Handle),
						)),
					),
					SatisfyAll(
						HaveField("Name", b.Handle),
						HaveField(
							"Channels",
							HaveExactElements(HaveField("Name", b.Handle)),
						),
					),
				))
				Expect(points(a)()).To(Equal([]fake.Point{
					point(at(1), 1.0),
					point(at(3), 3.0),
				}))
				Expect(points(b)()).To(Equal([]fake.Point{
					point(at(2), 2.0),
					point(at(3), 4.0),
				}))
				Expect(points(c)()).To(Equal([]fake.Point{
					point(at(1), 10.0),
					point(at(3), 30.0),
				}))
				Expect(server.Received()).To(Equal(4))
				Expect(server.Invalid()).To(BeEmpty())
				Expect(rec.last().Positions).To(Equal(ingest.Positions{
					a.Key(): all.End,
					b.Key(): all.End,
					c.Key(): all.End,
				}))
			})

		It("Should group the channels of an upload by the clocks in its time range",
			func(ctx SpecContext) {
				a, b := free(ctx), free(ctx)
				w := openGroups(ctx, 1, channel.Keys{a.Key(), b.Key()})
				put(w, []int{1}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0),
					b.Key(): telem.NewSeriesV(10.0),
				})
				Expect(w.Close()).To(Succeed())
				w = openGroups(ctx, 5, channel.Keys{a.Key()}, channel.Keys{b.Key()})
				put(w, []int{5}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(5.0),
				})
				put(w, []int{6}, map[channel.Key]telem.Series{
					b.Key(): telem.NewSeriesV(60.0),
				})
				Expect(w.Close()).To(Succeed())
				tr := telem.TimeRange{Start: at(0), End: at(3)}
				keys := channel.Keys{a.Key(), b.Key()}
				e := open(ctx, keys, ingest.Config{TimeRange: tr})
				Expect(e.Upload(ctx, tr, nil)).To(Succeed())
				Expect(server.FlowNames("stand")).To(HaveExactElements(a.Handle))
			})

		It("Should use the same ingestion config each time it opens over the same data",
			func(ctx SpecContext) {
				a, b, idle := free(ctx), free(ctx), free(ctx)
				w := openGroups(ctx, 1, channel.Keys{b.Key()}, channel.Keys{a.Key()})
				put(w, []int{1}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0),
				})
				put(w, []int{2}, map[channel.Key]telem.Series{
					b.Key(): telem.NewSeriesV(2.0),
				})
				Expect(w.Close()).To(Succeed())
				var created []*ingestionconfigsv2.CreateIngestionConfigRequest
				for _, keys := range []channel.Keys{
					{a.Key(), b.Key(), idle.Key()},
					{idle.Key(), b.Key(), a.Key()},
				} {
					e := open(ctx, keys, ingest.Config{
						Conn: configConn{ClientConnInterface: conn, created: &created},
					})
					Expect(e.Upload(ctx, all, nil)).To(Succeed())
				}
				keys := make([]string, len(created))
				for i, c := range created {
					keys[i] = c.ClientKey
				}
				Expect(keys).ToNot(BeEmpty())
				Expect(keys).To(HaveEach(keys[0]))
				Expect(server.IngestionConfigs()).To(HaveLen(1))
				Expect(server.FlowNames("stand")).To(ConsistOf(
					a.Handle, b.Handle, idle.Handle,
				))
			})

		It("Should send the channels that had no sample when it opened, on one flow",
			func(ctx SpecContext) {
				a, idle, late := free(ctx), free(ctx), free(ctx)
				w := openGroups(ctx, 1, channel.Keys{a.Key()})
				put(w, []int{1}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0),
				})
				Expect(w.Close()).To(Succeed())
				keys := channel.Keys{a.Key(), idle.Key(), late.Key()}
				e := open(ctx, keys, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				w = openGroups(
					ctx,
					2,
					channel.Keys{idle.Key()},
					channel.Keys{late.Key()},
				)
				put(w, []int{2}, map[channel.Key]telem.Series{
					idle.Key(): telem.NewSeriesV(2.0),
				})
				put(w, []int{3}, map[channel.Key]telem.Series{
					late.Key(): telem.NewSeriesV(3.0),
				})
				Expect(w.Close()).To(Succeed())
				stop := stream(ctx, e, ingest.Positions{
					a.Key(): at(0), idle.Key(): at(0), late.Key(): at(0),
				})
				Eventually(points(idle)).Should(Equal([]fake.Point{point(at(2), 2.0)}))
				Eventually(points(late)).Should(Equal([]fake.Point{point(at(3), 3.0)}))
				Expect(stop()).To(Succeed())
				Expect(server.FlowNames("stand")).To(ConsistOf(a.Handle, idle.Handle))
			})

		It("Should send each sample once when the clocks change between two opens",
			func(ctx SpecContext) {
				a, b := free(ctx), free(ctx)
				keys := channel.Keys{a.Key(), b.Key()}
				w := openGroups(ctx, 1, keys)
				put(w, []int{1, 2}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0, 2.0),
					b.Key(): telem.NewSeriesV(10.0, 20.0),
				})
				Expect(w.Close()).To(Succeed())
				cfg := ingest.Config{CheckpointInterval: 10 * telem.Millisecond}
				stop := stream(ctx, open(ctx, keys, cfg), ingest.Positions{
					a.Key(): at(0), b.Key(): at(0),
				})
				Eventually(points(b)).Should(HaveLen(2))
				Expect(stop()).To(Succeed())
				from := rec.last().Positions
				w = openGroups(ctx, 3, channel.Keys{a.Key()}, channel.Keys{b.Key()})
				put(w, []int{3, 5}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(3.0, 5.0),
				})
				put(w, []int{4}, map[channel.Key]telem.Series{
					b.Key(): telem.NewSeriesV(40.0),
				})
				Expect(w.Close()).To(Succeed())
				stop = stream(ctx, open(ctx, keys, cfg), from)
				Eventually(points(a)).Should(HaveLen(4))
				Eventually(points(b)).Should(HaveLen(3))
				Expect(stop()).To(Succeed())
				Expect(points(a)()).To(Equal([]fake.Point{
					point(at(1), 1.0),
					point(at(2), 2.0),
					point(at(3), 3.0),
					point(at(5), 5.0),
				}))
				Expect(points(b)()).To(Equal([]fake.Point{
					point(at(1), 10.0),
					point(at(2), 20.0),
					point(at(4), 40.0),
				}))
				Expect(rec.samples()).To(BeEquivalentTo(7))
				// The first open had one flow for both channels.
				Expect(
					server.FlowNames("stand"),
				).To(ConsistOf(a.Handle, a.Handle, b.Handle))
			})

		It("Should send more samples than one batch holds, on two clocks, once and in "+
			"time order", func(ctx SpecContext) {
			const count = 300
			other, ch := free(ctx), free(ctx)
			send := func(w *writer.Writer, first int, channels ...channel.Channel) {
				GinkgoHelper()
				seconds, data := make([]int, count), make([]float64, count)
				for i := range count {
					seconds[i], data[i] = first+i, float64(first+i)
				}
				series := make(map[channel.Key]telem.Series, len(channels))
				for _, c := range channels {
					series[c.Key()] = telem.NewSeries(data)
				}
				put(w, seconds, series)
				Expect(w.Close()).To(Succeed())
			}
			w := openGroups(ctx, 1, channel.Keys{ch.Key(), other.Key()})
			clock := w.Clocks()[ch.Key()]
			send(w, 1, ch, other)
			// The group of the older channel keeps the clock, so ch moves to a new one.
			w = openGroups(
				ctx,
				count+1,
				channel.Keys{other.Key()},
				channel.Keys{ch.Key()},
			)
			Expect(w.Clocks()[ch.Key()]).ToNot(Equal(clock))
			send(w, count+1, ch)
			sent := newSentConn(conn)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{Conn: sent})
			tr := telem.TimeRange{Start: at(0), End: at(2*count + 1)}
			Expect(e.Upload(ctx, tr, nil)).To(Succeed())
			want := make([]telem.TimeStamp, 2*count)
			for i := range want {
				want[i] = at(i + 1)
			}
			Expect(sent.times(ch)).To(Equal(want))
			Expect(rec.samples()).To(BeEquivalentTo(2 * count))
		})

		It("Should send each sample once when a read holds part of the data",
			func(ctx SpecContext) {
				a, b := free(ctx), free(ctx)
				w := openGroups(ctx, 1, channel.Keys{a.Key(), b.Key()})
				put(w, []int{1, 2, 3}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0, 2.0, 3.0),
					b.Key(): telem.NewSeriesV(10.0, 20.0, 30.0),
				})
				Expect(w.Close()).To(Succeed())
				// b has no sample at 4 s and 5 s.
				w = openGroups(ctx, 4, channel.Keys{a.Key()})
				put(w, []int{4, 5}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(4.0, 5.0),
				})
				Expect(w.Close()).To(Succeed())
				w = openGroups(ctx, 6, channel.Keys{a.Key(), b.Key()})
				put(w, []int{6, 7}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(6.0, 7.0),
					b.Key(): telem.NewSeriesV(60.0, 70.0),
				})
				Expect(w.Close()).To(Succeed())
				e := open(ctx, channel.Keys{a.Key(), b.Key()}, ingest.Config{
					ChunkSize: 2,
				})
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(points(a)()).To(Equal([]fake.Point{
					point(at(1), 1.0),
					point(at(2), 2.0),
					point(at(3), 3.0),
					point(at(4), 4.0),
					point(at(5), 5.0),
					point(at(6), 6.0),
					point(at(7), 7.0),
				}))
				Expect(points(b)()).To(Equal([]fake.Point{
					point(at(1), 10.0),
					point(at(2), 20.0),
					point(at(3), 30.0),
					point(at(6), 60.0),
					point(at(7), 70.0),
				}))
				Expect(rec.samples()).To(BeEquivalentTo(12))
				Expect(server.Invalid()).To(BeEmpty())
			})

		It("Should send each sample once when the channels have different rates",
			func(ctx SpecContext) {
				fast, beside, slow := free(ctx), free(ctx), free(ctx)
				w := openGroups(
					ctx,
					1,
					channel.Keys{fast.Key(), beside.Key()},
					channel.Keys{slow.Key()},
				)
				var fastPoints, slowPoints []fake.Point
				for i := 1; i <= 40; i++ {
					sample := telem.NewSeriesV(float64(i))
					put(w, []int{i}, map[channel.Key]telem.Series{
						fast.Key():   sample,
						beside.Key(): sample,
					})
					fastPoints = append(fastPoints, point(at(i), float64(i)))
					if i%10 == 0 {
						put(w, []int{i}, map[channel.Key]telem.Series{
							slow.Key(): sample,
						})
						slowPoints = append(slowPoints, point(at(i), float64(i)))
					}
				}
				Expect(w.Close()).To(Succeed())
				e := open(
					ctx,
					channel.Keys{fast.Key(), beside.Key(), slow.Key()},
					ingest.Config{ChunkSize: 3},
				)
				Expect(e.Upload(ctx, all, nil)).To(Succeed())
				Expect(points(fast)()).To(Equal(fastPoints))
				Expect(points(beside)()).To(Equal(fastPoints))
				Expect(points(slow)()).To(Equal(slowPoints))
				Expect(rec.samples()).To(BeEquivalentTo(84))
				Expect(server.Invalid()).To(BeEmpty())
			})

		It("Should start each channel at its own position", func(ctx SpecContext) {
			a, b := free(ctx), free(ctx)
			w := openGroups(ctx, 1, channel.Keys{a.Key(), b.Key()})
			put(w, []int{1, 2, 3}, map[channel.Key]telem.Series{
				a.Key(): telem.NewSeriesV(1.0, 2.0, 3.0),
				b.Key(): telem.NewSeriesV(10.0, 20.0, 30.0),
			})
			Expect(w.Close()).To(Succeed())
			e := open(ctx, channel.Keys{a.Key(), b.Key()})
			Expect(e.Upload(ctx, all, ingest.Positions{
				a.Key(): at(2) + 1,
				b.Key(): at(1) + 1,
			})).To(Succeed())
			Expect(points(a)()).To(Equal([]fake.Point{point(at(3), 3.0)}))
			Expect(points(b)()).To(Equal([]fake.Point{
				point(at(2), 20.0),
				point(at(3), 30.0),
			}))
			Expect(rec.samples()).To(BeEquivalentTo(3))
		})

		It(
			"Should send samples on new clocks once, from the position of each channel",
			func(ctx SpecContext) {
				a, b := free(ctx), free(ctx)
				w := openGroups(ctx, 1, channel.Keys{a.Key(), b.Key()})
				first := w.Clocks()[b.Key()]
				put(w, []int{1, 2, 3}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0, 2.0, 3.0),
					b.Key(): telem.NewSeriesV(10.0, 20.0, 30.0),
				})
				Expect(w.Close()).To(Succeed())
				w = openGroups(ctx, 4, channel.Keys{a.Key()}, channel.Keys{b.Key()})
				Expect([]channel.Key{w.Clocks()[a.Key()], w.Clocks()[b.Key()]}).
					ToNot(HaveEach(first))
				put(w, []int{4, 6}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(4.0, 6.0),
				})
				put(w, []int{5}, map[channel.Key]telem.Series{
					b.Key(): telem.NewSeriesV(50.0),
				})
				e := open(ctx, channel.Keys{a.Key(), b.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{
					a.Key(): at(2) + 1,
					b.Key(): at(2) + 1,
				})
				live()
				put(w, []int{7}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(7.0),
				})
				Expect(w.Close()).To(Succeed())
				Eventually(points(a)).Should(Equal([]fake.Point{
					point(at(3), 3.0),
					point(at(4), 4.0),
					point(at(6), 6.0),
					point(at(7), 7.0),
				}))
				Eventually(points(b)).Should(Equal([]fake.Point{
					point(at(3), 30.0),
					point(at(5), 50.0),
				}))
				Expect(stop()).To(Succeed())
				Expect(rec.samples()).To(BeEquivalentTo(6))
				Expect(rec.last().Positions).To(Equal(ingest.Positions{
					a.Key(): at(7) + 1,
					b.Key(): at(5) + 1,
				}))
				Expect(server.FlowNames("stand")).To(ConsistOf(a.Handle, b.Handle))
			},
		)

		Describe("Stream", func() {
			// openStream opens an engine for channels that checks its progress often.
			openStream := func(
				ctx context.Context,
				channels ...channel.Channel,
			) *ingest.Engine {
				GinkgoHelper()
				keys := make(channel.Keys, len(channels))
				for i, ch := range channels {
					keys[i] = ch.Key()
				}
				return open(ctx, keys, ingest.Config{
					CheckpointInterval: 50 * telem.Millisecond,
				})
			}

			// openProbe returns a channel whose samples storage never holds, and a
			// function that writes it until the engine sends one of its samples. The
			// engine is live by then.
			openProbe := func(ctx context.Context) (
				channel.Channel,
				func(sent *sentConn),
			) {
				GinkgoHelper()
				probe := free(ctx)
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{probe.Key()},
					Mode:           framer.WriterModeStreamOnly,
					Start:          at(100),
					ControlSubject: testSubject,
					Sync:           new(true),
				}))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				second := 100
				return probe, func(sent *sentConn) {
					GinkgoHelper()
					before := len(sent.times(probe))
					Eventually(func() int {
						put(w, []int{second}, map[channel.Key]telem.Series{
							probe.Key(): telem.NewSeriesV(0.0),
						})
						second++
						return len(sent.times(probe))
					}).Should(BeNumerically(">", before))
				}
			}

			It("Should send live samples, and samples on a new clock", func(
				ctx SpecContext,
			) {
				a, b := free(ctx), free(ctx)
				probe, waitLive := openProbe(ctx)
				w := openGroups(ctx, 1, channel.Keys{a.Key(), b.Key()})
				put(w, []int{1}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(1.0),
					b.Key(): telem.NewSeriesV(10.0),
				})
				cfg, sent := liveConfig()
				e := open(ctx, channel.Keys{a.Key(), b.Key(), probe.Key()}, cfg)
				stop := stream(ctx, e, ingest.Positions{
					a.Key():     at(0),
					b.Key():     at(0),
					probe.Key(): at(0),
				})
				waitLive(sent)
				timesOf := func(ch channel.Channel) func() []telem.TimeStamp {
					return func() []telem.TimeStamp { return sent.times(ch) }
				}
				Expect(timesOf(a)()).To(Equal([]telem.TimeStamp{at(1)}))
				Expect(timesOf(b)()).To(Equal([]telem.TimeStamp{at(1)}))
				first := w.Clocks()[b.Key()]
				put(w, []int{2}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(2.0),
					b.Key(): telem.NewSeriesV(20.0),
				})
				Eventually(timesOf(a)).Should(Equal([]telem.TimeStamp{at(1), at(2)}))
				Eventually(timesOf(b)).Should(Equal([]telem.TimeStamp{at(1), at(2)}))
				Expect(w.Close()).To(Succeed())
				w = openGroups(ctx, 3, channel.Keys{a.Key()}, channel.Keys{b.Key()})
				Expect([]channel.Key{w.Clocks()[a.Key()], w.Clocks()[b.Key()]}).
					ToNot(HaveEach(first))
				put(w, []int{3, 5}, map[channel.Key]telem.Series{
					a.Key(): telem.NewSeriesV(3.0, 5.0),
				})
				put(w, []int{4}, map[channel.Key]telem.Series{
					b.Key(): telem.NewSeriesV(40.0),
				})
				Eventually(timesOf(a)).Should(Equal(
					[]telem.TimeStamp{at(1), at(2), at(3), at(5)},
				))
				Eventually(timesOf(b)).Should(Equal(
					[]telem.TimeStamp{at(1), at(2), at(4)},
				))
				Expect(w.Close()).To(Succeed())
				Expect(stop()).To(Succeed())
				Expect(points(a)()).To(Equal([]fake.Point{
					point(at(1), 1.0),
					point(at(2), 2.0),
					point(at(3), 3.0),
					point(at(5), 5.0),
				}))
				Expect(points(b)()).To(Equal([]fake.Point{
					point(at(1), 10.0),
					point(at(2), 20.0),
					point(at(4), 40.0),
				}))
				Expect(server.Invalid()).To(BeEmpty())
			})

			DescribeTable("Should send each live sample in the unit", func(
				ctx SpecContext,
				unit channel.UnitKey,
			) {
				ch := channel.Channel{
					Handle:   "units_" + uuid.New().String()[:8],
					DataType: telem.Float64T,
					Units: map[channel.UnitKey]string{
						channel.UnlabeledUnit: "kPa",
						40000:                 "bar",
						50000:                 "",
					},
					Unit: unit,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				probe, waitLive := openProbe(ctx)
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{ch.Key()},
					Units:            map[channel.Key]string{ch.Key(): "bar"},
					Start:            at(1),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(true),
					Sync:             new(true),
				}))
				put(w, []int{1}, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeriesV(2.0),
				})
				cfg, sent := liveConfig()
				stop := stream(
					ctx,
					open(ctx, channel.Keys{ch.Key(), probe.Key()}, cfg),
					ingest.Positions{ch.Key(): at(0), probe.Key(): at(0)},
				)
				waitLive(sent)
				put(w, []int{2}, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeriesV(3.0),
				})
				Eventually(func() []telem.TimeStamp { return sent.times(ch) }).
					Should(Equal([]telem.TimeStamp{at(1), at(2)}))
				Expect(w.Close()).To(Succeed())
				Expect(stop()).To(Succeed())
				Expect(points(ch)()).To(Equal([]fake.Point{
					point(at(1), 200.0),
					point(at(2), 300.0),
				}))
			},
				Entry("of its channel", channel.UnlabeledUnit),
				Entry("that its channel had first", channel.UnitKey(50000)),
			)

			It("Should send the samples that only storage holds before a live one",
				func(ctx SpecContext) {
					ch := free(ctx)
					probe, waitLive := openProbe(ctx)
					cfg, sent := liveConfig()
					keys := channel.Keys{ch.Key(), probe.Key()}
					stop := stream(ctx, open(ctx, keys, cfg), ingest.Positions{
						ch.Key():    at(0),
						probe.Key(): at(0),
					})
					waitLive(sent)
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						Mode:           framer.WriterModePersistOnly,
						Start:          at(1),
						ControlSubject: testSubject,
						Sync:           new(true),
					}))
					put(w, []int{1, 2}, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeriesV(1.0, 2.0),
					})
					Expect(w.Close()).To(Succeed())
					w = openGroups(ctx, 3, channel.Keys{ch.Key()})
					put(w, []int{3}, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeriesV(3.0),
					})
					Expect(w.Close()).To(Succeed())
					Eventually(func() []telem.TimeStamp { return sent.times(ch) }).
						Should(Equal([]telem.TimeStamp{at(1), at(2), at(3)}))
					Expect(stop()).To(Succeed())
				})

			It("Should send two samples with one stamp when a batch ends between them",
				func(ctx SpecContext) {
					ch := free(ctx)
					probe, waitLive := openProbe(ctx)
					// Storage refuses a stamp twice on one clock, so only a writer that
					// stores nothing can send one.
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						Mode:           framer.WriterModeStreamOnly,
						Start:          at(1),
						ControlSubject: testSubject,
						Sync:           new(true),
					}))
					DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
					cfg, sent := liveConfig()
					keys := channel.Keys{ch.Key(), probe.Key()}
					stop := stream(ctx, open(ctx, keys, cfg), ingest.Positions{
						ch.Key():    at(0),
						probe.Key(): at(0),
					})
					waitLive(sent)
					// A batch holds 256 requests, so the 256th sample ends the first
					// one.
					const count, batch = 300, 256
					seconds, data := make([]int, count), make([]float64, count)
					want := make([]telem.TimeStamp, count)
					for i := range count {
						seconds[i], data[i] = i+1, float64(i)
						if i >= batch {
							seconds[i] = i
						}
						want[i] = at(seconds[i])
					}
					Expect(want[batch]).To(Equal(want[batch-1]))
					put(w, seconds, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeries(data),
					})
					Eventually(func() []telem.TimeStamp { return sent.times(ch) }).
						Should(Equal(want))
					Expect(stop()).To(Succeed())
				})

			It("Should resume a channel that moved to another clock with no repeat",
				func(ctx SpecContext) {
					a, b := free(ctx), free(ctx)
					w := openGroups(ctx, 1, channel.Keys{a.Key(), b.Key()})
					first := w.Clocks()[b.Key()]
					put(w, []int{1, 2}, map[channel.Key]telem.Series{
						a.Key(): telem.NewSeriesV(1.0, 2.0),
						b.Key(): telem.NewSeriesV(10.0, 20.0),
					})
					Expect(w.Close()).To(Succeed())
					stop := stream(ctx, openStream(ctx, a, b), ingest.Positions{
						a.Key(): at(0),
						b.Key(): at(0),
					})
					Eventually(points(b)).Should(HaveLen(2))
					Expect(stop()).To(Succeed())
					saved := rec.last().Positions
					Expect(saved).To(Equal(ingest.Positions{
						a.Key(): at(2) + 1,
						b.Key(): at(2) + 1,
					}))

					w = openGroups(ctx, 3, channel.Keys{a.Key()}, channel.Keys{b.Key()})
					Expect([]channel.Key{w.Clocks()[a.Key()], w.Clocks()[b.Key()]}).
						ToNot(HaveEach(first))
					put(w, []int{3}, map[channel.Key]telem.Series{
						a.Key(): telem.NewSeriesV(3.0),
					})
					put(w, []int{4}, map[channel.Key]telem.Series{
						b.Key(): telem.NewSeriesV(40.0),
					})
					Expect(w.Close()).To(Succeed())
					stop = stream(ctx, openStream(ctx, a, b), saved)
					Eventually(points(a)).Should(Equal([]fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
						point(at(3), 3.0),
					}))
					Eventually(points(b)).Should(Equal([]fake.Point{
						point(at(1), 10.0),
						point(at(2), 20.0),
						point(at(4), 40.0),
					}))
					Expect(stop()).To(Succeed())
					Expect(rec.samples()).To(BeEquivalentTo(6))
					Expect(rec.last().Positions).To(Equal(ingest.Positions{
						a.Key(): at(3) + 1,
						b.Key(): at(4) + 1,
					}))
				})

			It("Should send each live value at a time of another channel once, also "+
				"across a restart", func(ctx SpecContext) {
				ch, source := free(ctx), free(ctx)
				probe, waitLive := openProbe(ctx)
				clock := openGroups(ctx, 1, channel.Keys{source.Key()})
				DeferCleanup(func() { Expect(clock.Close()).To(Succeed()) })
				put(clock, []int{1, 2}, map[channel.Key]telem.Series{
					source.Key(): telem.NewSeriesV(1.0, 2.0),
				})
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{ch.Key()},
					TimeOf:           source.Key(),
					Start:            at(2),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(true),
					Sync:             new(true),
				}))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				value := func(second int) {
					GinkgoHelper()
					put(w, []int{second}, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeriesV(float64(second)),
					})
				}
				cfg, sent := liveConfig()
				keys := channel.Keys{ch.Key(), probe.Key()}
				stop := stream(ctx, open(ctx, keys, cfg), ingest.Positions{
					ch.Key():    at(0),
					probe.Key(): at(0),
				})
				waitLive(sent)
				value(2)
				put(clock, []int{3, 4}, map[channel.Key]telem.Series{
					source.Key(): telem.NewSeriesV(3.0, 4.0),
				})
				value(3)
				value(4)
				Eventually(func() []telem.TimeStamp { return sent.times(ch) }).
					Should(Equal([]telem.TimeStamp{at(2), at(3), at(4)}))
				Expect(stop()).To(Succeed())
				saved := rec.last().Positions
				Expect(saved).To(HaveKeyWithValue(ch.Key(), at(4)+1))

				stop = stream(ctx, open(ctx, keys, cfg), saved)
				waitLive(sent)
				put(clock, []int{5}, map[channel.Key]telem.Series{
					source.Key(): telem.NewSeriesV(5.0),
				})
				value(5)
				Eventually(func() []telem.TimeStamp { return sent.times(ch) }).
					Should(Equal([]telem.TimeStamp{at(2), at(3), at(4), at(5)}))
				Expect(stop()).To(Succeed())
				Expect(points(ch)()).To(Equal([]fake.Point{
					point(at(2), 2.0),
					point(at(3), 3.0),
					point(at(4), 4.0),
					point(at(5), 5.0),
				}))
			})

			It("Should send a live sample past the position that an older one follows",
				func(ctx SpecContext) {
					ch := free(ctx)
					probe, waitLive := openProbe(ctx)
					// Only a writer that stores nothing can send stamps out of order.
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						Mode:           framer.WriterModeStreamOnly,
						Start:          at(1),
						ControlSubject: testSubject,
						Sync:           new(true),
					}))
					DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
					cfg, sent := liveConfig()
					keys := channel.Keys{ch.Key(), probe.Key()}
					stop := stream(ctx, open(ctx, keys, cfg), ingest.Positions{
						ch.Key():    at(4),
						probe.Key(): at(0),
					})
					waitLive(sent)
					put(w, []int{5, 3}, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeriesV(5.0, 3.0),
					})
					Eventually(func() []telem.TimeStamp { return sent.times(ch) }).
						Should(Equal([]telem.TimeStamp{at(5)}))
					Expect(stop()).To(Succeed())
				})

			DescribeTable(
				"Should go on after a live series that does not convert and holds",
				func(ctx SpecContext, seconds []int, text telem.Series) {
					ch := free(ctx)
					probe, waitLive := openProbe(ctx)
					cfg, sent := liveConfig()
					keys := channel.Keys{ch.Key(), probe.Key()}
					stop := stream(ctx, open(ctx, keys, cfg), ingest.Positions{
						ch.Key():    at(10),
						probe.Key(): at(0),
					})
					waitLive(sent)
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						Start:          at(2),
						ControlSubject: testSubject,
						DataTypes: map[channel.Key]telem.DataType{
							ch.Key(): telem.StringT,
						},
						Sync: new(true),
					}))
					put(w, seconds, map[channel.Key]telem.Series{ch.Key(): text})
					Expect(w.Close()).To(Succeed())
					w = openGroups(ctx, 11, channel.Keys{ch.Key()})
					put(w, []int{11}, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeriesV(11.0),
					})
					Eventually(func() []telem.TimeStamp { return sent.times(ch) }).
						Should(Equal([]telem.TimeStamp{at(11)}))
					Expect(w.Close()).To(Succeed())
					Expect(stop()).To(Succeed())
				},
				Entry("only a sample before the position",
					[]int{2}, telem.NewSeriesV("open")),
				Entry("no sample", nil, telem.Series{DataType: telem.StringT}),
			)

			It(
				"Should not read an active channel again from the position of an idle one",
				func(ctx SpecContext) {
					idle, active := free(ctx), free(ctx)
					w := openGroups(ctx, 1, channel.Keys{idle.Key()})
					put(w, []int{1}, map[channel.Key]telem.Series{
						idle.Key(): telem.NewSeriesV(1.0),
					})
					Expect(w.Close()).To(Succeed())
					// A read of this sample fails, since text does not convert to the
					// type of the channel.
					w = MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{active.Key()},
						Start:          at(2),
						ControlSubject: testSubject,
						DataTypes: map[channel.Key]telem.DataType{
							active.Key(): telem.StringT,
						},
						Sync: new(true),
					}))
					put(w, []int{2}, map[channel.Key]telem.Series{
						active.Key(): telem.NewSeriesV("open"),
					})
					Expect(w.Close()).To(Succeed())

					month := 30 * 24 * 60 * 60
					e := open(
						ctx,
						channel.Keys{idle.Key(), active.Key()},
						ingest.Config{
							CheckpointInterval: 10 * telem.Millisecond,
							TimeRange: telem.TimeRange{
								Start: at(month),
								End:   telem.TimeStampMax,
							},
						},
					)
					stop := stream(ctx, e, ingest.Positions{
						idle.Key():   at(1) + 1,
						active.Key(): at(month),
					})
					live()
					w = openGroups(ctx, month, channel.Keys{active.Key()})
					want := make([]fake.Point, 0, 3)
					for i := range 3 {
						put(w, []int{month + i}, map[channel.Key]telem.Series{
							active.Key(): telem.NewSeriesV(float64(i)),
						})
						want = append(want, point(at(month+i), float64(i)))
						Eventually(points(active)).Should(Equal(want))
						live()
					}
					Expect(w.Close()).To(Succeed())
					Expect(stop()).To(Succeed())
					Expect(rec.retryErrors()).To(BeEmpty())
					Expect(rec.samples()).To(BeEquivalentTo(3))
					Expect(rec.last().Positions).To(Equal(ingest.Positions{
						idle.Key():   at(1) + 1,
						active.Key(): at(month+2) + 1,
					}))
				},
			)
		})
	})

	Describe("SetRun", func() {
		var (
			ch  channel.Channel
			run ingest.Run
		)

		BeforeEach(func(ctx SpecContext) {
			ch = createData(ctx, telem.Float64T)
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
			data := createData(ctx, telem.Float64T)
			write(ctx, []telem.TimeStamp{at(1), at(2)},
				map[channel.Key]telem.Series{data.Key(): telem.NewSeriesV(1.0, 2.0)})
			e := open(ctx, channel.Keys{data.Key()})
			done := make(chan error, 1)
			go func() {
				done <- e.Upload(ctx, telem.TimeRange{Start: at(0), End: at(3)}, nil)
			}()
			id := MustSucceed(e.SetRun(ctx, run))
			Eventually(done).Should(Receive(Succeed()))
			Expect(server.Points("stand", data.Handle)).To(HaveLen(2))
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
			ch := createData(ctx, telem.Float64T)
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
		It("Should send stored samples after the positions, then live samples",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0, 2.0)})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{ch.Key(): at(2)})
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Handle)
				}).Should(Equal([]fake.Point{point(at(2), 2.0)}))
				write(ctx, []telem.TimeStamp{at(3)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0)})
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Handle)
				}).Should(Equal([]fake.Point{
					point(at(2), 2.0),
					point(at(3), 3.0),
				}))
				Expect(stop()).To(Succeed())
				Expect(rec.last().Positions).To(Equal(ingest.Positions{
					ch.Key(): at(3) + 1,
				}))
			})

		It("Should start an index without a position at the current time",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, nil)
				// Stream reads the current time on its own goroutine, so write later.
				later := telem.Now() + telem.SecondTS
				write(ctx, []telem.TimeStamp{later},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(2.0)})
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Handle)
				}).Should(Equal([]fake.Point{point(later, 2.0)}))
				Expect(stop()).To(Succeed())
			})

		It("Should report the latest live position, though an index gets no samples",
			func(ctx SpecContext) {
				idle := createData(ctx, telem.Float64T)
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{idle.Key(), ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{
					idle.Key(): at(0),
					ch.Key():   at(0),
				})
				// A sample written before the live stream opens arrives in a catch-up,
				// where the idle index holds the position back, so write until one
				// arrives live.
				i := 0
				Eventually(func() telem.TimeStamp {
					i++
					write(ctx, []telem.TimeStamp{at(i)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
					return rec.last().Through
				}).Should(BeNumerically(">", at(0)))
				Expect(stop()).To(Succeed())
				last := rec.last()
				Expect(last.Through).To(BeNumerically(">=", last.Positions[ch.Key()]))
				Expect(last.Positions[idle.Key()]).To(Equal(at(0)))
			})

		It("Should report the time it caught up to while it gets no samples",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				start := telem.Now()
				stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
				Eventually(func() telem.TimeStamp { return rec.last().Through }).
					Should(BeNumerically(">", start))
				Expect(stop()).To(Succeed())
				Expect(
					rec.last().Positions,
				).To(Equal(ingest.Positions{ch.Key(): at(0)}))
				Expect(rec.samples()).To(BeZero())
			})

		It("Should send samples that a writer streamed before the live stream opened "+
			"and stored after the catch-up", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:             channel.Keys{ch.Key()},
				Start:            at(1),
				ControlSubject:   testSubject,
				EnableAutoCommit: new(false),
			}))
			Expect(
				MustSucceed(
					w.Write(
						timed(
							w,
							[]telem.TimeStamp{at(1)},
							map[channel.Key]telem.Series{
								ch.Key(): telem.NewSeriesV(1.0),
							},
						),
					),
				),
			).To(BeTrue())
			start := telem.Now()
			stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
			Eventually(func() telem.TimeStamp { return rec.last().Through }).
				Should(BeNumerically(">", start))
			Expect(
				MustSucceed(
					w.Write(
						timed(
							w,
							[]telem.TimeStamp{at(2)},
							map[channel.Key]telem.Series{
								ch.Key(): telem.NewSeriesV(2.0),
							},
						),
					),
				),
			).To(BeTrue())
			written := telem.Now()
			Eventually(func() telem.TimeStamp { return rec.last().Through }).
				Should(BeNumerically(">", written))
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Handle)
			}).Should(Equal([]fake.Point{point(at(1), 1.0), point(at(2), 2.0)}))
			Expect(stop()).To(Succeed())
		})

		It("Should send the live samples of a stream-only writer that started before "+
			"the live stream opened", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			keys := channel.Keys{ch.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          at(1),
				Mode:           framer.WriterModeStreamOnly,
				ControlSubject: testSubject,
			}))
			// The relay sends a frame only to the streamers open when it arrives, so a
			// frame that this streamer receives never reaches the live stream.
			probe := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: true,
			}))
			requests, responses := confluencetestutil.Attach(probe, 1)
			sCtx, cancel := signal.Isolated()
			probe.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(responses.Outlet()).Should(Receive())
			Expect(
				MustSucceed(
					w.Write(
						timed(
							w,
							[]telem.TimeStamp{at(1)},
							map[channel.Key]telem.Series{
								ch.Key(): telem.NewSeriesV(1.0),
							},
						),
					),
				),
			).To(BeTrue())
			Eventually(responses.Outlet()).Should(Receive())
			requests.Close()
			confluence.Drain(responses)
			Expect(signal.NewHardShutdown(sCtx, cancel).Close()).To(Succeed())
			start := telem.Now()
			stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
			Eventually(func() telem.TimeStamp { return rec.last().Through }).
				Should(BeNumerically(">", start))
			Expect(
				MustSucceed(
					w.Write(
						timed(
							w,
							[]telem.TimeStamp{at(2)},
							map[channel.Key]telem.Series{
								ch.Key(): telem.NewSeriesV(2.0),
							},
						),
					),
				),
			).To(BeTrue())
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Handle)
			}).Should(Equal([]fake.Point{point(at(2), 2.0)}))
			Expect(w.Close()).To(Succeed())
			Expect(stop()).To(Succeed())
		})

		It("Should close its live stream when the context ends", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			before := gleak.Goroutines()
			sCtx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- e.Stream(sCtx, ingest.Positions{ch.Key(): at(0)}) }()
			write(ctx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Handle)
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
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				Expect(e.Stream(ctx, ingest.Positions{ch.Key(): at(0)})).
					To(MatchError(query.ErrNotFound))
				Expect(server.Streams()).To(BeZero())
			})

		It("Should return nil when stopped while its live stream fails to open",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(Succeed())
				e.Stop()
				Expect(e.Stream(ctx, ingest.Positions{ch.Key(): at(0)})).
					To(Succeed())
				Expect(server.Streams()).To(BeZero())
			})

		It("Should return nil when stopped while its live stream opens",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				e.Stop()
				Expect(e.Stream(ctx, ingest.Positions{ch.Key(): at(0)})).
					To(Succeed())
				Expect(server.Streams()).To(BeZero())
			})

		It("Should not open its live stream when the context has ended",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()})
				sCtx, cancel := context.WithCancel(ctx)
				cancel()
				Expect(e.Stream(sCtx, ingest.Positions{ch.Key(): at(0)})).
					To(MatchError(context.Canceled))
				Expect(server.Streams()).To(BeZero())
			})

		It("Should confirm what it sent when stopped", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			e := open(ctx, channel.Keys{ch.Key()})
			stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
			write(ctx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			Eventually(server.Received).Should(Equal(1))
			Expect(server.Points("stand", ch.Handle)).To(BeEmpty())
			Expect(stop()).To(Succeed())
			Expect(server.Points("stand", ch.Handle)).To(Equal([]fake.Point{
				point(at(1), 1.0),
			}))
			Expect(rec.last().Positions).To(Equal(ingest.Positions{
				ch.Key(): at(1) + 1,
			}))
		})

		It("Should not report what Sift did not confirm when stopped during a confirm",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: telem.Millisecond,
				})
				server.Pause()
				server.Fail(status.Error(codes.Unavailable, "down"))
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{ch.Key(): at(0)}) }()
				write(ctx, []telem.TimeStamp{at(1)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
				Eventually(server.Streams).Should(Equal(1))
				// Gives the engine time to start waiting for the confirm.
				Consistently(done, 50*time.Millisecond).ShouldNot(Receive())
				e.Stop()
				server.Resume()
				Eventually(done).Should(Receive())
				// An idle tick may report the start, but never the unconfirmed sample.
				Expect(rec.last().Positions[ch.Key()]).To(Equal(at(0)))
				Expect(server.Points("stand", ch.Handle)).To(BeEmpty())
			})

		It("Should stop within the confirm timeout when Sift stops reading",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				write(ctx, stamps, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeries(make([]float64, count)),
				})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					ConfirmTimeout: 100 * telem.Millisecond,
				})
				server.Pause()
				DeferCleanup(server.Resume)
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{ch.Key(): at(0)}) }()
				Eventually(server.Streams).Should(Equal(1))
				Consistently(done, 200*time.Millisecond).ShouldNot(Receive())
				e.Stop()
				Eventually(done).WithTimeout(2 * time.Second).Should(Receive(
					WithTransform(status.Code, Equal(codes.DeadlineExceeded)),
				))
				Expect(rec.last().Positions[ch.Key()]).To(Equal(at(0)))
			})

		It("Should stop within the stop timeout when Sift stops reading",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				write(ctx, stamps, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeries(make([]float64, count)),
				})
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					StopTimeout: 100 * telem.Millisecond,
				})
				server.Pause()
				DeferCleanup(server.Resume)
				done := make(chan error, 1)
				go func() { done <- e.Stream(ctx, ingest.Positions{ch.Key(): at(0)}) }()
				Eventually(server.Streams).Should(Equal(1))
				Consistently(done, 200*time.Millisecond).ShouldNot(Receive())
				e.Stop()
				Eventually(done).WithTimeout(2 * time.Second).Should(Receive(
					WithTransform(status.Code, Equal(codes.DeadlineExceeded)),
				))
			})

		DescribeTable(
			"Should say that Sift did not confirm when the stop timeout ends",
			func(ctx SpecContext, stall func(chan<- struct{}) grpc.ClientConnInterface) {
				ch := createData(ctx, telem.Float64T)
				write(ctx, []telem.TimeStamp{at(1)}, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeriesV(1.0),
				})
				stalled := make(chan struct{}, 1)
				// Contexts end in a random order, so one stop can miss the error.
				const stops = 10
				for range stops {
					e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
						Conn:        stall(stalled),
						StopTimeout: telem.Millisecond,
					})
					done := make(chan error, 1)
					go func() {
						done <- e.Upload(
							ctx,
							telem.TimeRange{Start: at(0), End: at(2)},
							nil,
						)
					}()
					Eventually(stalled).Should(Receive())
					e.Stop()
					Eventually(done).Should(Receive(
						WithTransform(status.Code, Equal(codes.DeadlineExceeded)),
					))
				}
			},
			Entry("while a stream opens",
				func(stalled chan<- struct{}) grpc.ClientConnInterface {
					return openStallConn{ClientConnInterface: conn, stalled: stalled}
				},
			),
			Entry("while Sift confirms",
				func(stalled chan<- struct{}) grpc.ClientConnInterface {
					return confirmStallConn{ClientConnInterface: conn, stalled: stalled}
				},
			),
		)

		It("Should end at once when ctx ends, whatever the stop timeout",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				const count = 10_000
				stamps := make([]telem.TimeStamp, count)
				for i := range stamps {
					stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
				}
				write(ctx, stamps, map[channel.Key]telem.Series{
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
					done <- e.Stream(runCtx, ingest.Positions{ch.Key(): at(0)})
				}()
				Eventually(server.Streams).Should(Equal(1))
				cancel()
				Eventually(done).WithTimeout(2 * time.Second).Should(Receive(
					MatchError(context.Canceled),
				))
				Expect(rec.last().Positions[ch.Key()]).To(BeNumerically("<=", at(0)))
			})

		It("Should read from storage when it falls behind the live samples",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				server.Pause()
				stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
				const count = 1500
				for i := range count {
					write(ctx, []telem.TimeStamp{at(i + 1)},
						map[channel.Key]telem.Series{
							ch.Key(): telem.NewSeriesV(float64(i)),
						})
				}
				server.Resume()
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Handle)
				}).WithTimeout(10 * time.Second).Should(HaveLen(count))
				Expect(stop()).To(Succeed())
			})

		Describe("Samples missing from the live stream", func() {
			It("Should send a stored frame that the live stream did not carry",
				func(ctx SpecContext) {
					ch := createData(ctx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
					live()
					write(ctx, []telem.TimeStamp{at(1)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
					Eventually(func() []fake.Point {
						return server.Points("stand", ch.Handle)
					}).Should(HaveLen(1))
					keys := channel.Keys{ch.Key()}
					stored := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           keys,
						Start:          at(2),
						Mode:           framer.WriterModePersistOnly,
						ControlSubject: testSubject,
					}))
					Expect(
						MustSucceed(
							stored.Write(
								timed(
									stored,
									[]telem.TimeStamp{at(2)},
									map[channel.Key]telem.Series{
										ch.Key(): telem.NewSeriesV(2.0),
									},
								),
							),
						),
					).To(BeTrue())
					Expect(stored.Close()).To(Succeed())
					write(ctx, []telem.TimeStamp{at(3)},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0)})
					Eventually(func() []fake.Point {
						return server.Points("stand", ch.Handle)
					}).Should(Equal([]fake.Point{
						point(at(1), 1.0),
						point(at(2), 2.0),
						point(at(3), 3.0),
					}))
					Expect(stop()).To(Succeed())
					Expect(server.Invalid()).To(BeEmpty())
				})

			It("Should send every stored value of a channel that a writer takes from "+
				"a writer that has not committed", func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
				live()
				a := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{ch.Key()},
					Start:            at(1),
					ControlSubject:   control.Subject{Name: "a"},
					Authorities:      []control.Authority{100},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
				Expect(MustSucceed(a.Write(timed(
					a,
					[]telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0, 2.0)},
				)))).To(BeTrue())
				b := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          at(3),
					ControlSubject: control.Subject{Name: "b"},
				}))
				Expect(MustSucceed(b.Write(timed(
					b,
					[]telem.TimeStamp{at(3), at(4)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0, 4.0)},
				)))).To(BeTrue())
				Expect(b.Close()).To(Succeed())
				_, authorized := MustSucceed2(a.Commit())
				Expect(authorized).To(BeTrue())
				Expect(a.Close()).To(Succeed())
				Eventually(func() []fake.Point {
					return server.Points("stand", ch.Handle)
				}).Should(Equal([]fake.Point{
					point(at(1), 1.0),
					point(at(2), 2.0),
					point(at(3), 3.0),
					point(at(4), 4.0),
				}))
				Expect(stop()).To(Succeed())
				Expect(rec.samples()).To(BeEquivalentTo(4))
			})

			It("Should send the values that a writer commits after the stream falls "+
				"behind", func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				other := createData(ctx, telem.Float64T)
				e := open(ctx, channel.Keys{ch.Key(), other.Key()}, ingest.Config{
					CheckpointInterval: 10 * telem.Millisecond,
				})
				stop := stream(ctx, e, ingest.Positions{
					ch.Key():    at(0),
					other.Key(): at(0),
				})
				live()
				tick := func(i int) {
					GinkgoHelper()
					write(ctx, []telem.TimeStamp{at(i)},
						map[channel.Key]telem.Series{
							other.Key(): telem.NewSeriesV(float64(i)),
						})
				}
				tick(1)
				tick(2)
				Eventually(func() []fake.Point {
					return server.Points("stand", other.Handle)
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
				Expect(MustSucceed(values.Write(timed(
					values,
					[]telem.TimeStamp{at(1), at(2)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0, 2.0)},
				)))).To(BeTrue())
				_, authorized := MustSucceed2(values.Commit())
				Expect(authorized).To(BeTrue())
				Expect(MustSucceed(values.Write(timed(
					values,
					[]telem.TimeStamp{at(3), at(4)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(3.0, 4.0)},
				)))).To(BeTrue())
				server.Resume()
				chPoints := func() []fake.Point { return server.Points("stand", ch.Handle) }
				Eventually(chPoints).WithTimeout(5 * time.Second).Should(HaveLen(2))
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
				Expect(stop()).To(Succeed())
				Expect(server.Invalid()).To(BeEmpty())
			})

			It("Should return nil when a stop comes just after an attempt fails",
				func(ctx SpecContext) {
					ch := createData(ctx, telem.Float64T)
					var (
						e             *ingest.Engine
						failed, ended atomic.Bool
					)
					e = open(ctx, channel.Keys{ch.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
						OnRetry: func(ctx context.Context, err error) {
							rec.onRetry(ctx, err)
							failed.Store(true)
						},
					})
					stop := stream(errHookCtx{Context: ctx, hook: func() {
						if failed.Load() && !ended.Swap(true) {
							e.Stop()
						}
					}}, e, ingest.Positions{ch.Key(): at(0)})
					live()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
					})).To(Succeed())
					Eventually(ended.Load).Should(BeTrue())
					Expect(stop()).To(Succeed())
					Expect(rec.retryErrors()).To(HaveEach(
						MatchError(query.ErrNotFound),
					))
				})

			Describe("A frame that streamed while the stream caught up", func() {
				const count = 10_000
				var (
					ch     channel.Channel
					keys   channel.Keys
					points func() []fake.Point
				)

				BeforeEach(func(ctx SpecContext) {
					ch = createData(ctx, telem.Float64T)
					keys = channel.Keys{ch.Key()}
					stamps := make([]telem.TimeStamp, count)
					for i := range stamps {
						stamps[i] = at(1) + telem.TimeStamp(i)*telem.MicrosecondTS
					}
					write(ctx, stamps, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeries(make([]float64, count)),
					})
					points = func() []fake.Point {
						return server.Points("stand", ch.Handle)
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
					Expect(
						MustSucceed(
							w.Write(
								timed(
									w,
									[]telem.TimeStamp{at(2)},
									map[channel.Key]telem.Series{
										ch.Key(): telem.NewSeriesV(1.0),
									},
								),
							),
						),
					).To(BeTrue())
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
							ingest.Positions{ch.Key(): at(0)},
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
							ingest.Positions{ch.Key(): at(0)},
						)
						Expect(
							MustSucceed(
								w.Write(
									timed(
										w,
										[]telem.TimeStamp{at(3)},
										map[channel.Key]telem.Series{
											ch.Key(): telem.NewSeriesV(2.0),
										},
									),
								),
							),
						).To(BeTrue())
						Consistently(points).WithTimeout(250 * time.Millisecond).
							Should(HaveLen(count))
						Expect(rec.positions(ch.Key())).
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
					ch := createData(ctx, telem.Float64T)
					e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
						CheckpointInterval: 10 * telem.Millisecond,
					})
					stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
					live()
					first := telem.Now()
					write(ctx, []telem.TimeStamp{first},
						map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
					points := func() []fake.Point { return server.Points("stand", ch.Handle) }
					Eventually(points).Should(Equal([]fake.Point{point(first, 1.0)}))
					behind := first + 10*telem.MillisecondTS
					Eventually(func() telem.TimeStamp {
						return rec.last().Through
					}).Should(BeNumerically(">", behind))
					keys := channel.Keys{ch.Key()}
					stored := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:             keys,
						Start:            behind,
						Mode:             framer.WriterModePersistOnly,
						ControlSubject:   testSubject,
						EnableAutoCommit: new(false),
					}))
					Expect(
						MustSucceed(
							stored.Write(
								timed(
									stored,
									[]telem.TimeStamp{behind},
									map[channel.Key]telem.Series{
										ch.Key(): telem.NewSeriesV(2.0),
									},
								),
							),
						),
					).To(BeTrue())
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
		})

		It("Should retry a temporary failure", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			write(ctx, []telem.TimeStamp{at(1)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(1.0)})
			server.Fail(status.Error(codes.Unavailable, "down"))
			e := open(ctx, channel.Keys{ch.Key()}, ingest.Config{
				CheckpointInterval: 10 * telem.Millisecond,
			})
			stop := stream(ctx, e, ingest.Positions{ch.Key(): at(0)})
			Eventually(func() []fake.Point {
				return server.Points("stand", ch.Handle)
			}).Should(Equal([]fake.Point{point(at(1), 1.0)}))
			Expect(stop()).To(Succeed())
			Expect(rec.retryErrors()).To(HaveExactElements(
				MatchError(ContainSubstring("down")),
			))
		})
	})
})
