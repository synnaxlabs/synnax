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
	"context"
	"fmt"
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
// channels was sent.
type Positions map[channel.Key]telem.TimeStamp

// ChannelPositions maps each data channel to the time before which every value of the
// channel was sent.
type ChannelPositions map[channel.Key]telem.TimeStamp

// Checkpoint reports what Sift confirmed, and the channels a restart must still send.
type Checkpoint struct {
	// Positions holds, for each index, the time before which Sift confirmed every
	// sample.
	Positions Positions
	// Through is the earliest of Positions. Once Stream sends live samples, it is the
	// latest of Positions and the last time Stream had sent every sample it received,
	// so an idle index or an idle stream does not hold it back.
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
	c.CheckpointInterval = override.Numeric(
		c.CheckpointInterval,
		other.CheckpointInterval,
	)
	c.ConfirmTimeout = override.Numeric(c.ConfirmTimeout, other.ConfirmTimeout)
	c.StopTimeout = override.Numeric(c.StopTimeout, other.StopTimeout)
	c.Retry = c.Retry.Override(other.Retry)
	c.ChunkSize = override.Numeric(c.ChunkSize, other.ChunkSize)
	c.OnCheckpoint = override.Nil(c.OnCheckpoint, other.OnCheckpoint)
	c.OnRetry = override.Nil(c.OnRetry, other.OnRetry)
	c.OnRunRetry = override.Nil(c.OnRunRetry, other.OnRunRetry)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New("sift.ingest")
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

// Engine sends the samples of a fixed set of channels to one Sift asset. An Engine is
// not safe for concurrent use, except that SetRun and UpdateRun may run alongside
// Upload or Stream.
type Engine struct {
	cfg     Config
	flows   []flow
	ingest  ingestv1.IngestServiceClient
	configs ingestionconfigsv2.IngestionConfigServiceClient
	runs    runsv2.RunServiceClient
	// mu guards configID and assetID.
	mu       sync.Mutex
	configID string
	assetID  string
	// confirms counts the checkpoints Sift has confirmed.
	confirms int
}

// New returns an Engine for the channels in cfg. It contacts no Sift server. It
// returns a validation error when a channel is virtual, has no index, or has a data
// type Sift cannot store, and query.ErrNotFound when a channel does not exist.
func New(ctx context.Context, cfgs ...Config) (*Engine, error) {
	cfg, err := config.New(DefaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	flows, err := loadFlows(ctx, cfg.DB, cfg.Channel, cfg.Keys)
	if err != nil {
		return nil, err
	}
	return &Engine{
		cfg:     cfg,
		flows:   flows,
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
	_, err := loadFlows(ctx, db, channels, keys)
	return err
}

func loadFlows(
	ctx context.Context,
	db *gorp.DB,
	svc *channel.Service,
	keys channel.Keys,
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
	return buildFlows(channels, indexes)
}

// Indexes returns the keys of the index channels the engine tracks positions for.
func (e *Engine) Indexes() channel.Keys {
	keys := make(channel.Keys, len(e.flows))
	for i, f := range e.flows {
		keys[i] = f.index.Key()
	}
	return keys
}

// Upload sends the stored samples in tr. Each index starts at its position in from,
// or at the start of tr when from has none. Upload returns nil once Sift confirms
// every sample, and retries temporary failures from the last confirmed positions.
//
// runCtx must be a child of ctx. When runCtx ends first, Upload waits on ctx for Sift
// to confirm what it sent, and returns runCtx.Err(). The ingest stream lives on ctx,
// so ending ctx ends the upload at once.
func (e *Engine) Upload(
	ctx, runCtx context.Context,
	tr telem.TimeRange,
	from Positions,
) error {
	p := e.newProgress(e.positions(from, tr.Start), nil)
	return e.retry(ctx, runCtx, p, func(a *attempt) error {
		for _, f := range e.flows {
			key := f.index.Key()
			if a.sent[key] >= tr.End {
				continue
			}
			if err := e.read(
				runCtx,
				f,
				f.channels,
				telem.TimeRange{Start: a.sent[key], End: tr.End},
				func(fr framer.Frame) error {
					if err := a.send(ctx, runCtx, f, fr); err != nil {
						return err
					}
					return a.maybeCheckpoint(ctx, runCtx)
				},
			); err != nil {
				return err
			}
			a.sent[key] = tr.End
		}
		return a.checkpoint(ctx, runCtx, true)
	})
}

// Stream sends the stored samples from the positions in from, then each sample as it
// is written, until runCtx ends. An index with no position starts at the current
// time. Stream also sends the stored values of each channel in behind, from its
// position to the position of its index. Stream retries temporary failures from the
// last confirmed positions. When runCtx ends it waits for Sift to confirm what it sent
// and returns nil, or the error of that confirm or of OnCheckpoint.
//
// runCtx must be a child of ctx. Stream stops when runCtx ends, then confirms and
// reports on ctx. The ingest stream lives on ctx, so ending ctx ends Stream at once.
func (e *Engine) Stream(
	ctx, runCtx context.Context,
	from Positions,
	behind ChannelPositions,
) error {
	p := e.newProgress(e.positions(from, telem.Now()), behind)
	// Every attempt shares one streamer, so that it also marks the channels written
	// without their index between attempts.
	l := &live{engine: e, dropped: make(marks)}
	err := l.open(runCtx)
	if err == nil {
		err = e.retry(ctx, runCtx, p, func(a *attempt) error {
			return e.stream(ctx, runCtx, a, l)
		})
	}
	if runCtx.Err() != nil && errors.Is(err, runCtx.Err()) {
		err = nil
	}
	err = errors.Combine(err, l.close())
	l.take(p)
	// An attempt that failed, or a stop between attempts, leaves marks unreported.
	return errors.Combine(err, e.report(ctx, p))
}

// stream catches up from storage until a pass is short, then sends live samples until
// runCtx ends.
func (e *Engine) stream(ctx, runCtx context.Context, a *attempt, l *live) (err error) {
	if err = l.open(runCtx); err != nil {
		return err
	}
	var frames <-chan framer.Frame
	defer func() { l.drop(a.progress, frames) }()
	if err = e.catchUpUntilShort(ctx, runCtx, a, l); err != nil {
		return err
	}
	frames = l.forward(a.progress)
	if err = e.catchUp(ctx, runCtx, a, l); err != nil {
		return err
	}
	a.live = true
	ticker := time.NewTicker(e.cfg.CheckpointInterval.Duration())
	defer ticker.Stop()
	for {
		select {
		case <-runCtx.Done():
			return runCtx.Err()
		case <-ticker.C:
			if len(frames) == 0 {
				a.idle = telem.Now()
			}
			if err = a.checkpoint(ctx, runCtx, false); err != nil {
				return err
			}
		case fr, ok := <-frames:
			if !ok {
				return a.fallBehind(ctx, runCtx, l.err())
			}
			if err = e.sendFrame(ctx, runCtx, a, fr); err != nil {
				return err
			}
		}
	}
}

// catchUpUntilShort catches up from storage until a pass takes less than the handoff
// window.
func (e *Engine) catchUpUntilShort(
	ctx, runCtx context.Context,
	a *attempt,
	l *live,
) error {
	for {
		start := time.Now()
		if err := e.catchUp(ctx, runCtx, a, l); err != nil {
			return err
		}
		if time.Since(start) < handoffWindow {
			return nil
		}
	}
}

// sendFrame sends a live frame on every flow, then reports progress and checkpoints
// when one is due.
func (e *Engine) sendFrame(
	ctx, runCtx context.Context,
	a *attempt,
	fr framer.Frame,
) error {
	// Marking every flow first keeps the marks of a frame that fails to send.
	a.mark(e.flows, fr)
	for _, f := range e.flows {
		if err := a.sendLive(ctx, runCtx, f, fr); err != nil {
			return err
		}
	}
	if err := e.report(ctx, a.progress); err != nil {
		return err
	}
	return a.maybeCheckpoint(ctx, runCtx)
}

func (e *Engine) positions(from Positions, start telem.TimeStamp) Positions {
	p := make(Positions, len(e.flows))
	for _, f := range e.flows {
		pos, ok := from[f.index.Key()]
		if !ok {
			pos = start
		}
		p[f.index.Key()] = pos
	}
	return p
}

// catchUp sends the stored samples of every flow from its sent position.
func (e *Engine) catchUp(ctx, runCtx context.Context, a *attempt, l *live) error {
	for _, f := range e.flows {
		if err := e.read(
			runCtx,
			f,
			f.channels,
			telem.TimeRange{Start: a.sent[f.index.Key()], End: telem.TimeStampMax},
			func(fr framer.Frame) error {
				l.take(a.progress)
				// A later value of a marked channel would move the attempt past its
				// earlier ones.
				if a.carriesMarked(f, fr) {
					if err := a.sendMarked(ctx, runCtx, f); err != nil {
						return err
					}
				}
				if err := a.send(ctx, runCtx, f, fr); err != nil {
					return err
				}
				return a.maybeCheckpoint(ctx, runCtx)
			},
		); err != nil {
			return err
		}
	}
	return nil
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
		} else if err = data.Error(); err != nil {
			return err
		}
		if err = fn(fr); err != nil {
			return err
		}
	}
	return nil
}

// timeRange returns the time range from the first to just after the last timestamp in
// series.
func timeRange(series []telem.Series) telem.TimeRange {
	return telem.TimeRange{
		Start: series[0].ValueAt[telem.TimeStamp](0),
		End:   series[len(series)-1].ValueAt[telem.TimeStamp](-1) + 1,
	}
}

// retry runs attempts until one succeeds, runCtx ends, or one fails with an error that
// retrying cannot fix. Each attempt starts from p, which attempts update as Sift
// confirms what they send. When runCtx ends during an attempt, retry confirms what it
// sent on ctx.
func (e *Engine) retry(
	ctx, runCtx context.Context,
	p *progress,
	run func(*attempt) error,
) error {
	brk, err := breaker.NewBreaker(e.cfg.Retry)
	if err != nil {
		return err
	}
	for {
		id, _, err := e.ingestionConfig(runCtx)
		if err == nil {
			a := e.newAttempt(p, id)
			confirms := e.confirms
			err = run(a)
			if err != nil && runCtx.Err() != nil {
				return a.stop(ctx, runCtx)
			}
			a.sender.abort(err)
			if err == nil {
				return nil
			}
			if e.confirms > confirms {
				brk.Reset()
			}
		}
		if runCtx.Err() != nil {
			return runCtx.Err()
		}
		if errors.Is(err, errBehind) {
			e.cfg.L.Debug(
				"reading from storage to catch up",
				zap.String("asset", e.cfg.Asset),
			)
			continue
		}
		permanent, err := classify(err)
		if permanent {
			return err
		}
		e.cfg.OnRetry(ctx, err)
		if !brk.Wait(runCtx) {
			if runCtx.Err() != nil {
				return runCtx.Err()
			}
			return err
		}
	}
}

// newAttempt returns an attempt that sends with the ingestion config id, starting
// from p.
func (e *Engine) newAttempt(p *progress, id string) *attempt {
	return &attempt{
		engine: e,
		sender: sender{
			client:      e.ingest,
			stopTimeout: min(e.cfg.ConfirmTimeout, e.cfg.StopTimeout).Duration(),
		},
		confirmTimeout: e.cfg.ConfirmTimeout.Duration(),
		progress:       p,
		configID:       id,
		sent:           maps.Clone(p.confirmed),
		values:         maps.Clone(p.confirmedValues),
		ends:           make(map[channel.Key]telem.Alignment),
		last:           time.Now(),
	}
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
// Attempts share it.
type progress struct {
	confirmed Positions
	// confirmedValues holds, for each data channel, the time after the last value Sift
	// confirmed.
	confirmedValues map[channel.Key]telem.TimeStamp
	unindexed       marks
	// reported is the Through of the last checkpoint.
	reported telem.TimeStamp
	// unreported is set once a channel is marked, until OnCheckpoint reports it.
	unreported bool
}

// newProgress starts from confirmed, with the channels in behind marked at their
// positions.
func (e *Engine) newProgress(confirmed Positions, behind ChannelPositions) *progress {
	p := &progress{
		confirmed:       confirmed,
		confirmedValues: make(map[channel.Key]telem.TimeStamp),
		unindexed:       make(marks),
	}
	for _, f := range e.flows {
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

// mark marks the channels that fr holds without their index.
func (p *progress) mark(flows []flow, fr framer.Frame) {
	if p.unindexed.markUnindexed(flows, fr) {
		p.unreported = true
	}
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

// marks holds, for each index, the data channels that arrived live without it.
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

// markUnindexed marks the channels of each flow that fr holds without the index of the
// flow, and reports whether it marked a new channel. Their timestamps are only in
// storage.
func (m marks) markUnindexed(flows []flow, fr framer.Frame) bool {
	added := false
	for _, f := range flows {
		if len(fr.Get(f.index.Key()).Series) > 0 {
			continue
		}
		for _, ch := range f.channels {
			if len(fr.Get(ch.Key()).Series) > 0 && m.mark(f.index.Key(), ch.Key()) {
				added = true
			}
		}
	}
	return added
}

// attempt is one try at sending, from the positions Sift last confirmed.
type attempt struct {
	*progress
	engine   *Engine
	sender   sender
	configID string
	// confirmTimeout bounds each confirm.
	confirmTimeout time.Duration
	sent           Positions
	// pending counts the values sent since the last checkpoint.
	pending uint64
	last    time.Time
	// failed is set once a send or a confirm fails, after which Sift confirms nothing
	// more.
	failed bool
	// live is set once the attempt sends live samples.
	live bool
	// idle is the last time a live attempt had sent every sample it received.
	idle telem.TimeStamp
	// ends holds, for each index, the alignment after the last live sample.
	ends map[channel.Key]telem.Alignment
	// values holds, for each data channel, the time after the last value sent.
	values map[channel.Key]telem.TimeStamp
}

func (a *attempt) send(ctx, runCtx context.Context, f flow, fr framer.Frame) error {
	next, err := a.encode(ctx, runCtx, f, fr, a.sent[f.index.Key()])
	a.sent[f.index.Key()] = next
	return err
}

// encode sends the samples of f in fr at or after from on the stream of ctx, and
// returns the timestamp after the last one it read. It sends nothing once runCtx ends.
func (a *attempt) encode(
	ctx, runCtx context.Context,
	f flow,
	fr framer.Frame,
	from telem.TimeStamp,
) (telem.TimeStamp, error) {
	last := make([]telem.TimeStamp, len(f.channels))
	next, n, err := encode(a.configID, f, fr, from, last, func(
		req *ingestv1.IngestWithConfigDataStreamRequest,
	) error {
		if err := runCtx.Err(); err != nil {
			return err
		}
		return a.sender.send(ctx, runCtx, req)
	})
	for i, ts := range last {
		if key := f.channels[i].Key(); ts > a.values[key] {
			a.values[key] = ts
		}
	}
	a.pending += n
	a.failed = err != nil && !errors.Is(err, runCtx.Err())
	return next, err
}

// stop confirms what the attempt sent after runCtx ends, so the next run starts after
// it. It works on ctx and waits at most StopTimeout for Sift. It returns runCtx.Err()
// unless the confirm fails.
func (a *attempt) stop(ctx, runCtx context.Context) error {
	defer a.sender.abort(context.Cause(runCtx))
	if a.failed {
		return runCtx.Err()
	}
	a.confirmTimeout = a.sender.stopTimeout
	// The last sends open a stream that stops StopTimeout after stopCtx ends, so a Sift
	// that stops reading cannot block the stop.
	stopCtx, cancel := context.WithTimeoutCause(
		ctx,
		a.sender.stopTimeout,
		errNotConfirmed,
	)
	defer cancel()
	if err := a.checkpoint(ctx, stopCtx, false); err != nil {
		return err
	}
	return runCtx.Err()
}

func (a *attempt) maybeCheckpoint(ctx, runCtx context.Context) error {
	if time.Since(a.last) < a.engine.cfg.CheckpointInterval.Duration() {
		return nil
	}
	return a.checkpoint(ctx, runCtx, false)
}

// errNotConfirmed is the cause of a confirm that Sift did not answer in time.
var errNotConfirmed = status.Error(
	codes.DeadlineExceeded,
	"Sift did not confirm the data sent",
)

// checkpoint waits for Sift to confirm what the attempt sent, then reports it on ctx.
// Unless always is set, it reports nothing when nothing changed.
func (a *attempt) checkpoint(ctx, runCtx context.Context, always bool) error {
	a.last = time.Now()
	if err := a.sendUnindexed(ctx, runCtx); err != nil {
		return err
	}
	confirmCtx, cancel := context.WithTimeoutCause(
		ctx,
		a.confirmTimeout,
		errNotConfirmed,
	)
	err := a.sender.confirm(confirmCtx)
	cancel()
	if err != nil {
		a.failed = true
		return err
	}
	maps.Copy(a.confirmedValues, a.values)
	if err := a.unmark(runCtx); err != nil {
		return err
	}
	through := a.through()
	if !always && a.pending == 0 && maps.Equal(a.sent, a.confirmed) &&
		through == a.reported {
		return a.engine.report(ctx, a.progress)
	}
	maps.Copy(a.confirmed, a.sent)
	a.engine.confirms++
	cp := Checkpoint{
		Positions: maps.Clone(a.confirmed),
		Through:   through,
		Samples:   a.pending,
		Behind:    a.behind(),
	}
	a.pending = 0
	a.reported = through
	if err := a.engine.cfg.OnCheckpoint(ctx, cp); err != nil {
		return err
	}
	a.unreported = false
	return nil
}

// fallBehind confirms what the attempt sent before it returns err. When err is
// errBehind, every sample sent precedes the first one lost, so the next attempt reads
// from storage without sending any value twice.
func (a *attempt) fallBehind(ctx, runCtx context.Context, err error) error {
	if !errors.Is(err, errBehind) {
		return err
	}
	return errors.Combine(a.checkpoint(ctx, runCtx, false), err)
}

// sendLive sends the samples of f in a live frame. When the frame does not continue the
// last live samples of f, as after a frame the relay dropped or a write the streamer
// missed while it opened, sendLive first sends the stored samples between them.
func (a *attempt) sendLive(
	ctx, runCtx context.Context,
	f flow,
	fr framer.Frame,
) error {
	key := f.index.Key()
	series := fr.Get(key).Series
	if len(series) == 0 {
		return nil
	}
	var gap telem.TimeStamp
	for _, s := range series {
		end, ok := a.ends[key]
		sameDomain := ok && s.Alignment.DomainIndex() == end.DomainIndex()
		if !sameDomain || s.Alignment.SampleIndex() > end.SampleIndex() {
			gap = max(gap, s.ValueAt[telem.TimeStamp](0))
		}
		if next := s.Alignment.AddSamples(uint32(s.Len())); !sameDomain || next > end {
			a.ends[key] = next
		}
	}
	gapped := gap > a.sent[key]
	// A later value of a marked channel would move the attempt past its earlier ones.
	if gapped || a.carriesMarked(f, fr) {
		if err := a.sendMarked(ctx, runCtx, f); err != nil {
			return err
		}
	}
	if gapped {
		if err := a.engine.read(
			runCtx,
			f,
			f.channels,
			telem.TimeRange{Start: a.sent[key], End: gap},
			func(stored framer.Frame) error { return a.send(ctx, runCtx, f, stored) },
		); err != nil {
			return err
		}
	}
	return a.send(ctx, runCtx, f, fr)
}

// carriesMarked reports whether fr holds a value of a marked channel of f.
func (a *attempt) carriesMarked(f flow, fr framer.Frame) bool {
	for key := range a.unindexed[f.index.Key()] {
		if len(fr.Get(key).Series) > 0 {
			return true
		}
	}
	return false
}

// sendUnindexed sends the stored values of the marked channels of every flow.
func (a *attempt) sendUnindexed(ctx, runCtx context.Context) error {
	for _, f := range a.engine.flows {
		if err := a.sendMarked(ctx, runCtx, f); err != nil {
			return err
		}
	}
	return nil
}

// sendMarked sends the stored values of each channel of f that arrived without its
// index, from its last value sent to the index position. It sends no other channel, so
// Sift gets no value twice.
func (a *attempt) sendMarked(ctx, runCtx context.Context, f flow) error {
	keys := a.unindexed[f.index.Key()]
	end := a.sent[f.index.Key()]
	for _, ch := range f.channels {
		start := a.values[ch.Key()]
		if !keys.Contains(ch.Key()) || start >= end {
			continue
		}
		if err := a.engine.read(
			runCtx,
			f,
			[]channel.Channel{ch},
			telem.TimeRange{Start: start, End: end},
			func(fr framer.Frame) error {
				_, err := a.encode(ctx, runCtx, f, fr, start)
				return err
			},
		); err != nil {
			return err
		}
	}
	return nil
}

// unmark clears the mark of each channel that has no stored value at or after the
// position of its index. Call it only once Sift confirmed the values sent.
func (a *attempt) unmark(ctx context.Context) error {
	for index, keys := range a.unindexed {
		for key := range keys {
			found, err := a.engine.stored(ctx, key, a.sent[index])
			if err != nil {
				return err
			}
			if !found {
				keys.Remove(key)
			}
		}
	}
	return nil
}

// stored reports whether storage holds a value of ch at or after ts.
func (e *Engine) stored(
	ctx context.Context,
	ch channel.Key,
	ts telem.TimeStamp,
) (found bool, err error) {
	it, err := e.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:        channel.Keys{ch},
		UntimedKeys: channel.Keys{ch},
		Bounds:      telem.TimeRange{Start: ts, End: telem.TimeStampMax},
	})
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	found = it.SeekFirst() && it.Next(framer.IteratorAutoSpan)
	return found, it.Error()
}

func (a *attempt) through() telem.TimeStamp {
	positions := slices.Collect(maps.Values(a.sent))
	if a.live {
		return max(slices.Max(positions), a.idle)
	}
	return slices.Min(positions)
}

// live holds the frames a streamer receives until the engine sends them. It never
// blocks the streamer. While no attempt forwards frames, and once one falls behind, it
// drops each frame and keeps the marks of its channels that arrived without their
// index.
type live struct {
	engine *Engine
	// shutdown stops the open streamer, and is nil while none is open.
	shutdown func() error
	mu       sync.Mutex
	// frames is nil while live drops frames.
	frames chan framer.Frame
	// behind is set when frames closes because the engine fell behind.
	behind bool
	// closed is set once the streamer closes.
	closed  bool
	dropped marks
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

// forward moves the marks of the dropped frames to p, then sends each frame to the
// returned channel until drop.
func (l *live) forward(p *progress) <-chan framer.Frame {
	l.mu.Lock()
	defer l.mu.Unlock()
	p.merge(l.dropped)
	clear(l.dropped)
	frames := make(chan framer.Frame, liveBuffer)
	l.behind = false
	if l.closed {
		close(frames)
	} else {
		l.frames = frames
	}
	return frames
}

// drop stops sending frames to the channel that forward returned, which may be nil,
// and marks p with the frames left in it and the dropped frames.
func (l *live) drop(p *progress, frames <-chan framer.Frame) {
	l.mu.Lock()
	if l.frames != nil {
		close(l.frames)
		l.frames = nil
	}
	l.mu.Unlock()
	if frames != nil {
		for fr := range frames {
			p.mark(l.engine.flows, fr)
		}
	}
	l.take(p)
}

// take moves the marks of the dropped frames to p.
func (l *live) take(p *progress) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p.merge(l.dropped)
	clear(l.dropped)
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
	l.dropped.markUnindexed(l.engine.flows, fr)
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

// close stops the streamer, if one is open.
func (l *live) close() error {
	if l.shutdown == nil {
		return nil
	}
	err := l.shutdown()
	l.shutdown = nil
	return err
}

// closeStale closes a streamer that closed on its own. It reports whether a streamer
// is still open.
func (l *live) closeStale() (open bool, err error) {
	if l.shutdown == nil {
		return false, nil
	}
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if !closed {
		return true, nil
	}
	return false, l.close()
}

// open opens a streamer on the channels of every flow, unless one is open. It replaces
// a streamer that closed.
func (l *live) open(ctx context.Context) error {
	if open, err := l.closeStale(); open || err != nil {
		return err
	}
	e := l.engine
	keys := make(channel.Keys, 0)
	for _, f := range e.flows {
		keys = append(keys, f.keys()...)
	}
	streamer, err := e.cfg.Framer.NewStreamer(
		ctx,
		framer.StreamerConfig{Keys: keys, SendOpenAck: true},
	)
	if err != nil {
		return err
	}
	requests := confluence.NewStream[framer.StreamerRequest]()
	responses := confluence.NewStream[framer.StreamerResponse](1)
	streamer.InFrom(requests)
	streamer.OutTo(responses)
	sCtx, cancel := signal.Isolated(signal.WithInstrumentation(e.cfg.Instrumentation))
	streamer.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.RecoverWithErrOnPanic(),
	)
	graceful := signal.NewGracefulShutdown(sCtx, cancel)
	shutdown := func() error {
		requests.Close()
		return graceful.Close()
	}
	select {
	case <-ctx.Done():
		cancel()
		return errors.Join(ctx.Err(), shutdown())
	case _, ok := <-responses.Outlet():
		if !ok {
			return errors.Join(
				errors.New("the live stream closed before opening"),
				shutdown(),
			)
		}
	}
	l.mu.Lock()
	l.closed = false
	l.mu.Unlock()
	l.shutdown = shutdown
	sCtx.Go(func(context.Context) error {
		for res := range responses.Outlet() {
			l.receive(res.Frame)
		}
		l.end()
		return nil
	}, signal.RecoverWithErrOnPanic())
	return nil
}
