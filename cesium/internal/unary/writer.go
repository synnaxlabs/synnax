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
	"sync"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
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
	// sets another, of the domain it writes. With a zero Start, the writer claims no
	// time until it stores its first sample, and the domain starts at the open time. A
	// non-zero Start fails the open when stored data holds it.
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
	v := validate.New()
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
	// across writers. The OnRollover hook of the domain.Writer moves it to each new
	// domain.
	tracker *offsetTracker
	// highWaterMark is the last stamp of the index that any holder persisted. It stays
	// zero for a data channel, whose commits take their end from the stamps of their
	// writer or of the index.
	highWaterMark telem.TimeStamp
	// origin is the alignment of the first stored sample of the session, so the next
	// stored position of the session is origin plus the tracker's count.
	origin telem.Alignment
	// stamped is the session sample count at the last data write that landed at the
	// positions of its stamps. The samples past it have a stamp only in the index.
	stamped int64
	// anchor is the position in the index of the first sample of the session.
	anchor position
	// first is the first writer that wrote in the session, and shared is true once
	// another writer wrote in it too.
	first  *Writer
	shared bool
	// sessionStart is the start of the resource's first domain since it last ended one.
	// Commits that resolve their end from the session sample count anchor on it.
	sessionStart telem.TimeStamp
	// alignments reserves the alignment domain of each domain after the first.
	alignments *telem.AlignmentCounter
	// commits counts the commits of the domain writer. Holders change it under the
	// claim's lock, and a closing writer reads it with no lock.
	commits atomic.Uint64
	// session is the state of the domain that the holders of the claim write now.
	session *session
	// handleError receives the report of samples that closed writers left in a domain.
	handleError func(error)
}

// session is the state of one domain of a shared writer that the holders of its claim
// share. A domain end starts a new session.
type session struct {
	// committed is the count of samples of the domain that a commit holds, and asked is
	// the most samples of the domain that a commit asked to store. Holders change them
	// under the claim's lock, and a closing writer reads them with no lock.
	committed, asked atomic.Int64
	// end is the end of the last commit of the domain once it ended.
	end telem.TimeStamp
	// mu guards ended and closedTo, so a writer that closes never waits for the claim's
	// lock. ended is true once the domain ended, and closedTo is the most samples of
	// the domain that a closed writer wrote.
	mu       sync.Mutex
	ended    bool
	closedTo int64
	// joins are the writes that joined the session with no final verdict at the write,
	// in the order of their positions. No commit stores a sample from the first one
	// that the index does not stamp as its own.
	joins []join
	// pairings are the writes with stamps that the index could not place at the write,
	// in the order of their positions. No commit stores a sample from the first one
	// that the index does not place at its own position.
	pairings []pairing
}

// pairing is a write of data with stamps into a session whose first sample sits at
// anchor in the index.
type pairing struct {
	// from and to are the sample counts of the session before and after the write.
	from, to int64
	anchor   position
	stamps   Stamps
	verdict  verdict
}

// join is the first write of a writer of the data alone into a session that holds
// samples of other writers.
type join struct {
	// from is the sample count of the session before the write.
	from int64
	// The own stamp of the first sample of the write is the stamp of sample offset
	// counted from ref. An offset of zero means that the stamp is ref.
	ref     telem.TimeStamp
	offset  int64
	verdict verdict
}

// verdict tells whether the index stamps the samples of a join as their own.
type verdict uint8

const (
	// pending is a verdict that a later stamp of the index can change.
	pending verdict = iota
	// own is a final verdict that the index stamps the samples as their own.
	own
	// misplaced is a final verdict that the index stamps them as other samples.
	misplaced
	// unpaired is the verdict on a write with no stamps of its own that the index does
	// not misplace at the write.
	unpaired
)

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
	w.anchor = position{ref: start}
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
	end := w.CommitEnd()
	if err = w.Finish(ctx); err != nil {
		return err
	}
	w.tracker.reset()
	w.stamped, w.first, w.shared = 0, nil, false
	w.session.finish(end)
	w.reportClosed("before their domain ended")
	w.session = &session{}
	w.storeAlignment(a)
	return nil
}

// held returns true when a commit asked to store samples of the domain of s that no
// commit stored, as the index did not stamp them as their own yet.
func (s *session) held() bool {
	return s.asked.Load() > s.committed.Load()
}

// handedTo returns the end of the samples of the domain of s that closed holders handed
// to it and that a commit asked to store.
func (s *session) handedTo() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return min(s.closedTo, s.asked.Load())
}

// finish marks the domain of s as ended at end, after which no closing writer hands its
// samples to s.
func (s *session) finish(end telem.TimeStamp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.end = end
	s.ended = true
}

// hand records that a closing writer leaves its samples to n of the live domain of s,
// so that s reports them if no commit stores them. It returns false when the domain
// ended.
func (s *session) hand(n int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	s.closedTo = max(s.closedTo, n)
	return true
}

// reportClosed sends to the error handler of w an error that wraps
// index.ErrDiscontinuous for the samples that closed writers left in the domain of w,
// which a commit asked to store and no commit stored. when tells what lost them. The
// caller holds the claim's lock, or is the last holder of the claim after its release,
// so no commit changes the session of w.
func (w *sharedWriter) reportClosed(when string) {
	s := w.session
	committed, to := s.committed.Load(), s.handedTo()
	if to <= committed {
		return
	}
	w.handleError(errors.Wrapf(
		index.ErrDiscontinuous,
		"no commit stored samples %d to %d of the domain that starts at %s, which "+
			"hold samples of a closed writer, %s, as the index did not stamp them as "+
			"their own",
		committed,
		to-1,
		w.sessionStart,
		when,
	))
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
	// started is true once an unstored writer gave its claim a start. The claim of a
	// writer that stores starts with its domain instead.
	started bool
	// began is true once the writer moved its claim to start a domain.
	began bool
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
	// sample counts of that session before and after the write, wroteStart is the start
	// of the session, wroteLast is the stamp that the writer gave the last sample of
	// the write when lastGiven is true, and before is the high water mark of the shared
	// writer before the write.
	wrote      *session
	wroteFrom  int64
	wroteTo    int64
	wroteStart telem.TimeStamp
	wroteLast  telem.TimeStamp
	lastGiven  bool
	before     telem.TimeStamp
	// stamped is true when a write of the writer in the session of its last write
	// stored its samples at the positions of the stamps of its index series.
	stamped bool
	// stampedTo is the count of samples from a stamp that the index stamps, as the last
	// SetStampedTo gave it, until the next commit.
	stampedTo position
	// dropping is the session in which the writer drops each write, and dropAt is the
	// alignment of the next write that it drops there. dropStart and dropTo are the
	// start and the sample count of that session at the last drop.
	dropping  *session
	dropAt    telem.Alignment
	dropStart telem.TimeStamp
	dropTo    int64
	// dropped is true when the last write of the writer stored nothing.
	dropped bool
	// reported is the session of the last report of the writer to handleError, and
	// heldReported is the last session whose held samples reportHeld checked.
	reported     *session
	heldReported *session
	handleError  func(error)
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
		started:     !cfg.Start.IsZero(),
		handleError: db.cfg.ErrorHandler,
	}
	if w.claim, err = db.claims.Open(
		claim.Config[*sharedWriter]{
			Bounded:   *cfg.Bounded,
			Holder:    cfg.Holder,
			TimeRange: cfg.claimTimeRange(start),
			Idle:      cfg.Start.IsZero(),
			Open: func() (*sharedWriter, error) {
				return db.openShared(ctx, cfg, start)
			},
		},
	); err != nil {
		return nil, w.wrapError(err)
	}
	return w, nil
}

// openShared opens the domain writer that the writers of a claim from start share.
func (db *DB) openShared(
	ctx context.Context,
	cfg WriterConfig,
	start telem.TimeStamp,
) (*sharedWriter, error) {
	a, err := db.leadingAlignment.Next()
	if err != nil {
		return nil, err
	}
	cw := &sharedWriter{
		tracker:      db.resolver.newTracker(),
		sessionStart: start,
		alignments:   db.leadingAlignment,
		session:      &session{},
		handleError:  db.cfg.ErrorHandler,
	}
	cw.storeAlignment(a)
	domainCfg := cfg.domain()
	domainCfg.OnRollover = cw.tracker.rollover
	if cw.Writer, err = db.domain.OpenWriter(ctx, domainCfg); err != nil {
		return nil, err
	}
	return cw, nil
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
		err = db.wrapError(errors.Combine(err, w.Close(ctx)))
	}()
	if _, _, err = w.write(ctx, series, 0, Stamps{}, derived, nil); err != nil {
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
	ctx context.Context,
	series telem.Series,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	return w.write(ctx, series, 0, Stamps{}, derived, skip)
}

// Stamps locates the index series written with a series of data. The zero value means
// that no index series comes with the series.
type Stamps struct {
	// First and Last are the first and last stamps of the index series.
	First, Last telem.TimeStamp
	// Ref is a stamp of the index. The first stamp of the index series is sample At
	// counted from Ref, with the samples that the index holds or that writers of the
	// index wrote.
	Ref telem.TimeStamp
	At  int64
	// Count is the count of stamps of the index series. Zero means no index series,
	// whatever the other fields hold.
	Count int64
}

// position is sample at counted from the stamp ref in an index.
type position struct {
	ref telem.TimeStamp
	at  int64
}

// WriteAtUnless validates and writes series, unless skip returns true for the channel.
// It stamps series with a, an alignment in the sample space of the channel's index.
// When stamps is not zero, it locates the index series written with series, and the
// domain commits through its last stamp. A commit counts the samples of series as
// stamped only when they land at the positions of those stamps. While the committed
// index cannot tell, no commit stores the samples of series or the samples after them.
// It calls skip as WriteUnless does. It returns the alignment of the first sample
// written, and true when it skipped the series. When the shared domain holds samples
// and a is before its next position in the same alignment domain, it writes series at
// that position, with the alignment of that position. It writes nothing and returns
// ErrMisaligned when a is any other position, or when the index stamps the position of
// series before the first of stamps, as the index then holds stamps with no samples of
// the domain between them. When the shared domain holds no samples, it starts one only
// at a domain start set since the writer last wrote or skipped a series, or at Start
// before the writer first does. It writes nothing and returns ErrMisaligned otherwise.
//
// When stamps is zero and the shared domain holds samples of other writers, the first
// write of the writer in the domain that it stores at the next position in place of its
// alignment joins the domain there. The own stamp of its first sample is then the stamp
// after the last sample that the writer stored, or the start of the writer when it
// stored none. While the index cannot tell yet, or does not stamp the sample after the
// last sample of the writer yet, no commit stores those samples or the samples after
// them. The lookups can read the index from disk.
//
// When the committed index shows that the own stamps of series, or the stamps that come
// with it, are not the stamps of the positions it would take, and the stamps do not
// come after those positions, the writer drops series and each later write in the
// domain: they store nothing, take no positions, and return alignments of their own. At
// the first drop in the domain, the writer reports an error that wraps
// index.ErrDiscontinuous to the error handler of the DB.
func (w *Writer) WriteAtUnless(
	ctx context.Context,
	series telem.Series,
	a telem.Alignment,
	stamps Stamps,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	return w.write(ctx, series, a, stamps, aligned, skip)
}

// AppendAtUnless writes series as WriteAtUnless does, but at the next position of the
// shared domain even when a is not that position. The samples of a write past a gap
// read at the wrong stamps, so a caller uses it only when it cannot end the domain at
// the gap. When it stores series, it sends report to the error handler of the DB,
// unless the writer reported in the domain before.
func (w *Writer) AppendAtUnless(
	ctx context.Context,
	series telem.Series,
	a telem.Alignment,
	stamps Stamps,
	skip func(channel.Key) bool,
	report error,
) (telem.Alignment, bool, error) {
	skipped, err := w.useUnless(series, nil, skip, func(dw *sharedWriter) (err error) {
		if a, err = w.writeLocked(ctx, dw, series, a, stamps, appended); err == nil &&
			!w.dropped {
			w.report(dw.session, report)
		}
		return err
	})
	if err != nil || skipped {
		return 0, skipped, err
	}
	return a, false, nil
}

// RestartAtUnless writes series as WriteAtUnless does, but when the shared domain holds
// samples and a is past its next position, or in another alignment domain, or the index
// stamps that position before the first of stamps, it first commits the domain through
// the stamp of its last sample and ends it, so series starts a new domain. When start
// is not zero, a new domain starts at start in place of the start given to
// SetDomainStart. It holds the claim's lock through all of it, so no other holder
// writes between the steps. When the index does not stamp the last sample of the domain
// yet, or the samples of a writer that joined the domain as their own, it changes
// nothing and returns an error that wraps index.ErrDiscontinuous or
// domain.ErrRangeNotFound. With stamps that are not zero, it ends the domain at the
// samples that the index stamps in place of that error, as EndDomainUnless does, and
// drops the rest. It changes nothing and returns an error that wraps
// index.ErrDiscontinuous when the stamps hold the start of the domain or a stamp of the
// samples that it keeps. It returns one that wraps domain.ErrWriteConflict when the end
// of the domain conflicts with stored data. When the stamps of series from start
// overlap the domain, the index stamps samples of other holders there, so the writer
// drops series as WriteAtUnless does. When the writer stored a write before and a is in
// another alignment domain, other holders wrote over those stamps since its last write,
// so it writes series at the next position of the domain in place of the drop or the
// conflict, with the alignment of that position. When g is not nil, readers see the
// commit of the domain only once g publishes or reveals it. An index reveals g before
// it releases the claim's lock.
func (w *Writer) RestartAtUnless(
	ctx context.Context,
	start telem.TimeStamp,
	series telem.Series,
	a telem.Alignment,
	stamps Stamps,
	g *domain.Group,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	skipped, err := w.useUnless(series, g, skip, func(dw *sharedWriter) (err error) {
		if start.IsZero() {
			start = w.domainStart
		}
		ends := w.pastGap(dw, a) && !w.behind(dw, a)
		if !ends {
			if ends, err = w.gapBefore(ctx, dw, stamps); err != nil {
				return err
			}
		}
		if w.dropping != dw.session && ends {
			var overlaps bool
			overlaps, err = w.endDomainBefore(ctx, dw, start, series.Len(), stamps, g)
			switch {
			case (overlaps || errors.Is(err, domain.ErrWriteConflict)) &&
				w.overtaken(dw, a):
				a, err = w.writeLocked(ctx, dw, series, a, stamps, derived)
				return err
			case overlaps:
				a, err = w.drop(dw, series, dw.tracker.count(dw.Writer))
				return err
			case stamps.Count > 0 && unstamped(err):
				if err = w.endUnstamped(ctx, dw, stamps, g); err != nil {
					return err
				}
			case err != nil:
				return err
			}
		}
		if dw.Len() == 0 {
			w.SetDomainStart(start)
		}
		a, err = w.writeLocked(ctx, dw, series, a, stamps, aligned)
		return err
	})
	if err != nil || skipped {
		return 0, skipped, err
	}
	return a, false, nil
}

// endDomainBefore commits the domain of dw through the stamp of its last sample and
// ends it, before a write of n samples from start with stamps. It changes nothing and
// returns true when the write overlaps the domain. The commit is in g. The caller holds
// the claim's lock.
func (w *Writer) endDomainBefore(
	ctx context.Context,
	dw *sharedWriter,
	start telem.TimeStamp,
	n int64,
	stamps Stamps,
	g *domain.Group,
) (bool, error) {
	end, err := w.commitEnd(ctx, dw, 0)
	if err != nil {
		return false, err
	}
	written, err := w.writeRange(ctx, start, n, stamps)
	if err != nil {
		return false, err
	}
	if written.OverlapsWith(dw.sessionStart.Range(end)) {
		return true, nil
	}
	count := dw.tracker.count(dw.Writer)
	limit, _, err := w.capAt(ctx, dw, count)
	if err != nil {
		return false, err
	}
	if limit < count {
		return false, errors.Wrapf(
			index.ErrDiscontinuous,
			"the index does not stamp samples %d to %d of the domain that starts at "+
				"%s as their own",
			limit,
			count-1,
			dw.sessionStart,
		)
	}
	if err = w.commitAt(ctx, dw, end, count, g); err != nil {
		return false, err
	}
	return false, dw.endDomain(ctx)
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
	ctx context.Context,
	series telem.Series,
	a telem.Alignment,
	stamps Stamps,
	p placement,
	skip func(channel.Key) bool,
) (telem.Alignment, bool, error) {
	if p == derived && *w.cfg.Unstored {
		return 0, false, w.wrapError(errUnstoredDerived)
	}
	skipped, err := w.useUnless(series, nil, skip, func(dw *sharedWriter) (err error) {
		a, err = w.writeLocked(ctx, dw, series, a, stamps, p)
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
	w.began = true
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
	ctx context.Context,
	dw *sharedWriter,
	series telem.Series,
	a telem.Alignment,
	stamps Stamps,
	p placement,
) (telem.Alignment, error) {
	if w.dropped = w.dropping == dw.session; w.dropped {
		return w.drop(dw, series, 0)
	}
	mark, from := dw.highWaterMark, int64(0)
	stored := !*w.cfg.Unstored
	if stored {
		from = dw.tracker.count(dw.Writer)
	}
	refusesGap := p == aligned
	if p == aligned && w.behind(dw, a) {
		p = derived
	} else if p == aligned && (w.pastGap(dw, a) || w.unplaced(dw)) {
		return 0, ErrMisaligned
	}
	anchor, placed, gap, err := w.placeWrite(ctx, dw, from, stamps, p)
	switch {
	case err != nil:
		return 0, err
	case refusesGap && gap:
		return 0, ErrMisaligned
	case placed == misplaced:
		return w.drop(dw, series, from)
	}
	last, given := stamps.Last, stamps.Count > 0
	if w.Channel.IsIndex && stored {
		if mark, err = checkOrder(mark, series); err != nil {
			return 0, err
		}
		last, given = mark, true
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
		if err = w.noteUnstored(dw); err != nil {
			return 0, err
		}
		return a, nil
	}
	// Publish where the next write lands before this one is on disk, so a channel
	// resolving its alignment against this one reserves the slot after this write
	// instead of colliding with it.
	dw.storeAlignment(a.AddSamples(uint32(series.Len())))
	before, err := w.store(dw, series, mark)
	if err != nil {
		return 0, err
	}
	notePlaced(dw, pairing{from: from, anchor: anchor, stamps: stamps}, placed)
	w.noteWrite(dw, from, before, last, given, placed == own)
	return a, nil
}

// noteUnstored notes a write that stores nothing, and starts the claim on the first
// write of the writer.
func (w *Writer) noteUnstored(dw *sharedWriter) error {
	if !w.started {
		if err := w.claim.Start(w.domainStart); err != nil {
			return err
		}
		w.started = true
	}
	w.noteWrite(dw, 0, 0, 0, false, false)
	return nil
}

// store writes the data of series to dw, and moves the high water mark of dw to mark.
// It returns the high water mark before the write. The caller holds the claim's lock.
func (w *Writer) store(
	dw *sharedWriter,
	series telem.Series,
	mark telem.TimeStamp,
) (telem.TimeStamp, error) {
	before := dw.highWaterMark
	dw.tracker.record(series.Data, uint32(dw.tracker.domainBytes))
	if _, err := dw.Write(series.Data); err != nil {
		return 0, err
	}
	dw.highWaterMark = mark
	if dw.first == nil {
		dw.first = w
	}
	dw.shared = dw.shared || dw.first != w
	return before, nil
}

// drop stores nothing of series and takes no positions in the session of dw. Each write
// that the writer drops in the session streams at the next alignments of an alignment
// domain of its own, which no stored sample takes. At the first drop in the session,
// the writer reports that it drops its samples from sample from of the session on. When
// its last write was in an earlier session, it first reports the samples of that
// session as reportHeld does. The caller holds the claim's lock.
func (w *Writer) drop(
	dw *sharedWriter,
	series telem.Series,
	from int64,
) (telem.Alignment, error) {
	if w.dropping != dw.session {
		a, err := dw.alignments.Next()
		if err != nil {
			return 0, err
		}
		if w.wrote != dw.session {
			w.reportHeld()
		}
		w.dropping, w.dropAt = dw.session, a
		w.report(dw.session, errors.Wrapf(
			index.ErrDiscontinuous,
			"dropped the samples of the writer from sample %d of the domain that "+
				"starts at %s, as the index does not stamp them there",
			from,
			dw.sessionStart,
		))
	}
	a := w.dropAt
	w.dropAt = a.AddSamples(uint32(series.Len()))
	w.dropStart, w.dropTo = dw.sessionStart, dw.tracker.count(dw.Writer)
	w.dropped = true
	return a, nil
}

// report sends err to the error handler of the DB, unless the writer reported in
// session s before.
func (w *Writer) report(s *session, err error) {
	if w.reported == s {
		return
	}
	w.reported = s
	w.handleError(err)
}

// notePlaced records the verdict of place on the write p, which ends at the last sample
// of the session of dw. The caller holds the claim's lock.
func notePlaced(dw *sharedWriter, p pairing, placed verdict) {
	p.to = dw.tracker.count(dw.Writer)
	switch placed {
	case own:
		dw.stamped = p.to
		dw.anchor = position{ref: p.stamps.Ref, at: p.stamps.At - p.from}
	case pending:
		dw.session.pairings = append(dw.session.pairings, p)
	case misplaced, unpaired:
	default:
		panic(errors.Newf("unknown placement verdict %d", placed))
	}
}

// placeWrite returns the position in the index of the first sample of the session of
// dw, and the verdict on a write of data from sample from at placement p: the verdict
// of place on its stamps, or misplaced when it joins the session where the index does
// not stamp its samples. It returns unpaired for any other write. It also returns true
// when place finds a gap before the stamps.
func (w *Writer) placeWrite(
	ctx context.Context,
	dw *sharedWriter,
	from int64,
	stamps Stamps,
	p placement,
) (position, verdict, bool, error) {
	anchor := dw.anchor
	if dw.Len() == 0 {
		anchor = position{ref: w.domainStart}
	}
	switch {
	case *w.cfg.Unstored || w.Channel.IsIndex:
		return anchor, unpaired, false, nil
	case stamps.Count > 0:
		v, gap, err := w.place(ctx, anchor, from, stamps)
		if err != nil {
			return position{}, 0, false, err
		}
		return anchor, v, gap, nil
	case p == aligned || from == 0 || w.wrote == dw.session:
		return anchor, unpaired, false, nil
	}
	misplacedJoin, err := w.join(ctx, dw, from)
	if err != nil {
		return position{}, 0, false, err
	}
	if !misplacedJoin {
		return anchor, unpaired, false, nil
	}
	return anchor, misplaced, false, nil
}

// gapBefore returns true when the domain of dw holds samples and the index stamps its
// next position before the first of stamps, so a write with them lands past a gap. The
// caller holds the claim's lock.
func (w *Writer) gapBefore(
	ctx context.Context,
	dw *sharedWriter,
	stamps Stamps,
) (bool, error) {
	if *w.cfg.Unstored || w.Channel.IsIndex || stamps.Count == 0 || dw.Len() == 0 {
		return false, nil
	}
	_, gap, err := w.place(ctx, dw.anchor, dw.tracker.count(dw.Writer), stamps)
	return gap, err
}

// place returns own when the samples of a write of data from sample from of a session
// whose first sample sits at anchor in the index land at the positions of the stamps
// that come with them, and misplaced when they do not. It also returns true when they
// land before those positions, so the index holds stamps with no sample of the session
// between them. It returns pending while the committed index cannot place anchor in
// relation to the stamps.
func (w *Writer) place(
	ctx context.Context,
	anchor position,
	from int64,
	stamps Stamps,
) (verdict, bool, error) {
	// A write that starts the session at its own first stamp sits at the session start.
	if from == 0 && anchor.ref == stamps.First {
		anchor = position{ref: stamps.Ref, at: stamps.At}
	}
	if anchor.ref != stamps.Ref {
		d, err := w.idx.Distance(
			ctx,
			telem.TimeRange{
				Start: min(anchor.ref, stamps.Ref),
				End:   max(anchor.ref, stamps.Ref),
			},
			index.MustBeContinuous,
		)
		switch {
		case unstamped(err), err == nil && (!d.Exact() || !d.StartExact || !d.EndExact):
			return pending, false, nil
		case err != nil:
			return pending, false, err
		}
		if anchor.ref < stamps.Ref {
			anchor.at -= d.Lower
		} else {
			anchor.at += d.Lower
		}
	}
	if at := anchor.at + from; at != stamps.At {
		return misplaced, at < stamps.At, nil
	}
	return own, false, nil
}

// noteWrite records a write of the writer in the session of dw. from is the sample
// count of the session before the write, before is the high water mark of dw before it,
// and paired is true when its samples landed at the positions of the stamps of the
// index series written with it. An unstored write gives zero for from and before, and
// false for paired. The first write of the writer in a session reports the samples of
// its last session that no commit stored, as reportHeld does.
func (w *Writer) noteWrite(
	dw *sharedWriter,
	from int64,
	before, last telem.TimeStamp,
	given, paired bool,
) {
	if w.wrote != dw.session {
		w.reportHeld()
		w.stamped = false
	}
	w.wrote, w.wroteFrom, w.wroteTo, w.before = dw.session, from, from, before
	w.wroteLast, w.lastGiven = last, given
	w.wroteStart = dw.sessionStart
	if !*w.cfg.Unstored {
		w.wroteTo = dw.tracker.count(dw.Writer)
	}
	w.stamped = w.stamped || paired
	w.wroteAt = dw.commits.Load()
}

// join judges the first write of the writer into the session of dw, which holds from
// samples of other writers. It returns true when the index does not stamp the next
// position of the domain as the own stamp of the first sample of the write. While the
// index cannot tell yet, it adds the write to the joins of the session. The caller
// holds the claim's lock.
func (w *Writer) join(ctx context.Context, dw *sharedWriter, from int64) (bool, error) {
	j := join{from: from, ref: w.domainStart}
	if w.wrote != nil {
		j.ref, j.offset = w.wroteStart, w.wroteTo
	}
	if err := w.judge(ctx, dw, &j); err != nil {
		return false, err
	}
	if j.verdict == pending {
		dw.session.joins = append(dw.session.joins, j)
	}
	return j.verdict == misplaced, nil
}

// judge sets the verdict of j: whether the index stamps the samples of j as their own,
// at the next position of the session of dw. It does when the own stamp of the first
// sample of j is a stamp at or after the start of the session, and not after the stamp
// of position j.from. The verdict stays pending while the index does not stamp the own
// stamp of j yet, while no committed domain of the index holds it, and while neither it
// nor that position has a stamp in the continuous domains that hold the session start.
// The caller holds the claim's lock.
func (w *Writer) judge(ctx context.Context, dw *sharedWriter, j *join) error {
	if j.offset > 0 {
		approx, ok, err := w.idx.LookupStamp(
			ctx,
			j.ref,
			j.offset,
			index.AllowDiscontinuous,
		)
		if err != nil || !ok || !approx.Exact() {
			return err
		}
		j.ref, j.offset = approx.Lower, 0
	}
	v, err := w.verdict(ctx, dw, j.ref, j.from)
	j.verdict = v
	return err
}

// verdict returns whether the index stamps samples whose own stamps start at start as
// their own, at position from of the session of dw. The caller holds the claim's lock.
func (w *Writer) verdict(
	ctx context.Context,
	dw *sharedWriter,
	start telem.TimeStamp,
	from int64,
) (verdict, error) {
	if start < dw.sessionStart {
		return misplaced, nil
	}
	at, ok, err := w.idx.LookupStamp(ctx, dw.sessionStart, from, index.MustBeContinuous)
	if err != nil {
		return pending, err
	}
	if ok && at.Exact() && at.Lower < start {
		return misplaced, nil
	}
	tr := dw.sessionStart.Range(start)
	if start == dw.sessionStart {
		tr = start.Range(start + 1)
	}
	d, err := w.idx.Distance(ctx, tr, index.MustBeContinuous)
	switch {
	case unstamped(err):
		return pending, nil
	case err != nil:
		return pending, err
	case start == dw.sessionStart && d.StartExact:
		return own, nil
	case start == dw.sessionStart, d.StartExact && !d.EndExact:
		return misplaced, nil
	case !d.StartExact:
		return pending, nil
	case d.Lower > from:
		return misplaced, nil
	}
	return own, nil
}

// unstamped returns true when err tells that the index does not stamp a sample yet.
func unstamped(err error) bool {
	return errors.Is(err, index.ErrDiscontinuous) ||
		errors.Is(err, domain.ErrRangeNotFound)
}

// capAt returns the count of the first n samples of the session of dw that come before
// the first join that the index does not stamp as its own, or before the first write
// with stamps that the index does not place at their own position, and true when the
// verdict on that join or write is final. It judges the pending joins and pairings of
// the session again, and drops each join that the index now stamps as its own and each
// pairing that the index now places at its own position. The caller holds the claim's
// lock.
func (w *Writer) capAt(
	ctx context.Context,
	dw *sharedWriter,
	n int64,
) (int64, bool, error) {
	s := dw.session
	for len(s.pairings) > 0 {
		p := &s.pairings[0]
		if p.verdict == pending {
			v, _, err := w.place(ctx, p.anchor, p.from, p.stamps)
			if err != nil {
				return 0, false, err
			}
			p.verdict = v
		}
		if p.verdict != own {
			break
		}
		dw.stamped = max(dw.stamped, p.to)
		s.pairings = s.pairings[1:]
	}
	for len(s.joins) > 0 {
		j := &s.joins[0]
		if j.verdict != pending || j.from >= s.pairingStop(n) {
			break
		}
		if err := w.judge(ctx, dw, j); err != nil {
			return 0, false, err
		}
		if j.verdict != own {
			break
		}
		s.joins = s.joins[1:]
	}
	at, final := s.stop(n)
	return at, final, nil
}

// pastCap returns true when the writer's last write is in the session of dw and holds
// samples at or after the sample count limit.
func (w *Writer) pastCap(dw *sharedWriter, limit int64) bool {
	return w.wrote == dw.session && w.wroteTo > limit
}

// capError returns the report of a commit or an end that leaves out the samples of the
// writer's last write from the sample count limit.
func (w *Writer) capError(dw *sharedWriter, limit int64) error {
	return errors.Wrapf(
		index.ErrDiscontinuous,
		"no commit stores samples %d to %d of the domain that starts at %s, which the "+
			"writer wrote, as they come after samples that the index does not stamp "+
			"as their own",
		max(limit, w.wroteFrom),
		w.wroteTo-1,
		dw.sessionStart,
	)
}

// CommitHandedUnless stores the samples that closed holders handed to the domain that
// the writer shares with the other holders of its claim, through the last one that the
// index stamps, unless skip returns true for the channel. Those are the samples of
// closed holders that a commit asked to store and that no commit stored. It stores them
// also when the writer wrote nothing in that domain, or when the domain of its last
// write ended. It calls a non-nil skip only when the index stamps such a sample. When g
// is not nil, readers see the commit only once g publishes or reveals it. An index
// reveals g before it releases the claim's lock. It returns true for stored when it
// stored samples, and true for skipped when it skipped them for skip.
func (w *Writer) CommitHandedUnless(
	ctx context.Context,
	g *domain.Group,
	skip func(channel.Key) bool,
) (stored, skipped bool, err error) {
	if w.closed {
		return false, false, w.wrapError(ErrWriterClosed)
	}
	err = w.useIn(g, func(dw *sharedWriter) (err error) {
		stored, skipped, err = w.commitHanded(ctx, dw, g, skip)
		return err
	})
	return stored, skipped, w.wrapError(err)
}

// commitHanded stores the handed samples of the session of dw that the index stamps, as
// CommitHandedUnless does. The caller holds the claim's lock, or is the last holder of
// the claim after its release.
func (w *Writer) commitHanded(
	ctx context.Context,
	dw *sharedWriter,
	g *domain.Group,
	skip func(channel.Key) bool,
) (stored, skipped bool, err error) {
	to, committed := dw.session.handedTo(), dw.session.committed.Load()
	if to <= committed {
		return false, false, nil
	}
	limit, _, err := w.capAt(ctx, dw, to)
	if err != nil {
		return false, false, err
	}
	// No caller commits an index with the stamps that the writer wrote in the session
	// of dw before this commit, so those stamps count only once a lookup sees them.
	k, err := w.commitCount(ctx, dw, to, limit, false)
	if err != nil || k <= committed {
		return false, false, err
	}
	if skip != nil && skip(w.Channel.Key) {
		return false, true, nil
	}
	end, err := w.prefixEnd(ctx, dw, 0, k, false)
	if err != nil {
		return false, false, err
	}
	if err = w.commitAt(ctx, dw, end, k, g); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// Undecided returns true while the writer holds samples below its judged target that no
// commit stored, so a commit that sees the stamps of the index commit that runs with it
// may store more. The judged target is what a commit of the writer stores, cut at the
// first write or join that the index judged not to stamp as its own, as no commit
// stores samples from there. A write or join that the index cannot judge yet stays in
// the target.
func (w *Writer) Undecided() (bool, error) {
	if w.closed {
		return false, w.wrapError(ErrWriterClosed)
	}
	undecided := false
	err := w.claim.Use(func(dw *sharedWriter) error {
		// The sole writer of a domain that wrote its stamps targets every sample of it.
		if !dw.shared && !w.dropped && w.stampsIndex(dw) {
			undecided = dw.session.committed.Load() < dw.tracker.count(dw.Writer)
			return nil
		}
		n := w.target(dw, false)
		if at, final := dw.session.stop(n); final {
			n = at
		}
		undecided = dw.session.committed.Load() < n
		return nil
	})
	return undecided, w.wrapError(err)
}

// Dropped returns true when the last write of the writer stored nothing and took no
// positions, as the index does not stamp the samples of the writer in the domain as
// their own.
func (w *Writer) Dropped() bool { return w.dropped }

// WrittenTo returns where the last sample that a commit of the writer stores sits: it
// is sample n-1 counted from the stamp ref, in the index of the writer's channel. That
// is the last sample that the writer stored or, when its last write dropped, the last
// sample of the domain at the drop, as the writer still commits that domain. A dropped
// write takes no positions, so a commit of the writer stores no sample that another
// holder writes after the drop. It returns a zero n when there is no such sample.
func (w *Writer) WrittenTo() (ref telem.TimeStamp, n int64) {
	switch {
	case *w.cfg.Unstored:
		return 0, 0
	case w.dropped:
		return w.dropStart, w.dropTo
	case w.wrote == nil:
		return 0, 0
	}
	return w.wroteStart, w.wroteTo
}

// SetStampedTo records that the index stamps the first n samples from the stamp ref, so
// the next commit of the writer counts them as stamped with no lookup of the index. The
// record lasts until that commit.
func (w *Writer) SetStampedTo(ref telem.TimeStamp, n int64) {
	w.stampedTo = position{ref: ref, at: n}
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
// skipped the end. When the end drops samples of the writer's last write, it reports an
// error that wraps index.ErrDiscontinuous to the error handler of the DB. When g is not
// nil, readers see the commit only once g publishes or reveals it. An index reveals g
// before it releases the claim's lock.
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
	p, err := w.stampedPrefix(ctx, dw)
	if err != nil {
		return err
	}
	return w.endAt(ctx, dw, p, g)
}

// endUnstamped ends the domain of dw as endStamped does, before a write with stamps. It
// changes nothing and returns an error that wraps index.ErrDiscontinuous when the
// stamps hold the start of the domain or a stamp of the samples that the end keeps. The
// caller holds the claim's lock.
func (w *Writer) endUnstamped(
	ctx context.Context,
	dw *sharedWriter,
	stamps Stamps,
	g *domain.Group,
) error {
	p, err := w.stampedPrefix(ctx, dw)
	if err != nil {
		return err
	}
	kept := dw.sessionStart.Range(max(p.end, dw.sessionStart+1))
	if kept.OverlapsWith(stamps.First.Range(stamps.Last + 1)) {
		return errors.Wrapf(
			index.ErrDiscontinuous,
			"the stamps %s to %s of the write hold stamps of samples of the domain "+
				"that starts at %s, which the index does not stamp",
			stamps.First,
			stamps.Last,
			dw.sessionStart,
		)
	}
	return w.endAt(ctx, dw, p, g)
}

// prefix is the first samples of a session that the index stamps.
type prefix struct {
	// limit is the count of the samples before the first join or write that the index
	// does not stamp as its own, and k is the count of the samples that it stamps.
	limit, k int64
	// end is the end of a commit of the k samples, or of the last commit when k is not
	// past the samples that a commit holds.
	end telem.TimeStamp
}

// stampedPrefix returns the first samples of the session of dw that the index stamps.
// The caller holds the claim's lock.
func (w *Writer) stampedPrefix(ctx context.Context, dw *sharedWriter) (prefix, error) {
	n, committed := dw.tracker.count(dw.Writer), dw.session.committed.Load()
	limit, _, err := w.capAt(ctx, dw, n)
	if err != nil {
		return prefix{}, err
	}
	p := prefix{limit: limit, k: limit, end: dw.CommitEnd()}
	if !w.Channel.IsIndex && p.k > committed {
		if p.k, err = w.stampedCount(ctx, dw, p.k); err != nil {
			return prefix{}, err
		}
	}
	if p.k > committed {
		if p.end, err = w.stampedEnd(ctx, dw, n, p.k); err != nil {
			return prefix{}, err
		}
	}
	return p, nil
}

// endAt reports the samples of the writer's last write past the prefix p, commits p in
// g, and ends the domain of dw. The caller holds the claim's lock.
func (w *Writer) endAt(
	ctx context.Context,
	dw *sharedWriter,
	p prefix,
	g *domain.Group,
) error {
	committed := dw.session.committed.Load()
	if w.pastCap(dw, p.limit) {
		w.report(dw.session, w.capError(dw, p.limit))
	}
	w.reportUnstamped(dw, max(p.k, committed))
	if p.k > committed {
		if err := w.commitAt(ctx, dw, p.end, p.k, g); err != nil {
			return err
		}
	}
	return dw.endDomain(ctx)
}

// stampedCount returns the count of the first samples of the session of dw, of n, that
// the index stamps. In a domain that one writer wrote, the samples count from the first
// stamp at or after the start of the session.
func (w *Writer) stampedCount(
	ctx context.Context,
	dw *sharedWriter,
	n int64,
) (int64, error) {
	if w.stampedTo.ref == dw.sessionStart && n <= w.stampedTo.at {
		return n, nil
	}
	approx, ok, err := w.idx.LookupStamp(
		ctx,
		dw.sessionStart,
		n-1,
		index.MustBeContinuous,
	)
	switch {
	case err != nil:
		return 0, err
	case ok && (approx.Exact() || !dw.shared):
		return n, nil
	case ok:
		// The index holds no sample at the start of a session that writers share.
		return 0, nil
	}
	_, run, err := w.idx.Coverage(ctx, dw.sessionStart.Range(telem.TimeStampMax))
	if err != nil {
		return 0, err
	}
	return min(n, run), nil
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

// reportUnstamped reports an error that wraps index.ErrDiscontinuous when an end that
// keeps the first kept samples of the session of dw drops samples of the writer's last
// write.
func (w *Writer) reportUnstamped(dw *sharedWriter, kept int64) {
	if w.wrote != dw.session || kept >= w.wroteTo {
		return
	}
	w.report(dw.session, errors.Wrapf(
		index.ErrDiscontinuous,
		"index does not stamp samples %d to %d of the domain that starts at %s, "+
			"which the writer wrote",
		kept,
		w.wroteTo-1,
		dw.sessionStart,
	))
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

// Commit commits the written series to the database, and returns the end of the commit.
// It commits the shared domain through the writer's last sample, with the samples of
// other holders before it, and leaves the later samples of open holders to their own
// commits. A writer that never wrote, or that writes unstored, commits every sample of
// the domain. When the writer's last write dropped, it commits only the samples of its
// domain at the drop and the samples that closed holders handed to the domain. When the
// domain of the writer's last write ended, it commits none of its own samples, stores
// the samples that closed holders handed to the later domain as CommitHandedUnless
// does, and returns the end of the domain of the last write.
func (w *Writer) Commit(ctx context.Context) (telem.TimeStamp, error) {
	if w.closed {
		return 0, w.wrapError(ErrWriterClosed)
	}
	ts, _, _, err := w.commitWithEnd(ctx, telem.TimeStamp(0), nil, nil, false)
	if err != nil {
		return 0, w.wrapError(err)
	}
	return ts, nil
}

// Wrote reports whether the writer wrote a series.
func (w *Writer) Wrote() bool { return w.wrote != nil }

// stored reports whether the series of the writer's last write, in the session of dw,
// is stored through a non-zero end. When the last write dropped, the samples of its
// domain at the drop stand in for the series. It is not while no commit of the domain
// holds every sample of the write. Otherwise it is when a commit after the write stored
// the domain that the writer shares with the other holders of its claim, and the domain
// reaches end or starts at or after it.
func (w *Writer) stored(dw *sharedWriter, end telem.TimeStamp) bool {
	to := w.wroteTo
	if w.dropped {
		to = w.dropTo
	}
	if end.IsZero() || w.lastSession() != nil && dw.session.committed.Load() < to {
		return false
	}
	return dw.commits.Load() > w.wroteAt &&
		(dw.CommitEnd() >= end || !dw.Start.Before(end))
}

// lastSession returns the session of the writer's last write, or of its last drop when
// that write dropped. It returns nil when the writer wrote nothing.
func (w *Writer) lastSession() *session {
	if w.dropped {
		return w.dropping
	}
	return w.wrote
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

// ended reports whether the domain of the writer's last write ended, by an end of the
// writer or of another holder. The domain of dw is then a later one, which holds none
// of the writer's samples.
func (w *Writer) ended(dw *sharedWriter) bool {
	s := w.lastSession()
	return s != nil && s != dw.session
}

// ownStored reports whether the writer stores its samples, its last write was in the
// session of dw, and a commit stored each sample of that write. When the last write
// dropped, the samples of its domain at the drop stand in for the series.
func (w *Writer) ownStored(dw *sharedWriter) bool {
	to := w.wroteTo
	if w.dropped {
		to = w.dropTo
	}
	return !*w.cfg.Unstored && w.lastSession() == dw.session &&
		dw.session.committed.Load() >= to
}

// CommitHeldUnless commits the written series with end as the end of the domain, unless
// skip returns true for the channel. It commits the samples that Commit commits, and
// ends past the stamp of the last of them when that is after end. It leaves the commit
// when the domain of the writer's last write ended, as no commit can store the samples
// of that domain then, and stores the samples that closed holders handed to the later
// domain as CommitHandedUnless does. It also leaves it when a commit after the write
// stored the series of the write through a non-zero end, in the domain that the writer
// shares with the other holders of its claim, and the domain reaches end or starts at
// or after it, unless a commit asked to store samples of that domain that no commit
// stored. For a data channel, a zero end stands for the end of a commit of the samples
// of the domain that the index stamps. When the last write dropped, the samples of its
// domain at the drop stand in for the series. It checks whether to leave the commit
// before it calls skip, and calls skip under the claim's lock, so the decision holds
// for the commit. When skip holds a data channel at a zero end, a writer whose own
// samples of the domain a commit stored leaves the commit in place of a skip, as the
// later samples of other holders wait for their own commits. When g is not nil, readers
// see the commit only once g publishes or reveals it. An index reveals g before it
// releases the claim's lock. It returns true for left when it leaves the commit, and
// true for skipped when it skips the commit for skip.
func (w *Writer) CommitHeldUnless(
	ctx context.Context,
	end telem.TimeStamp,
	g *domain.Group,
	skip func(channel.Key) bool,
) (left, skipped bool, err error) {
	if w.closed {
		return false, false, w.wrapError(ErrWriterClosed)
	}
	_, skipped, left, err = w.commitWithEnd(ctx, end, g, skip, true)
	return left, skipped, w.wrapError(err)
}

// CommitThrough commits the first n samples of the domain that starts at the stamp ref,
// through the last of them that the index stamps, with ref and n as WrittenTo gives
// them. It commits nothing when the writer's last write is not in that domain, when the
// domain ended, or when a commit already stored the n samples. Stamps that the group of
// the writer did not commit yet do not count, and Close drops the samples that wait for
// them with no report. Close reports any other sample past those that the index stamps.
// When g is not nil, readers see the commit only once g publishes or reveals it. An
// index reveals g before it releases the claim's lock. It fails when the writer is
// closed.
func (w *Writer) CommitThrough(
	ctx context.Context,
	ref telem.TimeStamp,
	n int64,
	g *domain.Group,
) error {
	if w.closed {
		return w.wrapError(ErrWriterClosed)
	}
	err := w.useIn(g, func(dw *sharedWriter) error {
		if w.lastSession() != dw.session ||
			dw.sessionStart != ref ||
			dw.session.committed.Load() >= n {
			return nil
		}
		_, err := w.commitTo(ctx, dw, 0, g, min(w.target(dw, false), n), false)
		return err
	})
	w.stampedTo = position{}
	return w.wrapError(err)
}

// CommitIndexHeldUnless commits the written series as CommitHeldUnless does, then calls
// then. A zero end commits the samples of every holder of the claim, so that a then
// that ends the domain of a data channel finds their stamps. It does both under the
// claim's lock, so no holder of the claim writes between them. It checks whether to
// leave the commit before it calls skip, so another holder's stored stamps let the data
// of a group commit while skip holds its index. It calls then after a commit or a
// leave, never after a skip, and returns the error of then as it is. then can lock the
// claims of other channels, so code that holds one of those claims must not wait for
// this one.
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
	err = w.useIn(g, func(dw *sharedWriter) error {
		ending := end.IsZero()
		if left = !ending && w.ended(dw) || w.stored(dw, end); !left {
			if skipped = skip != nil && skip(w.Channel.Key); skipped {
				return nil
			}
			n := w.target(dw, ending)
			if _, err := w.commitTo(ctx, dw, end, g, n, w.stampsIndex(dw)); err != nil {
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
// it. An index reveals g before it releases the claim's lock. The writer must write an
// index.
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
		if w.wrote == dw.session && w.wroteFrom > dw.session.committed.Load() {
			if err := w.commitAt(ctx, dw, w.before+1, w.wroteFrom, g); err != nil {
				return err
			}
			w.wroteAt = dw.commits.Load()
		}
		thenErr = then()
		return nil
	})
	if err != nil {
		return false, w.wrapError(err)
	}
	return skipped, thenErr
}

func (w *Writer) commitWithEnd(
	ctx context.Context,
	end telem.TimeStamp,
	g *domain.Group,
	skip func(channel.Key) bool,
	leaveHeld bool,
) (telem.TimeStamp, bool, bool, error) {
	skipped, left := false, false
	err := w.useIn(g, func(dw *sharedWriter) (err error) {
		if w.ended(dw) {
			_, skipped, err = w.commitHanded(ctx, dw, g, skip)
			if err != nil || skipped {
				return err
			}
			left, end = true, max(end, w.lastSession().end)
			return nil
		}
		if leaveHeld {
			storedEnd := end
			if end.IsZero() && !w.Channel.IsIndex {
				p, err := w.stampedPrefix(ctx, dw)
				if err != nil {
					return err
				}
				storedEnd = p.end
			}
			if w.stored(dw, storedEnd) && !dw.session.held() {
				left = true
				return nil
			}
		}
		if skip != nil && skip(w.Channel.Key) {
			left = end.IsZero() && !w.Channel.IsIndex && w.ownStored(dw)
			skipped = !left
			return nil
		}
		end, err = w.commitTo(
			ctx,
			dw,
			end,
			g,
			w.target(dw, false),
			w.stampsIndex(dw),
		)
		return err
	})
	w.stampedTo = position{}
	if err != nil {
		return 0, false, false, err
	}
	return end, skipped, left, nil
}

// writeRange returns the stamps of a write of n samples from start: through the last of
// stamps when they hold any, else through the stamp of the last sample. When no index
// domain holds start, or the index does not stamp that sample yet, the range ends at
// the start of the next index domain, as the index stamps the whole write before it.
func (w *Writer) writeRange(
	ctx context.Context,
	start telem.TimeStamp,
	n int64,
	stamps Stamps,
) (telem.TimeRange, error) {
	if stamps.Count > 0 {
		return start.Range(stamps.Last + 1), nil
	}
	approx, ok, err := w.idx.LookupStamp(ctx, start, n-1, index.MustBeContinuous)
	if err != nil {
		return telem.TimeRange{}, err
	}
	if ok {
		return start.Range(approx.Upper + 1), nil
	}
	end, err := w.idx.NextStart(ctx, start)
	if err != nil {
		return telem.TimeRange{}, err
	}
	return start.Range(end), nil
}

// lastStamp returns the stamp of sample n-1 of the session of dw, the last sample of
// the domain, through the index. It returns zero when the index does not stamp that
// sample yet.
func (w *Writer) lastStamp(
	ctx context.Context,
	dw *sharedWriter,
	n int64,
) (telem.TimeStamp, error) {
	approx, ok, err := w.idx.LookupStamp(
		ctx,
		dw.sessionStart,
		n-1,
		index.MustBeContinuous,
	)
	if err != nil || !ok || !approx.Exact() {
		return 0, err
	}
	return approx.Lower, nil
}

// target returns the count of the first samples of the session of dw that a commit of
// the writer stores. That is through the writer's own last sample, or through the
// samples of the domain at its last drop, and through the samples that closed holders
// handed to the domain when that is later. A writer whose last write was in a domain
// that ended, by its own end or another holder's, targets only the handed samples. Two
// cases target every sample of the session. With ending, the index commit before an end
// of a data domain stores the samples of every holder, as that end closes the data
// domain for every holder and finds their samples through the stamps of the index. A
// writer that never wrote, or that writes unstored in the domain, has no stored sample
// of its own to end at. The caller holds the claim's lock.
func (w *Writer) target(dw *sharedWriter, ending bool) int64 {
	all := dw.tracker.count(dw.Writer)
	switch {
	case ending:
		return all
	case w.ended(dw):
		return min(all, dw.session.handedTo())
	case w.dropped:
		return min(all, max(w.dropTo, dw.session.handedTo()))
	case w.wrote == dw.session && !*w.cfg.Unstored:
		return min(all, max(w.wroteTo, dw.session.handedTo()))
	}
	return all
}

// stop returns the first sample of the first write or join of s before n that the index
// does not stamp as its own, or n when there is none, and true when the verdict on that
// write or join is final. The caller holds the claim's lock.
func (s *session) stop(n int64) (int64, bool) {
	at := s.pairingStop(n)
	if len(s.joins) > 0 && s.joins[0].from < at {
		return s.joins[0].from, s.joins[0].verdict == misplaced
	}
	return at, at < n && s.pairings[0].verdict == misplaced
}

// pairingStop returns the first sample of the first write of s whose stamps the index
// did not place at their own position, when it comes before n, or n otherwise. The
// caller holds the claim's lock.
func (s *session) pairingStop(n int64) int64 {
	if len(s.pairings) > 0 {
		return min(n, s.pairings[0].from)
	}
	return n
}

// commitTo commits the first n samples of the session of dw, with n no more than target
// gives, and returns the end of the commit. In a data domain that more than one writer
// wrote, or when the series ends before the last sample, it commits only the first
// samples of the series that the index stamps once the commit publishes, through the
// end that prefixEnd gives end. The samples past them stay written for a later commit.
// Otherwise it commits every sample, through the end that commitEnd gives end.
// ownStamps is as commitCount takes it. The caller holds the claim's lock.
func (w *Writer) commitTo(
	ctx context.Context,
	dw *sharedWriter,
	end telem.TimeStamp,
	g *domain.Group,
	n int64,
	ownStamps bool,
) (telem.TimeStamp, error) {
	all := dw.tracker.count(dw.Writer)
	limit, final, err := w.capAt(ctx, dw, n)
	if err != nil {
		return 0, err
	}
	k, err := w.commitCount(ctx, dw, n, limit, ownStamps)
	if err != nil {
		return 0, err
	}
	switch k {
	case all:
		end, err = w.commitEnd(ctx, dw, end)
	case dw.session.committed.Load():
		end = max(end, dw.CommitEnd())
	default:
		end, err = w.prefixEnd(ctx, dw, end, k, ownStamps)
	}
	if err != nil {
		return 0, err
	}
	if k == all || k > dw.session.committed.Load() {
		if err = w.commitAt(ctx, dw, end, k, g); err != nil {
			return 0, err
		}
	}
	if final && w.pastCap(dw, limit) {
		w.report(dw.session, w.capError(dw, limit))
	}
	asked := n
	if !ownStamps && w.stampsIndex(dw) {
		// Close drops the writer's own stamps that no commit stored, with the samples
		// that wait for them, so the commit asks for none of those samples.
		asked = k
	}
	dw.session.asked.Store(max(dw.session.asked.Load(), asked))
	return end, nil
}

// commitCount returns the count of the first samples of the session of dw, of n, that a
// commit of the writer holds. In a data domain, those are the samples before the sample
// count limit that the index stamps once the commit publishes. ownStamps is true when
// the writer wrote the stamps of its index series in the session and its group commits
// that index first, with every stamp of the index domain, so the samples through the
// last write that landed at the positions of its stamps count as stamped. A lookup
// cannot see that commit before its Group publishes or reveals it.
func (w *Writer) commitCount(
	ctx context.Context,
	dw *sharedWriter,
	n int64,
	limit int64,
	ownStamps bool,
) (int64, error) {
	if w.Channel.IsIndex || !dw.shared && (*w.cfg.Unstored || ownStamps) {
		return n, nil
	}
	k := dw.session.committed.Load()
	if ownStamps {
		k = max(k, min(dw.stamped, limit))
	}
	if k < limit {
		stamped, err := w.stampedCount(ctx, dw, limit)
		if err != nil {
			return 0, err
		}
		k = max(k, stamped)
	}
	return k, nil
}

// prefixEnd returns the end of a commit of the first k samples of the session of dw,
// with end as the end of the domain, when k is fewer than the samples of the session.
// The commit ends past the stamp of the last of the k samples, and not before the last
// commit, unless the domain has a preset end, which ends each commit of it. When the k
// samples end at the writer's own last sample, or before it at the end of the last
// write that landed at its stamps while the writer stamps its index, it ends past the
// stamp that the writer gave its own last sample, as a lookup cannot see the stamps of
// the group before it publishes or reveals them. ownStamps is as commitCount takes it.
// The caller holds the claim's lock.
func (w *Writer) prefixEnd(
	ctx context.Context,
	dw *sharedWriter,
	end telem.TimeStamp,
	k int64,
	ownStamps bool,
) (telem.TimeStamp, error) {
	if dw.End.IsZero() {
		end = max(end, dw.CommitEnd())
	}
	if w.wrote == dw.session && k == w.wroteTo &&
		(w.Channel.IsIndex || ownStamps && w.lastGiven) {
		return max(end, w.wroteLast+1), nil
	}
	if ownStamps && k == dw.stamped && k < w.wroteTo && w.lastGiven {
		return max(end, w.wroteLast+1), nil
	}
	approx, err := w.idx.Stamp(ctx, dw.sessionStart, k-1, index.MustBeContinuous)
	if err != nil {
		return 0, err
	}
	if !approx.Exact() {
		return 0, index.NewDiscontinuousStampError(dw.sessionStart)
	}
	return max(end, approx.Lower+1), nil
}

// stampsIndex returns true when the writer wrote the stamps of its index series in the
// session of dw.
func (w *Writer) stampsIndex(dw *sharedWriter) bool {
	return w.wrote == dw.session && w.stamped
}

// commitEnd returns the end of a commit of dw with end as the end of the domain. A zero
// end commits to the last written sample. A commit of an index ends past the last stamp
// that a holder of the claim gave. A commit of data ends past the stamp of the last
// sample once the index holds it. The caller holds the claim's lock.
func (w *Writer) commitEnd(
	ctx context.Context,
	dw *sharedWriter,
	end telem.TimeStamp,
) (telem.TimeStamp, error) {
	if w.Channel.IsIndex {
		// Another holder may have written samples through a later stamp.
		return max(end, dw.highWaterMark+1), nil
	}
	n := dw.tracker.count(dw.Writer)
	if end.IsZero() {
		// Subtract 1 because we want the timestamp of the last written sample. Anchor
		// on the session start with the cumulative session sample count, since after a
		// rollover the per-domain start is "previous commit end + 1ns" which is not a
		// sample boundary in the index.
		approx, err := w.idx.Stamp(ctx, dw.sessionStart, n-1, index.MustBeContinuous)
		if err != nil {
			return 0, err
		}
		if !approx.Exact() {
			return 0, index.NewDiscontinuousStampError(dw.sessionStart)
		}
		// Add 1 to the end timestamp because the end timestamp is exclusive.
		return approx.Lower + 1, nil
	}
	// A sample past the writer's own samples, or past the last write that landed at its
	// stamps, may lie past end.
	to := lo.Ternary(w.wrote == dw.session, w.wroteTo, 0)
	if dw.shared && n > min(dw.stamped, to) {
		last, err := w.lastStamp(ctx, dw, n)
		if err != nil {
			return 0, err
		}
		end = max(end, last+1)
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
		if k <= dw.session.committed.Load() {
			return nil
		}
	}
	if err := dw.CommitPrefix(ctx, end, dw.tracker.size(dw.Writer, k), g); err != nil {
		return err
	}
	dw.commits.Add(1)
	dw.session.committed.Store(k)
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
	if !w.Channel.IsIndex && k > dw.session.committed.Load() {
		stamped, err := w.stampedCount(ctx, dw, n)
		if err != nil {
			return 0, 0, err
		}
		k = min(k, stamped)
	}
	if k <= dw.session.committed.Load() {
		return 0, k, nil
	}
	end, err := w.stampedEnd(ctx, dw, n, k)
	return end, k, err
}

// Close releases the writer's claim, and closes the shared domain writer when the claim
// was the last of its region. It does not commit the writer's own samples. The samples
// of the writer's last write that a commit asked to store and that no commit stored go
// to the error handler of the DB as an error that wraps index.ErrDiscontinuous, unless
// the writer already reported samples of that domain: at once when another holder ended
// the domain, and else when the domain ends or its last holder closes. The last holder
// first stores the samples that closed holders handed to the domain and that the index
// stamps, as CommitHandedUnless does, and reports only the rest. Its history change
// runs once the claim is released. Readers see the commit then, or before the release
// for an index. When no commit stored samples through the claim, Close frees the time
// that only the writer claimed, also while other writers with no start share the claim.
func (w *Writer) Close(ctx context.Context) error {
	if w.closed {
		return nil
	}
	w.closed = true
	if s := w.wrote; s != nil && s != w.reported && !s.hand(w.wroteTo) {
		w.reportHeld()
	}
	w.abandon(ctx)
	var g domain.Group
	err := w.claim.Release(func(dw *sharedWriter) error {
		// No holder is left to change the session of dw or to wait for its lock.
		_, _, err := w.commitHanded(ctx, dw, &g, nil)
		// As in useIn, lookups find the stamps of an index before the region reopens.
		if w.Channel.IsIndex {
			g.Reveal()
		}
		dw.reportClosed("before the domain closed")
		return errors.Combine(err, dw.Close())
	})
	g.Publish(ctx)
	return w.wrapError(err)
}

// abandon makes the claim idle again when the region stored nothing and holds at most
// samples that only the writer wrote, which it drops. The other holders of the claim
// then hold no time until their own first write. It leaves samples that a commit asked
// to store and that wait for stamps of another writer, as a later commit can store
// them. While another holder has the claim's lock, abandon does not wait, and that
// holder does this when it releases the lock. An error goes to the error handler.
func (w *Writer) abandon(ctx context.Context) {
	if !w.began || *w.cfg.Bounded || w.claim.Resource().commits.Load() > 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	w.claim.UseLater(func(dw *sharedWriter) {
		if dw.commits.Load() > 0 {
			return
		}
		if dw.Len() > 0 && (dw.shared || (dw.first != nil && dw.first != w) ||
			(dw.session.held() && !w.stampsIndex(dw))) {
			return
		}
		if !w.claim.Idle() {
			return
		}
		dw.highWaterMark = 0
		if err := dw.endDomain(ctx); err != nil {
			dw.handleError(err)
		}
	})
}

// reportHeld reports an error that wraps index.ErrDiscontinuous for the samples of the
// writer's last write that a commit asked to store and that no commit stored, once
// another holder ended their domain. It checks each session once, and does not wait for
// the claim's lock.
func (w *Writer) reportHeld() {
	s := w.wrote
	if s == nil || s == w.heldReported {
		return
	}
	w.heldReported = s
	committed, to := s.committed.Load(), min(w.wroteTo, s.asked.Load())
	if to <= committed {
		return
	}
	w.report(s, errors.Wrapf(
		index.ErrDiscontinuous,
		"no commit stored samples %d to %d of the domain that starts at %s, which "+
			"hold samples of the writer, before their domain ended, as the index did "+
			"not stamp them as their own",
		committed,
		to-1,
		w.wroteStart,
	))
}
