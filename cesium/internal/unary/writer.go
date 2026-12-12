// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"context"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type WriterConfig struct {
	// Unstored makes the writer claim, stamp, and commit its series and write no byte
	// to disk. It does not check the order of an index series. It writes only at the
	// alignments that its caller gives, and never moves the next position or the end of
	// the domain that it shares with writers that store: a commit ends that domain at
	// the last stored sample that it commits, and with none it leaves the end as it is.
	//
	// [OPTIONAL] - Defaults to false
	Unstored *bool
	// Bounded limits the writer's claim to the time it has committed, so that it can
	// write behind another writer. The writer fails to open when another writer holds
	// its start, and a commit fails when it reaches another claim.
	//
	// [OPTIONAL] - Defaults to false
	Bounded *bool
	// EnableAutoCommit denotes whether each write is committed.
	//
	// [OPTIONAL] - Defaults to True
	EnableAutoCommit *bool
	// Start marks the start of the writer's claim and, unless Writer.SetDomainStart
	// sets another, of the domain it writes. A zero Start means the time the writer
	// opens. A non-zero Start fails the open when stored data holds it.
	//
	// [OPTIONAL]
	Start telem.TimeStamp
	// End is an optional parameter that marks the ending bound of the domain. Defining
	// this parameter will allow the writer to write data to the domain without needing
	// to validate each call to Commit. If this parameter is not defined, Commit must be
	// called with a strictly increasing timestamp.
	//
	// [OPTIONAL]
	End telem.TimeStamp
	// AutoIndexPersistInterval is the frequency at which the changes to index are
	// persisted to the disk.
	//
	// [OPTIONAL] - Defaults to 1s.
	AutoIndexPersistInterval telem.TimeSpan
	// Holder names the writer in the claim.HeldError of a refusal that reaches its
	// claim. The writer never reads it.
	//
	// [OPTIONAL]
	Holder any
}

var (
	_               config.Config[WriterConfig] = WriterConfig{}
	ErrWriterClosed                             = resource.NewClosedError(
		"unary.writer",
	)
	// ErrMisaligned is returned by WriteAtUnless when the domain that the holders of
	// the writer's claim share holds samples, and the series does not start at the
	// domain's next position. It is also returned when the domain holds no samples, and
	// the writer's domain start does not name the first sample of the series.
	ErrMisaligned = errors.New(
		"series does not start at the next position of the domain",
	)
	errUnstoredDerived = errors.New(
		"an unstored writer writes only at an alignment that its caller gives",
	)
)

// Validate implements config.Config.
func (c WriterConfig) Validate() error {
	v := validate.New("unary.writer_config")
	v.NotNil("unstored", c.Unstored)
	v.NotNil("bounded", c.Bounded)
	v.NotNil("enable_auto_commit", c.EnableAutoCommit)
	v.Ternary(
		"end",
		!c.End.IsZero() && c.End.Before(c.Start),
		"end timestamp must be after or equal to start timestamp",
	)
	return v.Error()
}

// Override implements config.Config.
func (c WriterConfig) Override(other WriterConfig) WriterConfig {
	c.Start = override.Zero(c.Start, other.Start)
	c.End = override.Zero(c.End, other.End)
	c.Unstored = override.Nil(c.Unstored, other.Unstored)
	c.Bounded = override.Nil(c.Bounded, other.Bounded)
	c.EnableAutoCommit = override.Nil(c.EnableAutoCommit, other.EnableAutoCommit)
	c.AutoIndexPersistInterval = override.Zero(
		c.AutoIndexPersistInterval,
		other.AutoIndexPersistInterval,
	)
	c.Holder = override.Nil(c.Holder, other.Holder)
	return c
}

func (c WriterConfig) domain() domain.WriterConfig {
	return domain.WriterConfig{
		Start:                    c.Start,
		End:                      c.End,
		EnableAutoCommit:         c.EnableAutoCommit,
		AutoIndexPersistInterval: c.AutoIndexPersistInterval,
	}
}

func (c WriterConfig) claimTimeRange(start telem.TimeStamp) telem.TimeRange {
	if *c.Bounded {
		return start.SpanRange(telem.Nanosecond)
	}
	return start.Range(lo.Ternary(c.End.IsZero(), telem.TimeStampMax, c.End))
}

// sharedWriter is the domain writer that the writers of one claim share, with the state
// that keeps their write positions consistent.
type sharedWriter struct {
	*domain.Writer
	// alignment tracks the position the next write will start at, as a packed domain
	// index (upper 32 bits) and sample index (lower 32 bits). Channels indexed by this
	// one read it to resolve their own alignment, so it is published after every write
	// rather than only at region creation. It is atomic because DB.WriteCursor reads it
	// with no use lock while a holder writes it in Claim.Use.
	alignment atomic.Uint64
	// tracker holds per-domain offset state shared across every Writer of the claim. It
	// is created once when the resource is opened, so that per-sample byte offsets, the
	// cumulative session sample count, and the current domain start stay consistent
	// across writers. Reset on rollover via the domain.Writer's OnRollover hook.
	tracker *offsetTracker
	// highWaterMark is the last stamp that any holder persisted: of its series for an
	// index, and of the index series written beside its series for a data channel.
	highWaterMark telem.TimeStamp
	// origin is the alignment of the first stored sample of the session, so the next
	// stored position of the session is origin plus the tracker's count.
	origin telem.Alignment
	// stamped is the session sample count at the last data write that gave a stamp. The
	// samples past it have a stamp only in the index.
	stamped int64
	// first is the first writer that wrote in the session, and shared is true once
	// another writer wrote in it too.
	first  *Writer
	shared bool
	// sessionStart is the start of the resource's first domain since it last ended one.
	// Commits that resolve their end from the session sample count anchor on it.
	sessionStart telem.TimeStamp
	// alignments reserves the alignment domain of each domain after the first.
	alignments *telem.AlignmentCounter
	// commits counts the commits of the domain writer.
	commits uint64
	// session is the state of the domain that the holders of the claim write now.
	session *session
}

// session is the state of one domain of a shared writer that the holders of its claim
// share. A domain end starts a new session.
type session struct {
	// committed is the count of samples of the domain that a commit holds.
	committed int64
	// ended is true once the domain ended.
	ended bool
}

func (w *sharedWriter) loadAlignment() telem.Alignment {
	return telem.Alignment(w.alignment.Load())
}

func (w *sharedWriter) storeAlignment(a telem.Alignment) {
	w.alignment.Store(uint64(a))
}

func (w *sharedWriter) setStart(start telem.TimeStamp) error {
	if err := w.SetStart(start); err != nil {
		return err
	}
	w.sessionStart = start
	w.tracker.currentStart = start
	return nil
}

func (w *sharedWriter) endDomain(ctx context.Context) error {
	if w.Len() == 0 {
		return nil
	}
	a, err := w.alignments.Next()
	if err != nil {
		return err
	}
	if err = w.Finish(ctx); err != nil {
		return err
	}
	w.tracker.reset()
	w.stamped, w.first, w.shared = 0, nil, false
	w.session.ended = true
	w.session = &session{}
	w.storeAlignment(a)
	return nil
}

type Writer struct {
	claim *claim.Claim[*sharedWriter]
	// idx stores the index of the unaryDB (rate or domain).
	idx *index.Domain
	// wrapError is a function that wraps any error originating from this writer to
	// provide context including the writer's channel key and name.
	wrapError func(error) error
	// Channel stores information about the channel this writer is writing to, including
	// but not limited to density and index.
	Channel channel.Channel
	cfg     WriterConfig
	// domainStart is where the domain starts if this writer persists its first
	// sample. Defaults to cfg.Start, or to the open time when cfg.Start is zero.
	domainStart telem.TimeStamp
	// domainStartStale is true once a write call wrote or skipped its series after
	// domainStart was set, so it no longer names the first sample of the next write.
	domainStartStale bool
	// closed stores whether the writer is closed. Operations like Write and Commit do
	// not succeed on closed writers.
	closed bool
	// wroteAt is the commit count of the shared writer at the writer's last write, or
	// at its commit of the samples before that write.
	wroteAt uint64
	// wrote is the session of the writer's last write. wroteFrom and wroteTo are the
	// sample counts of that session before and after the write, and before is the last
	// stamp of the domain before it.
	wrote     *session
	wroteFrom int64
	wroteTo   int64
	before    telem.TimeStamp
	// appended is true when a write of the writer in the session landed at the next
	// position of the domain in place of its alignment.
	appended bool
}

func (db *DB) OpenWriter(ctx context.Context, cfgs ...WriterConfig) (
	w *Writer,
	err error,
) {
	unpin := db.domain.Pin()
	defer unpin()
	if db.closed.Load() {
		return nil, db.wrapError(ErrDBClosed)
	}
	cfg, err := config.New(WriterConfig{
		Unstored:                 new(false),
		Bounded:                  new(false),
		EnableAutoCommit:         new(true),
		AutoIndexPersistInterval: 1 * telem.Second,
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	start := cfg.Start
	if start.IsZero() {
		start = telem.NewTimeStamp(db.cfg.Clock.Now())
	}
	w = &Writer{
		cfg:         cfg,
		Channel:     db.cfg.Channel,
		idx:         db.index(),
		wrapError:   db.wrapError,
		domainStart: start,
	}
	if w.claim, err = db.claims.Open(
		claim.Config[*sharedWriter]{
			Bounded:   *cfg.Bounded,
			Holder:    cfg.Holder,
			TimeRange: cfg.claimTimeRange(start),
			Open: func() (*sharedWriter, error) {
				a, err := db.leadingAlignment.Next()
				if err != nil {
					return nil, err
				}
				cw := &sharedWriter{
					tracker:      db.resolver.newTracker(),
					sessionStart: start,
					alignments:   db.leadingAlignment,
					session:      &session{},
				}
				cw.storeAlignment(a)
				domainCfg := cfg.domain()
				domainCfg.OnRollover = cw.tracker.rollover
				if cw.Writer, err = db.domain.OpenWriter(ctx, domainCfg); err != nil {
					return nil, err
				}
				return cw, nil
			},
		},
	); err != nil {
		return nil, w.wrapError(err)
	}
	return w, nil
}

// Write writes series to db in a domain that starts at start.
func Write(
	ctx context.Context,
	db *DB,
	start telem.TimeStamp,
	series telem.Series,
) (err error) {
	w, err := db.OpenWriter(ctx, WriterConfig{Start: start})
	if err != nil {
		return db.wrapError(err)
	}
	w.SetDomainStart(start)
	defer func() {
		err = db.wrapError(errors.Combine(err, w.Close()))
	}()
	if _, _, err = w.write(series, 0, 0, derived, nil); err != nil {
		return err
	}
	_, err = w.Commit(ctx)
	return err
}

// WriteUnless validates and writes series, unless skip returns true for the channel. It
// derives the alignment from the channel's own sample position in the current domain,
// so only an index channel of a writer that stores uses it. Data channels and unstored
// writers use WriteAtUnless. It calls a non-nil skip first with no lock and skips at
// once on true, so a writer that skips takes no claim lock. Otherwise it calls skip
// again under the claim's lock, so the decision holds for the write. It returns true
// when it skipped the series.
func (w *Writer) WriteUnless(
	series telem.Series,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	return w.write(series, 0, 0, derived, skip)
}

// WriteAtUnless validates and writes series, unless skip returns true for the channel.
// It stamps series with a, an alignment in the sample space of the channel's index.
// When last is not zero, it is the last stamp of the index series written with series,
// and the domain commits through it. It calls skip as WriteUnless does. It returns the
// alignment of the first sample written, and true when it skipped the series. When the
// shared domain holds samples and a is before its next position in the same alignment
// domain, it writes series at that position, with the alignment of that position. It
// writes nothing and returns ErrMisaligned when a is any other position. When the
// shared domain holds no samples, it starts one only at a domain start set since the
// writer last wrote or skipped a series, or at Start before the writer first does. It
// writes nothing and returns ErrMisaligned otherwise.
func (w *Writer) WriteAtUnless(
	series telem.Series,
	a telem.Alignment,
	last telem.TimeStamp,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	return w.write(series, a, last, aligned, skip)
}

// AppendAtUnless writes series as WriteAtUnless does, but at the next position of the
// shared domain even when a is not that position. The samples of a write past a gap
// read at the wrong stamps, so a caller uses it only when it cannot end the domain at
// the gap.
func (w *Writer) AppendAtUnless(
	series telem.Series,
	a telem.Alignment,
	last telem.TimeStamp,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	return w.write(series, a, last, appended, skip)
}

// RestartAtUnless writes series as WriteAtUnless does, but when the shared domain holds
// samples and a is past its next position, or in another alignment domain, it first
// commits the domain through the stamp of its last sample and ends it, so series starts
// a new domain. When start is not zero, a new domain starts at start in place of the
// start given to SetDomainStart. It holds the claim's lock through all of it, so no
// other holder writes between the steps. It changes nothing and returns an error that
// wraps index.ErrDiscontinuous or domain.ErrRangeNotFound when the index does not stamp
// the last sample of the domain yet, and one that wraps domain.ErrWriteConflict when
// the stamps of series from start overlap the domain. When the writer stored a write
// before and a is in another alignment domain, other holders wrote over those stamps
// since its last write, so it writes series at the next position of the domain in place
// of the error, with the alignment of that position. When g is not nil, readers see the
// commit of the domain only once g publishes or reveals it. An index reveals g before
// it releases the claim's lock.
func (w *Writer) RestartAtUnless(
	ctx context.Context,
	start telem.TimeStamp,
	series telem.Series,
	a telem.Alignment,
	last telem.TimeStamp,
	g *domain.Group,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	skipped, err := w.useUnless(series, g, skip, func(dw *sharedWriter) (err error) {
		if start.IsZero() {
			start = w.domainStart
		}
		if w.pastGap(dw, a) && !w.behind(dw, a) {
			err = w.endDomainBefore(ctx, dw, start, series.Len(), last, g)
			if errors.Is(err, domain.ErrWriteConflict) && w.overtaken(dw, a) {
				a, err = w.writeLocked(dw, series, a, last, derived)
				return err
			}
			if err != nil {
				return err
			}
		}
		if dw.Len() == 0 {
			w.SetDomainStart(start)
		}
		a, err = w.writeLocked(dw, series, a, last, aligned)
		return err
	})
	if err != nil || skipped {
		return 0, skipped, err
	}
	return a, false, nil
}

// endDomainBefore commits the domain of dw through the stamp of its last sample and
// ends it, before a write of n samples from start. It changes nothing and returns an
// error that wraps domain.ErrWriteConflict when the write overlaps the domain. The
// commit is in g. The caller holds the claim's lock.
func (w *Writer) endDomainBefore(
	ctx context.Context,
	dw *sharedWriter,
	start telem.TimeStamp,
	n int64,
	last telem.TimeStamp,
	g *domain.Group,
) error {
	end, err := w.commitEnd(ctx, dw, 0)
	if err != nil {
		return err
	}
	written, err := w.writeRange(ctx, start, n, last)
	if err != nil {
		return err
	}
	if held := dw.sessionStart.Range(end); written.OverlapsWith(held) {
		return domain.NewRangeWriteConflictError(written, held)
	}
	if err = w.commitAt(ctx, dw, end, dw.tracker.count(dw.Writer), g); err != nil {
		return err
	}
	return dw.endDomain(ctx)
}

// placement is where a write stores its series in the shared domain, and which
// alignment it stamps the series with.
type placement uint8

const (
	// aligned stores the series at its alignment, and refuses a gap with ErrMisaligned.
	// It stores a series behind the next position as derived does.
	aligned placement = iota
	// appended stores the series at the next position of the domain, with its
	// alignment.
	appended
	// derived stores the series at the next position of the domain, with the alignment
	// of that position.
	derived
)

func (w *Writer) write(
	series telem.Series,
	a telem.Alignment,
	last telem.TimeStamp,
	p placement,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	if p == derived && *w.cfg.Unstored {
		return 0, false, w.wrapError(errUnstoredDerived)
	}
	skipped, err := w.useUnless(series, nil, skip, func(dw *sharedWriter) (err error) {
		a, err = w.writeLocked(dw, series, a, last, p)
		return err
	})
	if err != nil || skipped {
		return 0, skipped, err
	}
	return a, false, nil
}

// useUnless validates series and calls f in g under the claim's lock, as useIn does,
// unless skip returns true for the channel. It calls a non-nil skip first with no lock
// and skips at once on true, then again under the lock. It returns true when it skipped
// f.
func (w *Writer) useUnless(
	series telem.Series,
	g *domain.Group,
	skip func(channel.Key) bool,
	f func(dw *sharedWriter) error,
) (skipped bool, err error) {
	if w.closed {
		return false, w.wrapError(ErrWriterClosed)
	}
	if err = w.Channel.ValidateSeries(series); err != nil {
		return false, w.wrapError(err)
	}
	if skip != nil && skip(w.Channel.Key) {
		w.domainStartStale = true
		return true, nil
	}
	err = w.useIn(g, func(dw *sharedWriter) error {
		if skipped = skip != nil && skip(w.Channel.Key); skipped {
			return nil
		}
		return f(dw)
	})
	if err == nil {
		w.domainStartStale = true
	}
	return skipped, w.wrapError(err)
}

// useIn calls f, which commits in g, under the claim's lock. An index then reveals g
// before it releases the lock: each holder of the claim finds stamps through the index,
// and a later commit of another holder to the shared domain shows only once g reveals
// the commits of f.
func (w *Writer) useIn(g *domain.Group, f func(dw *sharedWriter) error) error {
	return w.claim.Use(func(dw *sharedWriter) error {
		err := f(dw)
		if g != nil && w.Channel.IsIndex {
			g.Reveal()
		}
		return err
	})
}

// pastGap returns true when the stored domain that the writer shares holds samples and
// a is not its next position.
func (w *Writer) pastGap(dw *sharedWriter, a telem.Alignment) bool {
	return !*w.cfg.Unstored && dw.Len() > 0 && a != dw.loadAlignment()
}

// unplaced returns true when the stored domain that the writer shares holds no samples,
// and the writer's domain start does not name the first sample of the next write.
func (w *Writer) unplaced(dw *sharedWriter) bool {
	return !*w.cfg.Unstored && dw.Len() == 0 && w.domainStartStale
}

// overtaken returns true when the writer stored a write before and a is in another
// alignment domain than the domain of dw, so its count says nothing about the positions
// that other holders wrote since its last write.
func (w *Writer) overtaken(dw *sharedWriter, a telem.Alignment) bool {
	return w.wrote != nil && a.DomainIndex() != dw.loadAlignment().DomainIndex()
}

// behind returns true when the stored domain that the writer shares holds samples and a
// is before its next position in the same alignment domain, as another holder wrote
// there since the writer's last write.
func (w *Writer) behind(dw *sharedWriter, a telem.Alignment) bool {
	next := dw.loadAlignment()
	return !*w.cfg.Unstored && dw.Len() > 0 &&
		a.DomainIndex() == next.DomainIndex() && a < next
}

// startDomain starts the shared domain at the writer's start, with the first sample of
// the session at a, or at the start of the published alignment domain for p derived.
func (w *Writer) startDomain(dw *sharedWriter, a telem.Alignment, p placement) error {
	// Move first, so that no delete can reach the domain setStart checks.
	if err := w.claim.MoveStart(w.domainStart); err != nil {
		return err
	}
	if err := dw.setStart(w.domainStart); err != nil {
		return err
	}
	dw.origin = a
	if p == derived {
		dw.origin = telem.NewAlignment(dw.loadAlignment().DomainIndex(), 0)
	}
	return nil
}

// writeLocked is write for a caller that holds the claim's lock. It returns the
// alignment of the first sample written.
func (w *Writer) writeLocked(
	dw *sharedWriter,
	series telem.Series,
	a telem.Alignment,
	last telem.TimeStamp,
	p placement,
) (telem.Alignment, error) {
	mark, from := dw.highWaterMark, int64(0)
	stored := !*w.cfg.Unstored
	if stored {
		from = dw.tracker.count(dw.Writer)
	}
	if p == aligned && w.behind(dw, a) {
		p = derived
	} else if p == aligned && (w.pastGap(dw, a) || w.unplaced(dw)) {
		return 0, ErrMisaligned
	}
	if w.Channel.IsIndex && stored {
		var err error
		if mark, err = checkOrder(mark, series); err != nil {
			return 0, err
		}
	} else if !w.Channel.IsIndex {
		mark = max(mark, last)
	}
	if stored && dw.Len() == 0 {
		if err := w.startDomain(dw, a, p); err != nil {
			return 0, err
		}
	}
	if p == derived {
		a = dw.origin.AddSamples(uint32(dw.tracker.count(dw.Writer)))
	}
	if !stored {
		w.noteWrite(dw, 0, 0, p)
		return a, nil
	}
	// Publish where the next write lands before this one is on disk, so a channel
	// resolving its alignment against this one reserves the slot after this write
	// instead of colliding with it.
	dw.storeAlignment(a.AddSamples(uint32(series.Len())))
	before := dw.highWaterMark
	baseOffset := uint32(dw.tracker.domainBytes)
	dw.tracker.record(series.Data, baseOffset)
	if _, err := dw.Write(series.Data); err != nil {
		return 0, err
	}
	dw.highWaterMark = mark
	if dw.first == nil {
		dw.first = w
	}
	dw.shared = dw.shared || dw.first != w
	if last != 0 {
		dw.stamped = dw.tracker.count(dw.Writer)
	}
	w.noteWrite(dw, from, before, p)
	return a, nil
}

// noteWrite records a write of the writer in the session of dw at placement p. from is
// the sample count of the session before the write, and before is the last stamp of the
// domain before it. An unstored write gives zero for both.
func (w *Writer) noteWrite(
	dw *sharedWriter,
	from int64,
	before telem.TimeStamp,
	p placement,
) {
	if w.wrote != dw.session {
		w.appended = false
	}
	w.wrote, w.wroteFrom, w.wroteTo, w.before = dw.session, from, from, before
	if !*w.cfg.Unstored {
		w.wroteTo = dw.tracker.count(dw.Writer)
	}
	w.appended = w.appended || p != aligned
	w.wroteAt = dw.commits
}

// SetDomainStart sets where the writer's domain starts, in place of Start. It applies
// at the next persisted write, and only while the domain holds no data. The writer's
// claim moves to the start, unless the writer is bounded and the start comes after the
// claim. The start names the first sample of the next series that the writer writes or
// skips, and no later one.
func (w *Writer) SetDomainStart(start telem.TimeStamp) {
	w.domainStart = start
	w.domainStartStale = false
}

// EndDomainUnless commits the samples of the domain the writer holds that the index
// stamps, then ends the domain and drops the samples past them, unless skip returns
// true for the channel. An index stamps each of its samples. It calls a non-nil skip
// under the claim's lock, so the decision holds for the end. The next persisted write
// starts a new domain in a new alignment domain, at the start given to SetDomainStart.
// EndDomainUnless does nothing when the domain holds no data. It returns true when it
// skipped the end. It ends nothing and returns an error that wraps
// index.ErrDiscontinuous when the end would drop samples of the writer's last write.
// When g is not nil, readers see the commit only once g publishes or reveals it. An
// index reveals g before it releases the claim's lock.
func (w *Writer) EndDomainUnless(
	ctx context.Context,
	g *domain.Group,
	skip func(channel.Key) bool,
) (bool, error) {
	if w.closed {
		return false, w.wrapError(ErrWriterClosed)
	}
	skipped := false
	err := w.useIn(g, func(dw *sharedWriter) error {
		if skip != nil && skip(w.Channel.Key) {
			skipped = true
			return nil
		}
		return w.endStamped(ctx, dw, g)
	})
	return skipped, w.wrapError(err)
}

// endStamped commits, in g, the samples of the domain of dw that the index stamps, then
// ends the domain. The caller holds the claim's lock.
func (w *Writer) endStamped(
	ctx context.Context,
	dw *sharedWriter,
	g *domain.Group,
) error {
	if dw.Len() == 0 {
		return nil
	}
	n := dw.tracker.count(dw.Writer)
	k := n
	if !w.Channel.IsIndex && n > dw.session.committed {
		var err error
		if k, err = w.stampedCount(ctx, dw, n); err != nil {
			return err
		}
	}
	if err := w.checkOwnStamped(dw, max(k, dw.session.committed)); err != nil {
		return err
	}
	if k > dw.session.committed {
		end, err := w.stampedEnd(ctx, dw, n, k)
		if err != nil {
			return err
		}
		if err = w.commitAt(ctx, dw, end, k, g); err != nil {
			return err
		}
	}
	return dw.endDomain(ctx)
}

// stampedCount returns the count of the first samples of the session of dw, of n, that
// the index stamps.
func (w *Writer) stampedCount(
	ctx context.Context,
	dw *sharedWriter,
	n int64,
) (int64, error) {
	approx, err := w.idx.Stamp(ctx, dw.sessionStart, n-1, index.MustBeContinuous)
	switch {
	case err == nil && approx.Exact():
		return n, nil
	case err == nil:
		// The index holds no sample at the start of the session.
		return 0, nil
	case !errors.Is(err, index.ErrDiscontinuous) &&
		!errors.Is(err, domain.ErrRangeNotFound):
		return 0, err
	}
	_, run, err := w.idx.Coverage(ctx, dw.sessionStart.Range(telem.TimeStampMax))
	if err != nil {
		return 0, err
	}
	return min(n, run), nil
}

// stampedPrefix returns the end and the count of a commit of the first samples of the
// session of dw that the index stamps. It returns a zero end when the index stamps none
// of them. The caller holds the claim's lock.
func (w *Writer) stampedPrefix(
	ctx context.Context,
	dw *sharedWriter,
) (telem.TimeStamp, int64, error) {
	n := dw.tracker.count(dw.Writer)
	k, err := w.stampedCount(ctx, dw, n)
	if err != nil || k == 0 {
		return 0, 0, err
	}
	end, err := w.stampedEnd(ctx, dw, n, k)
	return end, k, err
}

// stampedEnd returns the end of a commit of the first k of the n samples of the session
// of dw, which the index stamps. The caller holds the claim's lock.
func (w *Writer) stampedEnd(
	ctx context.Context,
	dw *sharedWriter,
	n int64,
	k int64,
) (telem.TimeStamp, error) {
	if k == n {
		return w.commitEnd(ctx, dw, 0)
	}
	approx, err := w.idx.Stamp(ctx, dw.sessionStart, k-1, index.MustBeContinuous)
	if err != nil {
		return 0, err
	}
	return max(approx.Lower+1, dw.CommitEnd()), nil
}

// checkOwnStamped returns an error that wraps index.ErrDiscontinuous when an end that
// keeps the first kept samples of the session of dw drops samples of the writer's last
// write. Only a write that landed at the next position of the domain in place of its
// alignment can leave samples of the writer with no stamp, so in a build with
// invariants it panics for any other write.
func (w *Writer) checkOwnStamped(dw *sharedWriter, kept int64) error {
	if w.wrote != dw.session || kept >= w.wroteTo {
		return nil
	}
	err := errors.Wrapf(
		index.ErrDiscontinuous,
		"index does not stamp samples %d to %d of the domain that starts at %s, "+
			"which the writer wrote",
		kept,
		w.wroteTo-1,
		dw.sessionStart,
	)
	if invariants.Enabled && !w.appended {
		panic(err)
	}
	return err
}

// checkOrder returns the last timestamp in series, or mark if series is empty. It
// returns a validation error if a timestamp is before mark or before the one that
// precedes it.
func checkOrder(mark telem.TimeStamp, series telem.Series) (telem.TimeStamp, error) {
	for i, ts := range series.Unmarshal[telem.TimeStamp]() {
		if ts < mark {
			return 0, errors.Wrapf(
				validate.ErrValidation,
				"index out of order: timestamp %s at sample %d must not be before %s",
				ts,
				i,
				mark,
			)
		}
		mark = ts
	}
	return mark, nil
}

// Persist writes the index of the channel's domains to disk, so that a reopen of the DB
// sees every commit made before the call.
func (w *Writer) Persist() error {
	if w.closed {
		return w.wrapError(ErrWriterClosed)
	}
	return w.wrapError(w.claim.Resource().Persist())
}

// Commit commits the written series to the database.
func (w *Writer) Commit(ctx context.Context) (telem.TimeStamp, error) {
	if w.closed {
		return 0, w.wrapError(ErrWriterClosed)
	}
	var end telem.TimeStamp
	err := w.claim.Use(func(dw *sharedWriter) error {
		var cErr error
		end, cErr = w.commitTo(ctx, dw, 0, nil)
		return cErr
	})
	if err != nil {
		return 0, w.wrapError(err)
	}
	return end, nil
}

// Wrote reports whether the writer wrote a series.
func (w *Writer) Wrote() bool { return w.wrote != nil }

// stored reports whether the series of the writer's last write is stored through a
// non-zero end. When the domain of the write ended, it is if a commit of the domain
// held the write. Otherwise it is when a commit after the write stored the domain that
// the writer shares with the other holders of its claim, and the domain reaches end or
// starts at or after it.
func (w *Writer) stored(dw *sharedWriter, end telem.TimeStamp) bool {
	if end.IsZero() {
		return false
	}
	if w.wrote != nil && w.wrote.ended {
		return w.endStored()
	}
	return dw.commits > w.wroteAt && (dw.CommitEnd() >= end || !dw.Start.Before(end))
}

// Stored reports whether a commit after the writer's last write stored its series
// through end, as CommitHeldUnless checks before it leaves a commit. It fails when the
// writer is closed.
func (w *Writer) Stored(end telem.TimeStamp) (stored bool, err error) {
	if w.closed {
		return false, w.wrapError(ErrWriterClosed)
	}
	if err = w.claim.Use(func(dw *sharedWriter) error {
		stored = w.stored(dw, end)
		return nil
	}); err != nil {
		return false, w.wrapError(err)
	}
	return stored, nil
}

// ownStored reports whether the writer stores its samples, its last write was in the
// domain of dw, and a commit stored each sample of that write.
func (w *Writer) ownStored(dw *sharedWriter) bool {
	return !*w.cfg.Unstored && w.wrote == dw.session &&
		dw.session.committed >= w.wroteTo
}

// endStored reports whether the domain of the writer's last write ended, and a commit
// of that domain stored the series of the write.
func (w *Writer) endStored() bool {
	return w.wrote != nil && w.wrote.ended && w.wrote.committed >= w.wroteTo
}

// CommitHeldUnless commits the written series with end as the end of the domain, unless
// skip returns true for the channel. The commit ends past the stamp of the last sample
// of the domain when that is after end. For an index, a zero end commits every written
// sample of the domain through the last one. For a data channel, a zero end commits the
// samples that the index stamps through the stamp of the last one, and the leave check
// uses that end. It leaves the commit when the series of the writer's last write is
// stored through a non-zero end: the end of the domain of the write committed it, or a
// commit after the write stored the domain that the writer shares with the other
// holders of its claim, and the domain reaches end or starts at or after it. A data
// channel whose index stamps no sample of the domain also leaves when the end of the
// domain of the write committed it. It checks whether to leave the commit before it
// calls skip, and calls skip under the claim's lock, so the decision holds for the
// commit. When skip holds a data channel at a zero end, a writer whose own samples of
// the domain a commit stored leaves the commit in place of a skip, as the later samples
// of other holders wait for their own commits. When g is not nil, readers see the
// commit only once g publishes or reveals it. An index reveals g before it releases the
// claim's lock. It returns true for left when it leaves the commit, and true for
// skipped when it skips the commit for skip.
func (w *Writer) CommitHeldUnless(
	ctx context.Context,
	end telem.TimeStamp,
	g *domain.Group,
	skip func(channel.Key) bool,
) (left, skipped bool, err error) {
	return w.CommitIndexHeldUnless(ctx, end, g, skip, func() error { return nil })
}

// CommitIndexHeldUnless commits the written series as CommitHeldUnless does, then calls
// then. It does both under the claim's lock, so no holder of the claim writes between
// them. It checks whether to leave the commit before it calls skip, so another holder's
// stored stamps let the data of a group commit while skip holds its index. It calls
// then after a commit or a leave, never after a skip, and returns the error of then as
// it is. then can lock the claims of other channels, so code that holds one of those
// claims must not wait for this one.
func (w *Writer) CommitIndexHeldUnless(
	ctx context.Context,
	end telem.TimeStamp,
	g *domain.Group,
	skip func(channel.Key) bool,
	then func() error,
) (left, skipped bool, err error) {
	if w.closed {
		return false, false, w.wrapError(ErrWriterClosed)
	}
	var thenErr error
	err = w.useIn(g, func(dw *sharedWriter) (err error) {
		var k int64
		prefix := end.IsZero() && !w.Channel.IsIndex
		if prefix {
			if end, k, err = w.stampedPrefix(ctx, dw); err != nil {
				return err
			}
		}
		// A data channel with no stamped sample in dw still leaves when the end of the
		// domain of its last write stored that write.
		left = w.stored(dw, end) || prefix && w.endStored()
		if !left && skip != nil && skip(w.Channel.Key) {
			if left = prefix && w.ownStored(dw); !left {
				skipped = true
				return nil
			}
		}
		if !left {
			switch {
			case !prefix:
				_, err = w.commitTo(ctx, dw, end, g)
			case k > dw.session.committed:
				err = w.commitAt(ctx, dw, end, k, g)
			}
			if err != nil {
				return err
			}
		}
		thenErr = then()
		return nil
	})
	switch {
	case err != nil:
		return false, false, w.wrapError(err)
	case thenErr != nil:
		return false, false, thenErr
	}
	return left, skipped, nil
}

// CommitBeforeLastWriteUnless commits the samples of the shared domain that came before
// the writer's last write, through the stamp before it, then calls then, unless skip
// returns true for the channel. It does both under the claim's lock, so no holder of
// the claim writes between them. It calls a non-nil skip first with no lock and skips
// at once on true. Otherwise it calls skip again under the claim's lock. It returns
// true when it skipped, and returns the error of then as it is. then can lock the
// claims of other channels, so code that holds one of those claims must not wait for
// this one. When g is not nil, readers see the commit only once g publishes or reveals
// it. An index reveals g before it releases the claim's lock.
func (w *Writer) CommitBeforeLastWriteUnless(
	ctx context.Context,
	g *domain.Group,
	skip func(channel.Key) bool,
	then func() error,
) (bool, error) {
	if w.closed {
		return false, w.wrapError(ErrWriterClosed)
	}
	if skip != nil && skip(w.Channel.Key) {
		return true, nil
	}
	var (
		skipped bool
		thenErr error
	)
	err := w.useIn(g, func(dw *sharedWriter) error {
		if skipped = skip != nil && skip(w.Channel.Key); skipped {
			return nil
		}
		if w.wrote == dw.session && w.wroteFrom > dw.session.committed {
			if err := w.commitAt(ctx, dw, w.before+1, w.wroteFrom, g); err != nil {
				return err
			}
			w.wroteAt = dw.commits
		}
		thenErr = then()
		return nil
	})
	if err != nil {
		return false, w.wrapError(err)
	}
	return skipped, thenErr
}

// writeRange returns the stamps of a write of n samples from start: through last when
// it is not zero, else through the stamp of the last sample. When no index domain holds
// start, or the index does not stamp that sample yet, the range ends at the start of
// the next index domain, as the index stamps the whole write before it.
func (w *Writer) writeRange(
	ctx context.Context,
	start telem.TimeStamp,
	n int64,
	last telem.TimeStamp,
) (telem.TimeRange, error) {
	if !last.IsZero() {
		return start.Range(last + 1), nil
	}
	approx, err := w.idx.Stamp(ctx, start, n-1, index.MustBeContinuous)
	if errors.Is(err, index.ErrDiscontinuous) ||
		errors.Is(err, domain.ErrRangeNotFound) {
		end, err := w.idx.NextStart(ctx, start)
		if err != nil {
			return telem.TimeRange{}, err
		}
		return start.Range(end), nil
	}
	if err != nil {
		return telem.TimeRange{}, err
	}
	return start.Range(approx.Upper + 1), nil
}

// lastStamp returns the stamp of sample n-1 of the session of dw, the last sample of
// the domain, through the index. It returns zero when the index does not stamp that
// sample yet.
func (w *Writer) lastStamp(
	ctx context.Context,
	dw *sharedWriter,
	n int64,
) (telem.TimeStamp, error) {
	approx, err := w.idx.Stamp(ctx, dw.sessionStart, n-1, index.MustBeContinuous)
	if errors.Is(err, index.ErrDiscontinuous) ||
		errors.Is(err, domain.ErrRangeNotFound) ||
		err == nil && !approx.Exact() {
		return 0, nil
	}
	return approx.Lower, err
}

// commitTo commits the written series of dw through the end that commitEnd gives end,
// and returns that end. The caller holds the claim's lock.
func (w *Writer) commitTo(
	ctx context.Context,
	dw *sharedWriter,
	end telem.TimeStamp,
	g *domain.Group,
) (telem.TimeStamp, error) {
	end, err := w.commitEnd(ctx, dw, end)
	if err != nil {
		return 0, err
	}
	if err = w.commitAt(ctx, dw, end, dw.tracker.count(dw.Writer), g); err != nil {
		return 0, err
	}
	return end, nil
}

// commitEnd returns the end of a commit of dw with end as the end of the domain. A zero
// end commits to the last written sample. The commit ends past the last stamp that a
// holder of the claim gave, and, for data samples past it, past the stamp of the last
// one once the index holds it. The caller holds the claim's lock.
func (w *Writer) commitEnd(
	ctx context.Context,
	dw *sharedWriter,
	end telem.TimeStamp,
) (telem.TimeStamp, error) {
	if end.IsZero() && !w.Channel.IsIndex {
		// Subtract 1 because we want the timestamp of the last written sample. Anchor
		// on the session start with the cumulative session sample count, since after a
		// rollover the per-domain start is "previous commit end + 1ns" which is not a
		// sample boundary in the index.
		approx, err := w.idx.Stamp(
			ctx,
			dw.sessionStart,
			dw.tracker.count(dw.Writer)-1,
			index.MustBeContinuous,
		)
		if err != nil {
			return 0, err
		}
		if !approx.Exact() {
			return 0, index.NewDiscontinuousStampError(dw.sessionStart)
		}
		// Add 1 to the end timestamp because the end timestamp is exclusive.
		end = approx.Lower + 1
	}
	// Another holder of the claim may have written samples through a later stamp.
	end = max(end, dw.highWaterMark+1)
	// A sample that another writer of the session wrote with no stamp may lie past end.
	if !w.Channel.IsIndex && dw.shared {
		if n := dw.tracker.count(dw.Writer); n > dw.stamped {
			last, err := w.lastStamp(ctx, dw, n)
			if err != nil {
				return 0, err
			}
			end = max(end, last+1)
		}
	}
	return end, nil
}

// commitAt commits the first k samples of the session of dw through end. An unstored
// writer commits only those that the index stamps, through the stamp of the last of
// them, and commits nothing when a commit already holds each of them. The caller holds
// the claim's lock.
func (w *Writer) commitAt(
	ctx context.Context,
	dw *sharedWriter,
	end telem.TimeStamp,
	k int64,
	g *domain.Group,
) error {
	if *w.cfg.Bounded {
		if err := w.claim.Reach(end); err != nil {
			return err
		}
	}
	if *w.cfg.Unstored {
		var err error
		if end, k, err = w.unstoredCommit(ctx, dw, k); err != nil {
			return err
		}
		if k <= dw.session.committed {
			return nil
		}
	}
	if err := dw.CommitPrefix(ctx, end, dw.tracker.size(dw.Writer, k), g); err != nil {
		return err
	}
	dw.commits++
	dw.session.committed = k
	dw.tracker.publish(end, k)
	return nil
}

// unstoredCommit returns the end and the count of a commit of an unstored writer of the
// first k samples of the session of dw: the samples that the index stamps, through the
// stamp of the last of them. When a commit already holds each of those samples, the
// count is at most the committed count, and the end is zero. The caller holds the
// claim's lock.
func (w *Writer) unstoredCommit(
	ctx context.Context,
	dw *sharedWriter,
	k int64,
) (telem.TimeStamp, int64, error) {
	n := dw.tracker.count(dw.Writer)
	if !w.Channel.IsIndex && k > dw.session.committed {
		stamped, err := w.stampedCount(ctx, dw, n)
		if err != nil {
			return 0, 0, err
		}
		k = min(k, stamped)
	}
	if k <= dw.session.committed {
		return 0, k, nil
	}
	end, err := w.stampedEnd(ctx, dw, n, k)
	return end, k, err
}

// Close releases the writer's claim, and closes the shared domain writer when the claim
// was the last of its region.
func (w *Writer) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	dw, last := w.claim.Release()
	if last {
		return w.wrapError(dw.Close())
	}
	return nil
}
