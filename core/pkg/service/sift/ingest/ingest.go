// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ingest sends channel data to Sift. It reads every sample from the Core's
// storage, so after a Sift outage or a restart it sends again from the last position
// Sift confirmed instead of keeping its own copy.
package ingest

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	ingestv1 "github.com/sift-stack/sift/go/gen/sift/ingest/v1"
	ingestionconfigsv2 "github.com/sift-stack/sift/go/gen/sift/ingestion_configs/v2"
	runsv2 "github.com/sift-stack/sift/go/gen/sift/runs/v2"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Positions maps each index channel to the time before which every sample of its
// channels was sent, and each channel with no index to the time before which every
// sample of it was sent.
type Positions map[channel.Key]telem.TimeStamp

// ChannelPositions maps each data channel to the time before which every value of the
// channel was sent.
type ChannelPositions map[channel.Key]telem.TimeStamp

// Checkpoint reports what Sift confirmed, and the channels a restart must still send.
type Checkpoint struct {
	// Positions holds, for each index and each channel with no index, the time before
	// which Sift confirmed every sample.
	Positions Positions
	// Through is the earliest of Positions. Once Stream sends live samples, it is the
	// latest of Positions and the last time Stream had sent every sample it received,
	// so an idle index, channel, or stream does not hold it back.
	Through telem.TimeStamp
	// Samples is the number of values Sift confirmed since the previous checkpoint.
	Samples uint64
	// Behind holds, for each data channel written without its index whose values Sift
	// has not confirmed, the time before which Sift confirmed every value of it. It is
	// empty while every channel arrives with its index.
	Behind ChannelPositions
}

// Config configures an Engine.
type Config struct {
	alamos.Instrumentation
	// DB reads the channels in Keys and their indexes.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Framer reads the samples sent to Sift.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel resolves the channels in Keys and their indexes.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Conn is the connection to Sift.
	//
	// [REQUIRED]
	Conn grpc.ClientConnInterface
	// Asset is the name of the Sift asset that receives the samples.
	//
	// [REQUIRED]
	Asset string
	// Keys are the channels to send. Index channels in Keys send nothing themselves.
	//
	// [REQUIRED]
	Keys channel.Keys
	// Flow is the name of the Sift flow that carries the channels with no index.
	//
	// [OPTIONAL] - Defaults to the name of the first of those channels, by key.
	Flow string
	// TimeRange holds the stored samples that the engine sends, except the ones that
	// Since and Fills add. Each channel goes to Sift in the one type that holds its
	// declared type and the type of each of these samples of it.
	//
	// [OPTIONAL] - Defaults to every stored sample.
	TimeRange telem.TimeRange
	// Since holds, for a channel or for every channel on an index, a start before
	// TimeRange. It needs each position before TimeRange that Stream gets, as a sample
	// that does not fit the type of its channel ends the stream.
	//
	// [OPTIONAL] - Defaults to none.
	Since map[channel.Key]telem.TimeStamp
	// Fills holds the stored samples that Stream sends though they precede their
	// position. Stream drops the ones Sift confirms before it calls OnCheckpoint.
	//
	// [OPTIONAL] - Defaults to none.
	Fills *Fills
	// CheckpointInterval is how long the engine sends before it waits for Sift to
	// confirm what it sent.
	//
	// [OPTIONAL] - Defaults to 10 s.
	CheckpointInterval telem.TimeSpan
	// ConfirmTimeout is how long the engine waits for Sift to confirm what it sent.
	//
	// [OPTIONAL] - Defaults to 30 s.
	ConfirmTimeout telem.TimeSpan
	// StopTimeout is how long a stopping engine waits for Sift to confirm what it sent,
	// so that it saves how far it got. It is at most ConfirmTimeout.
	//
	// [OPTIONAL] - Defaults to 5 s.
	StopTimeout telem.TimeSpan
	// Retry sets the wait between attempts after a temporary failure.
	//
	// [OPTIONAL] - Defaults to 1 s, doubling to at most 30 s.
	Retry breaker.Config
	// ChunkSize is the most index samples that one read of stored samples holds.
	//
	// [OPTIONAL] - Defaults to 100,000.
	ChunkSize int64
	// Clock times the checkpoints and the reads of each fill.
	//
	// [OPTIONAL] - Defaults to the real clock.
	Clock xtime.Clock
	// OnCheckpoint runs each time Sift confirms what the engine sent. It also runs with
	// Samples 0 when a channel joins Behind, so that a restart still sends its values.
	//
	// [REQUIRED]
	OnCheckpoint func(ctx context.Context, cp Checkpoint) error
	// OnRetry runs after a temporary failure of Upload or Stream, before the engine
	// waits to try again.
	//
	// [OPTIONAL]
	OnRetry func(ctx context.Context, err error)
	// OnRunRetry runs after a temporary failure of SetRun or UpdateRun, before it waits
	// to try again. It must be safe to call concurrently with OnRetry and OnCheckpoint.
	//
	// [OPTIONAL]
	OnRunRetry func(ctx context.Context, err error)
}

var _ config.Config[Config] = Config{}

// DefaultConfig is the default configuration for an Engine.
var DefaultConfig = Config{
	CheckpointInterval: 10 * telem.Second,
	ConfirmTimeout:     30 * telem.Second,
	StopTimeout:        5 * telem.Second,
	Retry: breaker.Config{
		BaseInterval: time.Second,
		Scale:        2,
		MaxInterval:  30 * time.Second,
		MaxRetries:   breaker.InfiniteRetries,
		Clock:        xtime.Real,
	},
	ChunkSize:  100_000,
	Clock:      xtime.Real,
	TimeRange:  telem.TimeRangeMax,
	OnRetry:    func(context.Context, error) {},
	OnRunRetry: func(context.Context, error) {},
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Conn = override.Nil(c.Conn, other.Conn)
	c.Asset = override.String(c.Asset, other.Asset)
	c.Keys = override.Slice(c.Keys, other.Keys)
	c.Flow = override.String(c.Flow, other.Flow)
	c.TimeRange = override.Zero(c.TimeRange, other.TimeRange)
	c.Since = override.If(c.Since, other.Since, len(other.Since) > 0)
	c.Fills = override.Nil(c.Fills, other.Fills)
	c.CheckpointInterval = override.Numeric(
		c.CheckpointInterval,
		other.CheckpointInterval,
	)
	c.ConfirmTimeout = override.Numeric(c.ConfirmTimeout, other.ConfirmTimeout)
	c.StopTimeout = override.Numeric(c.StopTimeout, other.StopTimeout)
	c.Retry = c.Retry.Override(other.Retry)
	c.ChunkSize = override.Numeric(c.ChunkSize, other.ChunkSize)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.OnCheckpoint = override.Nil(c.OnCheckpoint, other.OnCheckpoint)
	c.OnRetry = override.Nil(c.OnRetry, other.OnRetry)
	c.OnRunRetry = override.Nil(c.OnRunRetry, other.OnRunRetry)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("framer", c.Framer)
	v.NotNil("channel", c.Channel)
	v.NotNil("conn", c.Conn)
	v.NotEmptyString("asset", c.Asset)
	v.NotEmptySlice("keys", c.Keys)
	v.Positive("checkpoint_interval", c.CheckpointInterval)
	v.Positive("confirm_timeout", c.ConfirmTimeout)
	v.Positive("stop_timeout", c.StopTimeout)
	v.Positive("chunk_size", c.ChunkSize)
	v.NotNil("clock", c.Clock)
	v.NotNil("on_checkpoint", c.OnCheckpoint)
	v.NotNil("on_retry", c.OnRetry)
	v.NotNil("on_run_retry", c.OnRunRetry)
	return errors.Join(v.Error(), c.Retry.Validate())
}

// handoffWindow is how short a catch-up pass must be before a stream starts reading
// live samples. It keeps the live samples held during the last pass few.
const handoffWindow = time.Second

// liveBuffer is how many live frames a stream holds before it falls back to reading
// from storage.
const liveBuffer = 1024

// errBehind means a stream fell behind its live samples and must read from storage.
var errBehind = errors.New("fell behind the live samples")

// errStopped is the error of an Upload that Stop ended.
var errStopped = errors.Wrap(context.Canceled, "the engine stopped")

// Engine sends the samples of a fixed set of channels to one Sift asset. An Engine is
// not safe for concurrent use, except that SetRun, UpdateRun, and Stop may run during
// Upload or Stream.
type Engine struct {
	cfg     Config
	flows   []flow
	dropped []error
	ingest  ingestv1.IngestServiceClient
	configs ingestionconfigsv2.IngestionConfigServiceClient
	runs    runsv2.RunServiceClient
	// mu guards configID and assetID.
	mu       sync.Mutex
	configID string
	assetID  string
	reading  struct {
		// end ends the ctx of the current untilStop.
		end context.CancelCauseFunc
		// stopped is set once Stop is called.
		stopped bool
		sync.Mutex
	}
}

// New returns an Engine for the channels in cfg. It contacts no Sift server. It
// returns a validation error when a channel is virtual or has a data type Sift cannot
// store, and query.ErrNotFound when a channel does not exist. It leaves out each
// channel whose samples have no one type that Sift can take (Dropped), and returns a
// validation error when it leaves out every channel.
func New(ctx context.Context, cfgs ...Config) (*Engine, error) {
	cfg, err := config.New(DefaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	if cfg.Fills == nil {
		cfg.Fills = NewFills()
	}
	flows, err := loadFlows(ctx, cfg.DB, cfg.Channel, cfg.Keys, cfg.Flow)
	if err != nil {
		return nil, err
	}
	since := make(map[channel.Key]telem.TimeStamp, len(cfg.Since))
	maps.Copy(since, cfg.Since)
	for _, f := range cfg.Fills.All() {
		if s, ok := since[f.Channel]; !ok || f.TimeRange.Start < s {
			since[f.Channel] = f.TimeRange.Start
		}
	}
	flows, dropped, err := widen(ctx, cfg.Channel, flows, cfg.TimeRange, since)
	if err != nil {
		return nil, err
	}
	return &Engine{
		cfg:     cfg,
		flows:   flows,
		dropped: dropped,
		ingest:  ingestv1.NewIngestServiceClient(cfg.Conn),
		configs: ingestionconfigsv2.NewIngestionConfigServiceClient(cfg.Conn),
		runs:    runsv2.NewRunServiceClient(cfg.Conn),
	}, nil
}

// Validate returns the validation error that New returns when Sift cannot take one of
// the channels of keys, query.ErrNotFound when a key has no channel, or nil.
func Validate(
	ctx context.Context,
	db *gorp.DB,
	channels *channel.Service,
	keys channel.Keys,
) error {
	_, err := loadFlows(ctx, db, channels, keys, "")
	return err
}

func loadFlows(
	ctx context.Context,
	db *gorp.DB,
	svc *channel.Service,
	keys channel.Keys,
	name string,
) ([]flow, error) {
	var channels, indexes []channel.Channel
	if err := db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := svc.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&channels).
			Exec(ctx, snap); err != nil {
			return err
		}
		indexKeys := make(set.Set[channel.Key])
		for _, ch := range channels {
			if !ch.IsIndex && ch.Index() != 0 {
				indexKeys.Add(ch.Index())
			}
		}
		if len(indexKeys) == 0 {
			return nil
		}
		return svc.NewRetrieve().
			Where(channel.MatchKeys(indexKeys.Slice()...)).
			Entries(&indexes).
			Exec(ctx, snap)
	}); err != nil {
		return nil, err
	}
	return buildFlows(channels, indexes, name)
}

// Dropped returns a validation error for each channel that the engine leaves out,
// because its samples have no one type that Sift can take.
func (e *Engine) Dropped() []error { return e.dropped }

// PositionKeys returns the keys that the engine tracks positions for: each index, then
// each channel with no index.
func (e *Engine) PositionKeys() channel.Keys {
	keys := make(channel.Keys, 0, len(e.flows))
	for _, f := range e.flows {
		keys = append(keys, f.positionKeys()...)
	}
	return keys
}

// Stop ends the Upload or Stream in progress, and every later one. It does not wait for
// them. The engine reads no more samples, and Sift gets StopTimeout to confirm the
// samples sent.
func (e *Engine) Stop() {
	e.reading.Lock()
	defer e.reading.Unlock()
	e.reading.stopped = true
	if e.reading.end != nil {
		e.reading.end(errStopped)
	}
}

func (e *Engine) stopped() bool {
	e.reading.Lock()
	defer e.reading.Unlock()
	return e.reading.stopped
}

// untilStop returns a child of ctx that Stop ends with errStopped. The caller must end
// the child before the next untilStop.
func (e *Engine) untilStop(
	ctx context.Context,
) (context.Context, context.CancelCauseFunc) {
	ctx, end := context.WithCancelCause(ctx)
	e.reading.Lock()
	defer e.reading.Unlock()
	if e.reading.stopped {
		end(errStopped)
	}
	e.reading.end = end
	return ctx, end
}

// Upload sends the stored samples in tr. Each index and each channel with no index
// starts at its position in from, or at the start of tr when from has none. Upload
// returns nil once Sift confirms every sample, and retries temporary failures from the
// last confirmed positions.
//
// After Stop, Upload waits for Sift to confirm what it sent. It returns an error that
// wraps context.Canceled when samples are left to send, or the error that kept Sift
// from confirming. When ctx ends, Upload ends at once and returns ctx.Err().
func (e *Engine) Upload(ctx context.Context, tr telem.TimeRange, from Positions) error {
	p := e.newProgress(e.positions(from, tr.Start), nil)
	return e.retry(ctx, p, func(ctx context.Context, r *reader) error {
		return r.upload(ctx, tr)
	})
}

// Stream sends the stored samples from the positions in from, then each sample as it
// is written, until Stop. A key of PositionKeys with no position starts at the current
// time. Stream also sends the stored values of each channel in behind, from its
// position to the position of its index, and the samples of Config.Fills. Stream
// retries temporary failures from the last confirmed positions.
//
// After Stop, Stream waits for Sift to confirm what it sent, and returns nil, or the
// error that kept Sift from confirming. When ctx ends, Stream ends at once and returns
// ctx.Err().
func (e *Engine) Stream(
	ctx context.Context,
	from Positions,
	behind ChannelPositions,
) error {
	p := e.newProgress(e.positions(from, telem.Now()), behind)
	// Every attempt shares one streamer, so that it also marks the channels written
	// without their index between attempts. The streamer runs on ctx, as no attempt
	// lives as long as it does.
	l := newLive(e)
	var (
		wg       sync.WaitGroup
		closeErr error
	)
	wg.Go(func() { closeErr = l.run(ctx) })
	err := e.follow(ctx, p, l)
	wg.Wait()
	err = errors.Combine(errors.Skip(err, errStopped), closeErr)
	p.merge(l.take().unsent(p.confirmed, p.confirmedValues))
	// An attempt that failed, or a stop between attempts, leaves marks unreported.
	return errors.Combine(err, e.report(ctx, p))
}

// follow opens the live stream of l, then runs attempts that read from it. It stops l
// when it returns.
func (e *Engine) follow(ctx context.Context, p *progress, l *live) error {
	defer l.stop()
	if err := e.openLive(ctx, l); err != nil {
		return err
	}
	return e.retry(ctx, p, func(ctx context.Context, r *reader) error {
		return r.stream(ctx, l)
	})
}

func (e *Engine) openLive(ctx context.Context, l *live) error {
	ctx, end := e.untilStop(ctx)
	defer end(nil)
	return stopError(ctx, l.ready(ctx))
}

// stopError returns errStopped when err is not nil and Stop ended ctx, and err
// otherwise.
func stopError(ctx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(ctx), errStopped) {
		return errStopped
	}
	return err
}

func (e *Engine) positions(from Positions, start telem.TimeStamp) Positions {
	p := make(Positions, len(e.flows))
	for _, key := range e.PositionKeys() {
		pos, ok := from[key]
		if !ok {
			pos = start
		}
		p[key] = pos
	}
	return p
}

// read calls fn with the stored samples of f in tr, one chunk of the index at a time.
// Each frame holds every sample of channels in the time span of its chunk, so a data
// sample always arrives with its index sample.
func (e *Engine) read(
	ctx context.Context,
	f flow,
	channels []channel.Channel,
	tr telem.TimeRange,
	fn func(framer.Frame) error,
) (err error) {
	idx, err := e.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{f.index.Key()},
		Bounds:    tr,
		ChunkSize: e.cfg.ChunkSize,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, idx.Close()) }()
	keys := channel.KeysFromChannels(channels)
	data, err := e.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:        keys,
		UntimedKeys: keys,
		Bounds:      tr,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, data.Close()) }()
	if !idx.SeekFirst() {
		return nil
	}
	for idx.Next(framer.IteratorAutoSpan) {
		fr := idx.Value()
		span := timeRange(fr.Get(f.index.Key()).Series)
		data.SetBounds(span)
		if data.SeekFirst() && data.Next(span.Span()) {
			fr = fr.Extend(data.Value())
		} else if err := data.Error(); err != nil {
			return err
		}
		if err := fn(fr); err != nil {
			return err
		}
	}
	return nil
}

// timedRead reads the stored samples of one channel with no index.
type timedRead struct {
	it *framer.Iterator
	// through is the time before which it has read every sample of the channel.
	through telem.TimeStamp
}

// openTimed opens a read of the samples of ch in tr.
func (e *Engine) openTimed(
	ctx context.Context,
	ch channel.Channel,
	tr telem.TimeRange,
) (*timedRead, error) {
	it, err := e.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{ch.Key()},
		Bounds:    tr,
		ChunkSize: e.cfg.ChunkSize,
	})
	if err != nil {
		return nil, err
	}
	r := &timedRead{it: it, through: tr.Start}
	if it.SeekFirst() {
		return r, nil
	}
	if err = it.Error(); err != nil {
		return nil, errors.Combine(err, it.Close())
	}
	r.through = tr.End
	return r, nil
}

// readTimed calls fn with the stored samples of channels, which have no index, in tr,
// one chunk at a time. Each frame holds every sample of channels before through that no
// earlier frame held, with the stamps of its clock. A frame can also hold samples that
// an earlier frame held, and samples from through on, which a later frame holds again.
// It holds at most about one chunk of each channel, whatever their rates.
func (e *Engine) readTimed(
	ctx context.Context,
	channels []channel.Channel,
	tr telem.TimeRange,
	fn func(fr keyed, through telem.TimeStamp) error,
) (err error) {
	reads := make([]*timedRead, 0, len(channels))
	defer func() {
		for _, r := range reads {
			err = errors.Combine(err, r.it.Close())
		}
	}()
	for _, ch := range channels {
		r, err := e.openTimed(ctx, ch, tr)
		if err != nil {
			return err
		}
		reads = append(reads, r)
	}
	var (
		data = set.New(channel.KeysFromChannels(channels)...)
		rest = make(keyed)
		sent = tr.Start
	)
	for {
		// The channel that has read the least time holds the others back.
		r := slices.MinFunc(reads, func(a, b *timedRead) int {
			return cmp.Compare(a.through, b.through)
		})
		if r.through > sent {
			if len(rest) > 0 {
				if err := fn(rest, r.through); err != nil {
					return err
				}
				rest = rest.from(r.through, data)
			}
			sent = r.through
		}
		if r.through >= tr.End {
			return nil
		}
		if !r.it.Next(framer.IteratorAutoSpan) {
			if err := r.it.Error(); err != nil {
				return err
			}
			r.through = tr.End
			continue
		}
		for key, series := range newKeyed(r.it.Value()) {
			rest[key] = append(rest[key], series...)
			// The iterator ends a chunk at the stamp of the next sample of the channel.
			if n := len(series); n > 0 && data.Contains(key) {
				r.through = min(tr.End, max(r.through, series[n-1].TimeRange.End))
			}
		}
	}
}

// timeRange returns the time range from the first to just after the last timestamp in
// series.
func timeRange(series []telem.Series) telem.TimeRange {
	return telem.TimeRange{
		Start: series[0].ValueAt[telem.TimeStamp](0),
		End:   series[len(series)-1].ValueAt[telem.TimeStamp](-1) + 1,
	}
}

// retry runs attempts until one succeeds, Stop or ctx ends them, or one fails with an
// error that retrying cannot fix. Each attempt starts from p, which the attempts update
// as Sift confirms what they send.
func (e *Engine) retry(
	ctx context.Context,
	p *progress,
	read func(context.Context, *reader) error,
) error {
	brk, err := breaker.NewBreaker(e.cfg.Retry)
	if err != nil {
		return err
	}
	for {
		confirms := p.confirms
		stopped, err := e.attempt(ctx, p, read)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if stopped {
			return err
		}
		if p.confirms > confirms {
			brk.Reset()
		}
		if errors.Is(err, errBehind) {
			e.cfg.L.Debug(
				"reading from storage to catch up",
				zap.String("asset", e.cfg.Asset),
			)
			continue
		}
		if errors.Is(err, errConversion) || errors.Is(err, errOffClock) {
			return err
		}
		permanent, err := classify(err)
		if permanent {
			return err
		}
		e.cfg.OnRetry(ctx, err)
		if e.backOff(ctx, &brk) {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e.stopped() {
			return errStopped
		}
		return err
	}
}

// backOff waits for the next attempt. It returns false when Stop or ctx ends the wait,
// or when no attempt is left.
func (e *Engine) backOff(ctx context.Context, brk *breaker.Breaker) bool {
	ctx, end := e.untilStop(ctx)
	defer end(nil)
	return brk.Wait(ctx)
}

// attempt runs read, which hands batches to a sender that runs on ctx, so that Sift can
// confirm what was sent after Stop ends the ctx of read. The sender then gets
// StopTimeout. The failure of one side ends the other. The error of the sender wins.
// stopped reports whether Stop came before the attempt ended. Only then can err be the
// result of the stop, so the caller must not read the stop again to judge err.
func (e *Engine) attempt(
	ctx context.Context,
	p *progress,
	read func(context.Context, *reader) error,
) (stopped bool, err error) {
	readCtx, endRead := e.untilStop(ctx)
	defer endRead(nil)
	id, _, err := e.ingestionConfig(readCtx)
	if err != nil {
		if e.stopped() {
			return true, errStopped
		}
		return false, err
	}
	sendCtx, endSend := context.WithCancelCause(ctx)
	defer endSend(nil)
	limit := min(e.cfg.ConfirmTimeout, e.cfg.StopTimeout).Duration()
	release := context.AfterFunc(readCtx, func() {
		time.AfterFunc(limit, func() { endSend(errNotConfirmed) })
	})
	defer release()
	var (
		batches = make(chan batch, batchBuffer)
		r       = newReader(e, p, id, batches)
		s       = newSender(e, p)
		wg      sync.WaitGroup
		sendErr error
	)
	wg.Go(func() {
		if sendErr = s.send(sendCtx, batches); sendErr != nil {
			endRead(sendErr)
		}
	})
	// The reader runs on this goroutine. Its panic ends the sender, then reaches the
	// caller.
	defer wg.Wait()
	err = r.run(readCtx, read)
	wg.Wait()
	p.holds = r.holds
	p.merge(r.marks)
	p.merge(r.fresh)
	for b := range batches {
		p.merge(b.marked)
	}
	stopped = e.stopped()
	if sendErr != nil {
		return stopped, sendErr
	}
	if err != nil && stopped {
		return true, errStopped
	}
	return stopped, err
}

// ingestionConfig returns the IDs of the Sift ingestion config for the engine's flows
// and of its asset, creating the config the first time.
func (e *Engine) ingestionConfig(
	ctx context.Context,
) (configID, assetID string, err error) {
	e.mu.Lock()
	configID, assetID = e.configID, e.assetID
	e.mu.Unlock()
	if configID != "" {
		return configID, assetID, nil
	}
	// Two calls that create the config at once resolve through AlreadyExists.
	key := clientKey(e.cfg.Asset, e.flows)
	find := func() (*ingestionconfigsv2.IngestionConfig, error) {
		res, err := e.configs.ListIngestionConfigs(
			ctx,
			&ingestionconfigsv2.ListIngestionConfigsRequest{
				Filter: fmt.Sprintf("client_key == %q", key),
			},
		)
		if err != nil || len(res.IngestionConfigs) == 0 {
			return nil, err
		}
		return res.IngestionConfigs[0], nil
	}
	cfg, err := find()
	if err != nil {
		return "", "", err
	}
	if cfg == nil {
		flows := make([]*ingestionconfigsv2.FlowConfig, len(e.flows))
		for i, f := range e.flows {
			flows[i] = f.config()
		}
		res, err := e.configs.CreateIngestionConfig(
			ctx,
			&ingestionconfigsv2.CreateIngestionConfigRequest{
				AssetName: e.cfg.Asset,
				Flows:     flows,
				ClientKey: key,
			},
		)
		switch {
		case status.Code(err) == codes.AlreadyExists:
			if cfg, err = find(); err != nil {
				return "", "", err
			}
			if cfg == nil {
				return "", "", errors.New(
					"Sift reported an ingestion config that it does not list",
				)
			}
		case err != nil:
			return "", "", err
		default:
			cfg = res.IngestionConfig
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.configID, e.assetID = cfg.IngestionConfigId, cfg.AssetId
	return e.configID, e.assetID, nil
}

// progress is what Sift confirmed and which channels arrived without their index.
// Attempts share it. Only the sender of an attempt touches it while the attempt runs.
type progress struct {
	confirmed Positions
	// confirmedValues holds, for each data channel, the time after the last value Sift
	// confirmed.
	confirmedValues map[channel.Key]telem.TimeStamp
	unindexed       marks
	// holds holds the holds of the last reader, so that the next attempt keeps them.
	holds map[channel.Key]telem.Alignment
	// reported is the Through of the last checkpoint.
	reported telem.TimeStamp
	// unreported is set once a channel is marked, until OnCheckpoint reports it.
	unreported bool
	// confirms counts the checkpoints Sift confirmed.
	confirms int
}

// newProgress starts from confirmed, with the channels in behind marked at their
// positions. A channel with no index is never behind, since it has its own position.
func (e *Engine) newProgress(confirmed Positions, behind ChannelPositions) *progress {
	p := &progress{
		confirmed:       confirmed,
		confirmedValues: make(map[channel.Key]telem.TimeStamp),
		unindexed:       make(marks),
		holds:           make(map[channel.Key]telem.Alignment),
	}
	for _, f := range e.flows {
		if f.timed() {
			for _, ch := range f.channels {
				p.confirmedValues[ch.Key()] = confirmed[ch.Key()]
			}
			continue
		}
		index := f.index.Key()
		for _, ch := range f.channels {
			p.confirmedValues[ch.Key()] = confirmed[index]
			if pos, ok := behind[ch.Key()]; ok {
				p.confirmedValues[ch.Key()] = pos
				p.unindexed.mark(index, ch.Key())
			}
		}
	}
	return p
}

// merge marks the channels in m.
func (p *progress) merge(m marks) {
	for index, keys := range m {
		for key := range keys {
			if p.unindexed.mark(index, key) {
				p.unreported = true
			}
		}
	}
}

// behind returns the confirmed value position of each marked channel.
func (p *progress) behind() ChannelPositions {
	var b ChannelPositions
	for _, keys := range p.unindexed {
		for key := range keys {
			if b == nil {
				b = make(ChannelPositions)
			}
			b[key] = p.confirmedValues[key]
		}
	}
	return b
}

// report reports the confirmed positions with the marked channels once a channel was
// marked since the last report, so that a restart still sends the values of a channel
// that Sift never confirms.
func (e *Engine) report(ctx context.Context, p *progress) error {
	if !p.unreported {
		return nil
	}
	if err := e.cfg.OnCheckpoint(ctx, Checkpoint{
		Positions: maps.Clone(p.confirmed),
		// The earliest position is the Through of a run that reported nothing.
		Through: max(p.reported, slices.Min(slices.Collect(maps.Values(p.confirmed)))),
		Behind:  p.behind(),
	}); err != nil {
		return err
	}
	p.unreported = false
	return nil
}

// marks holds, for each index, the data channels whose live values only storage can
// send.
type marks map[channel.Key]set.Set[channel.Key]

// mark marks ch for index, and reports whether it was not marked.
func (m marks) mark(index, ch channel.Key) bool {
	if m[index] == nil {
		m[index] = set.New[channel.Key]()
	}
	if m[index].Contains(ch) {
		return false
	}
	m[index].Add(ch)
	return true
}

// arrivals holds, for each index, the stamps of the values of each data channel that
// live frames carried.
type arrivals map[channel.Key]map[channel.Key]arrival

// arrival is the stamps of the values of a data channel in live frames.
type arrival struct {
	// first and last are the earliest and latest stamps of the values.
	first, last telem.TimeStamp
	// end is the alignment after the last value, or zero when every value streamed in
	// the leading domain, before storage held its stamp.
	end telem.Alignment
	// unstamped is set when a frame held a value with no stamp of its index.
	unstamped bool
}

// add adds the values of the channels of each flow that fr holds. A value written
// without its index can arrive with no stamp, or with the stamps that the writer of
// the index streamed before, which the engine may have sent past. It leaves out the
// channels with no index: no position moves past a value of theirs that was not sent,
// so a read from their positions sends it.
func (a arrivals) add(flows []flow, fr keyed) {
	for _, f := range flows {
		if f.timed() {
			continue
		}
		stamps := fr[f.index.Key()]
		for _, ch := range f.channels {
			for _, s := range fr[ch.Key()] {
				if s.Len() == 0 {
					continue
				}
				upper := s.AlignmentBounds().Upper
				first, ok := stampAt(stamps, s.Alignment)
				last, lastOK := stampAt(stamps, upper-1)
				var end telem.Alignment
				if s.Alignment.DomainIndex() < telem.LeadingDomain {
					end = upper
				}
				a.record(f.index.Key(), ch.Key(), arrival{
					first:     first,
					last:      last,
					end:       end,
					unstamped: !ok || !lastOK,
				})
			}
		}
	}
}

// record adds next to the values of ch.
func (a arrivals) record(index, ch channel.Key, next arrival) {
	if a[index] == nil {
		a[index] = make(map[channel.Key]arrival)
	}
	if prev, ok := a[index][ch]; ok {
		next = arrival{
			first:     min(prev.first, next.first),
			last:      max(prev.last, next.last),
			end:       max(prev.end, next.end),
			unstamped: prev.unstamped || next.unstamped,
		}
	}
	a[index][ch] = next
}

// unsent returns the channels whose values only storage can send: those with a value
// with no stamp, and those with a value at or after the time in values after the last
// value of the channel sent and before the position in sent of its index.
func (a arrivals) unsent(
	sent Positions,
	values map[channel.Key]telem.TimeStamp,
) marks {
	m := make(marks)
	for index, channels := range a {
		for ch, v := range channels {
			from := max(v.first, values[ch])
			if v.unstamped || (from < sent[index] && from <= v.last) {
				m.mark(index, ch)
			}
		}
	}
	return m
}

// stampAt returns the stamp at alignment al in stamps, and false when no series of
// stamps holds al.
func stampAt(stamps []telem.Series, al telem.Alignment) (telem.TimeStamp, bool) {
	for _, s := range stamps {
		if s.AlignmentBounds().Contains(al) {
			i := int(al.SampleIndex() - s.Alignment.SampleIndex())
			return s.ValueAt[telem.TimeStamp](i), true
		}
	}
	return 0, false
}

// stored reports whether storage holds a value of ch in tr.
func (e *Engine) stored(
	ctx context.Context,
	ch channel.Key,
	tr telem.TimeRange,
) (found bool, err error) {
	it, err := e.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:        channel.Keys{ch},
		UntimedKeys: channel.Keys{ch},
		Bounds:      tr,
		ChunkSize:   1,
	})
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	found = it.SeekFirst() && it.Next(framer.IteratorAutoSpan)
	return found, it.Error()
}

// storedThrough reports whether the last series of ch in storage reaches the alignment
// end on clock, or on the clock of any series when clock is 0.
func (e *Engine) storedThrough(
	ctx context.Context,
	ch channel.Key,
	clock uint32,
	end telem.Alignment,
) (found bool, err error) {
	it, err := e.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:        channel.Keys{ch},
		UntimedKeys: channel.Keys{ch},
		Bounds:      telem.TimeRangeMax,
		ChunkSize:   1,
	})
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	if it.SeekLast() && it.Prev(framer.IteratorAutoSpan) {
		for _, s := range it.Value().Get(ch).Series {
			found = found || ((clock == 0 || s.Clock == clock) &&
				s.AlignmentBounds().Upper >= end)
		}
	}
	return found, it.Error()
}

// live holds the frames a streamer receives until the engine sends them. It never
// blocks the streamer. While no attempt forwards frames, and once one falls behind, it
// drops each frame and keeps the arrivals of its channels. run owns the streamer.
type live struct {
	engine *Engine
	// opens carries the requests of ready to run.
	opens chan chan opening
	// stopping closes when stop is called.
	stopping chan struct{}
	mu       sync.Mutex
	// frames is nil while live drops frames.
	frames chan framer.Frame
	// behind is set when frames closes because the engine fell behind.
	behind bool
	// closed is set once the streamer closes.
	closed  bool
	dropped arrivals
}

func newLive(e *Engine) *live {
	return &live{
		engine:   e,
		opens:    make(chan chan opening),
		stopping: make(chan struct{}),
		dropped:  make(arrivals),
	}
}

// err returns why the channel that forward returned closed.
func (l *live) err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.behind {
		return errBehind
	}
	return errors.New("the live stream closed unexpectedly")
}

// forward returns the arrivals of the dropped frames, and a channel that receives each
// later frame until drop.
func (l *live) forward() (<-chan framer.Frame, arrivals) {
	l.mu.Lock()
	defer l.mu.Unlock()
	dropped := l.dropped
	l.dropped = make(arrivals)
	frames := make(chan framer.Frame, liveBuffer)
	l.behind = false
	if l.closed {
		close(frames)
	} else {
		l.frames = frames
	}
	return frames, dropped
}

// drop stops sending frames to the channel that forward returned, which may be nil. It
// returns the arrivals of the frames left in it and of the dropped frames.
func (l *live) drop(frames <-chan framer.Frame) arrivals {
	l.mu.Lock()
	if l.frames != nil {
		close(l.frames)
		l.frames = nil
	}
	l.mu.Unlock()
	a := l.take()
	if frames != nil {
		for fr := range frames {
			a.add(l.engine.flows, newKeyed(fr))
		}
	}
	return a
}

// take returns the arrivals of the dropped frames and forgets them.
func (l *live) take() arrivals {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.dropped
	l.dropped = make(arrivals)
	return a
}

func (l *live) receive(fr framer.Frame) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frames != nil {
		select {
		case l.frames <- fr:
			return
		default:
			l.behind = true
			close(l.frames)
			l.frames = nil
		}
	}
	l.dropped.add(l.engine.flows, newKeyed(fr))
}

func (l *live) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.frames != nil {
		close(l.frames)
		l.frames = nil
	}
}

// streamer is one streamer of a live.
type streamer struct {
	requests *confluence.Stream[framer.StreamerRequest]
	routines io.Closer
	// acked closes once the streamer opens or closes.
	acked chan struct{}
}

// close waits for the streamer to exit after it ends its requests. An exit caused by
// the end of the ctx of run is not an error.
func (s *streamer) close() error {
	if s == nil {
		return nil
	}
	s.requests.Close()
	return errors.Skip(s.routines.Close(), context.Canceled)
}

// opening is the reply of run to ready.
type opening struct {
	streamer *streamer
	err      error
}

// ready asks run for a streamer and waits until it opens or closes, or ctx ends. It
// returns the error of the streamer that it replaces, or of the open. It must not be
// called after stop.
func (l *live) ready(ctx context.Context) error {
	opened := make(chan opening)
	l.opens <- opened
	o := <-opened
	if o.err != nil {
		return o.err
	}
	select {
	case <-o.streamer.acked:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stop makes run close the streamer and return.
func (l *live) stop() { close(l.stopping) }

// run serves the requests of ready until stop, then closes the streamer and returns
// its error. The streamer stops when ctx ends.
func (l *live) run(ctx context.Context) error {
	var s *streamer
	for {
		select {
		case <-l.stopping:
			return s.close()
		case opened := <-l.opens:
			var err error
			s, err = l.serve(ctx, s)
			opened <- opening{streamer: s, err: err}
		}
	}
}

// serve returns s while it is open. Otherwise it closes s and opens a new streamer,
// unless s returns an error.
func (l *live) serve(ctx context.Context, s *streamer) (*streamer, error) {
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if s != nil && !closed {
		return s, nil
	}
	if err := s.close(); err != nil {
		return nil, err
	}
	return l.open(ctx)
}

// open starts a streamer on the channels of every flow, without waiting for it to
// open. The streamer stops when ctx ends.
func (l *live) open(ctx context.Context) (*streamer, error) {
	e := l.engine
	keys := make(channel.Keys, 0)
	for _, f := range e.flows {
		keys = append(keys, f.keys()...)
	}
	fs, err := e.cfg.Framer.NewStreamer(
		ctx,
		framer.StreamerConfig{Keys: keys, SendOpenAck: true},
	)
	if err != nil {
		return nil, err
	}
	requests := confluence.NewStream[framer.StreamerRequest]()
	responses := confluence.NewStream[framer.StreamerResponse](1)
	fs.InFrom(requests)
	fs.OutTo(responses)
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(e.cfg.Instrumentation),
	)
	fs.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.RecoverWithErrOnPanic(),
	)
	s := &streamer{
		requests: requests,
		routines: signal.NewGracefulShutdown(sCtx, cancel),
		acked:    make(chan struct{}),
	}
	l.mu.Lock()
	l.closed = false
	l.mu.Unlock()
	sCtx.Go(func(context.Context) error {
		defer l.end()
		// A streamer that closes before its ack fails the attempt as any closed
		// streamer does.
		<-responses.Outlet()
		close(s.acked)
		for res := range responses.Outlet() {
			l.receive(res.Frame)
		}
		return nil
	}, signal.RecoverWithErrOnPanic())
	return s, nil
}
