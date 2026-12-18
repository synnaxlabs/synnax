// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"context"
	"io"
	"math"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// WriterConfig is the configuration for opening a writer.
type WriterConfig struct {
	// EnableAutoCommit determines whether the writer will automatically commit after
	// each write. If EnableAutoCommit is true, then the writer will commit after each
	// write, and will flush that commit to index on FS after the specified
	// AutoIndexPersistInterval.
	//
	// [OPTIONAL] - Defaults to true.
	EnableAutoCommit *bool
	// Start marks the starting bound of the domain. This starting bound must not
	// overlap with any existing domains within the DB. When Start is zero, OpenWriter
	// checks nothing, and the writer cannot write until SetStart gives it a start.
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
	// persisted to the disk. If AutoIndexPersistInterval <=0, then the writer persists
	// changes to disk after every commit. Setting an AutoIndexPersistInterval is
	// invalid if EnableAutoCommit is off.
	//
	// [OPTIONAL] Defaults to 1s
	AutoIndexPersistInterval telem.TimeSpan
	// OnRollover is invoked from inside Commit when the writer transitions from one
	// underlying file to the next, immediately after the new file is acquired and
	// before Commit returns. commitEnd is the timestamp of the just-finished domain's
	// end, which is also the start timestamp of the new domain. size is the byte count
	// of the finished domain, and the written bytes past it start the new domain.
	// Callers use this hook to flush per-domain state that accumulates across writes
	// (e.g., per-domain offset tables, per-domain sample counters) and carry the state
	// of the bytes past size to the new domain.
	//
	// [OPTIONAL]
	OnRollover func(commitEnd telem.TimeStamp, size int64)
}

var (
	ErrWriterClosed = resource.NewClosedError("domain.writer")
	// ErrNoStart is returned by Writer.Write when the writer has no start.
	ErrNoStart = errors.New("domain writer has no start")
	// ErrStartAfterWrite is returned by Writer.SetStart once the writer has written
	// data.
	ErrStartAfterWrite = errors.New(
		"cannot set the start of a domain writer after it writes",
	)
)

// domain returns the time range of the domain the configuration forms. If End is not
// set, it assumes a zero span starting at Start.
func (w WriterConfig) domain() telem.TimeRange {
	if w.End.IsZero() {
		return w.Start.SpanRange(0)
	}
	return telem.TimeRange{Start: w.Start, End: w.End}
}

func (w WriterConfig) Validate() error {
	v := validate.New()
	v.Ternary(
		"end",
		!w.End.IsZero() && w.End.Before(w.Start),
		"end timestamp must be after or equal to start timestamp",
	)
	return v.Error()
}

func (w WriterConfig) Override(other WriterConfig) WriterConfig {
	w.Start = override.Zero(w.Start, other.Start)
	w.End = override.Zero(w.End, other.End)
	w.EnableAutoCommit = override.Nil(w.EnableAutoCommit, other.EnableAutoCommit)
	w.AutoIndexPersistInterval = override.Zero(
		w.AutoIndexPersistInterval,
		other.AutoIndexPersistInterval,
	)
	w.OnRollover = override.Nil(w.OnRollover, other.OnRollover)
	return w
}

// Writer writes a telemetry domain to the DB. DB.OpenWriter opens a Writer with a
// WriterConfig, which sets the starting bound of the domain. If no other domain
// overlaps the starting bound, the caller writes telemetry to the Writer through
// io.Writer.
//
// Once the caller is done writing telemetry data, they must call Commit and provide the
// ending bound of the domain. If the ending bound of the domain overlaps with any other
// domains within the DB, Commit will return an error, and the domain will not be
// committed. If the caller explicitly knows the ending bound of the domain, they can
// set the WriterConfig.End parameter to pre-validate the ending bound of the domain. If
// the WriterConfig.End parameter is set, Commit will ignore the provided timestamp and
// use the WriterConfig.End parameter instead.
//
// A Writer is not safe for concurrent use, but it is safe to have multiple writer and
// iterators open concurrently over the same DB.
type Writer struct {
	// internal writes telemetry to FS.
	internal *controlledWriter
	onClose  func()
	// idx is the underlying index for the database that stores locations of domains in
	// FS.
	idx *index
	fc  *fileController
	alamos.Instrumentation
	WriterConfig
	fileSize telem.Size
	// prevCommit is the timestamp for the previous Commit call made to the database.
	prevCommit telem.TimeStamp
	// len is the number of bytes written by all internal writers of the domain writer
	// since it last ended a domain.
	len int64
	// committed is the number of bytes of the current file that the last commit holds.
	committed int64
	// lastIndexPersist is the clock reading when changes to the index were last flushed
	// to disk.
	lastIndexPersist time.Time
	clock            xtime.Clock
	// fileKey represents the key of the file written to by the writer. One can convert
	// it to a filename via the fileKeyToName function.
	fileKey uint16
	// presetEnd denotes whether the writer has a preset end as part of its
	// WriterConfig. If it does, then commits to the writer will use that end as the end
	// of the domain.
	presetEnd bool
	// started denotes whether the writer has a start. A writer without one cannot
	// write.
	started bool
	// closed denotes whether the writer is closed. A closed writer returns an error
	// when attempts to Write or Commit with it are made.
	closed bool
}

// OpenWriter opens a new Writer using the given configuration. If err is nil, then the
// writer must be closed.
func (db *DB) OpenWriter(ctx context.Context, cfg WriterConfig) (*Writer, error) {
	if db.closed.Load() {
		return nil, ErrDBClosed
	}

	cfg, err := config.New(WriterConfig{
		EnableAutoCommit:         new(true),
		AutoIndexPersistInterval: 1 * telem.Second,
	}, cfg)
	if err != nil {
		return nil, err
	}
	started := !cfg.Start.IsZero()
	if started && db.idx.overlap(cfg.domain()) {
		return nil, errors.Wrap(
			newRangeWriteConflictError(cfg.domain(), db.idx.timeRange()),
			"cannot open writer because there is already data in the writer's time range",
		)
	}
	key, size, internal, err := db.fc.acquireWriter(ctx)
	if err != nil {
		return nil, err
	}
	db.resourceCount.Add(1)
	w := &Writer{
		WriterConfig:     cfg,
		Instrumentation:  db.cfg.Child("writer"),
		fileKey:          key,
		fc:               db.fc,
		fileSize:         telem.Size(size),
		internal:         internal,
		idx:              db.idx,
		presetEnd:        !cfg.End.IsZero(),
		started:          started,
		lastIndexPersist: db.cfg.Clock.Now(),
		clock:            db.cfg.Clock,
		onClose:          db.unpin,
	}
	return w, nil
}

// Len returns the number of bytes written to the domain.
func (w *Writer) Len() int64 { return w.len }

// CommitEnd returns the end of the last commit to the domain, or zero when the domain
// has no commit.
func (w *Writer) CommitEnd() telem.TimeStamp { return w.prevCommit }

// SetStart sets the start of the domain. It must be called before the first write,
// and fails if stored data overlaps the domain that begins at start.
func (w *Writer) SetStart(start telem.TimeStamp) error {
	if w.closed {
		return ErrWriterClosed
	}
	if w.len > 0 {
		return ErrStartAfterWrite
	}
	if w.presetEnd && w.End.Before(start) {
		return errors.Wrapf(
			validate.ErrValidation,
			"start timestamp %s must not be after the preset end timestamp %s",
			start,
			w.End,
		)
	}
	cfg := w.WriterConfig
	cfg.Start = start
	if w.idx.overlap(cfg.domain()) {
		return errors.Wrap(
			newRangeWriteConflictError(cfg.domain(), w.idx.timeRange()),
			"cannot start writer because there is already data in the writer's time range",
		)
	}
	w.Start = start
	w.started = true
	return nil
}

// Finish ends the writer's domain, discarding any uncommitted data. The writer then has
// no start, and SetStart starts its next domain.
func (w *Writer) Finish(ctx context.Context) error {
	if w.closed {
		return ErrWriterClosed
	}
	if err := w.switchFile(ctx); err != nil {
		return err
	}
	w.prevCommit = 0
	w.len = 0
	w.started = false
	return nil
}

func (w *Writer) switchFile(ctx context.Context) error {
	key, size, internal, err := w.fc.switchWriter(ctx, w.internal)
	if err != nil {
		// The writer has no file handle, so it can no longer write.
		return errors.Combine(err, w.release())
	}
	w.fileKey = key
	w.internal = internal
	w.fileSize = telem.Size(size)
	w.committed = 0
	return nil
}

// Write writes binary telemetry to the domain. Write is not safe to call concurrently
// with any other Writer methods. The contents of p are safe to modify after Write
// returns.
func (w *Writer) Write(p []byte) (int, error) {
	if w.closed {
		return 0, ErrWriterClosed
	}
	if !w.started {
		return 0, ErrNoStart
	}
	n, err := w.internal.Write(p)
	w.fileSize += telem.Size(n)
	w.len += int64(n)
	return n, err
}

// CommitPrefix commits the first size bytes that the writer wrote to its domain to the
// DB, so readers see them. size counts as Len does, so Len commits every written byte.
// The bytes past size stay written for a later commit. A commit that fills the file
// moves the writer to a new file, and the bytes past size move with it. When the writer
// cannot read them back, the commit returns the error and changes nothing. When it
// cannot write them to the new file, the commit stays, those bytes are lost, and the
// writer closes.
//
// When WriterConfig.End is set, end must not be after it, and the commit ends at
// WriterConfig.End in place of end, unless it moves the writer to a new file.
// CommitPrefix returns an error that wraps validate.ErrValidation when the end of the
// commit is before the previous commit or not after WriterConfig.Start, when size is
// past Len, or when size is before the bytes that an earlier commit or file of the
// domain holds. It returns ErrWriteConflict when the domain overlaps another domain of
// the DB. When WriterConfig.AutoIndexPersistInterval is positive, the commit reaches
// disk only once the interval passes.
//
// When g is not nil, the commit is in g: readers see the domain as it was before the
// commit until g publishes or reveals it and they see each earlier commit to the
// domain, also after w commits to another domain or closes.
func (w *Writer) CommitPrefix(
	ctx context.Context,
	end telem.TimeStamp,
	size int64,
	g *Group,
) error {
	var (
		now = w.clock.Now()
		// the only time we do not shouldPersist is when EnableAutoCommit and the
		// interval is not met yet.
		shouldPersist = !*w.EnableAutoCommit ||
			now.Sub(w.lastIndexPersist) >= w.AutoIndexPersistInterval.Duration()
	)

	if *w.EnableAutoCommit && w.AutoIndexPersistInterval > 0 && shouldPersist {
		w.lastIndexPersist = now
	}

	return w.commit(ctx, end, size, shouldPersist, g)
}

// Persist writes the index of the DB to disk, so that a reopen of the DB sees every
// commit made before the call. It is safe to call concurrently with the methods of any
// writer of the DB.
func (w *Writer) Persist() error { return w.idx.persist() }

func (w *Writer) commit(
	ctx context.Context,
	end telem.TimeStamp,
	size int64,
	shouldPersist bool,
	g *Group,
) error {
	ctx, span := w.T.Prod(ctx, "commit")
	defer span.End()

	length, err := w.commitLength(end, size)
	if err != nil {
		return span.Error(err)
	}
	if length == 0 {
		return nil
	}

	commitEnd, switchingFile := w.resolveCommitEnd(end)
	if err := w.validateCommitRange(commitEnd); err != nil {
		return span.Error(err)
	}

	if w.internal.Offset()+length > math.MaxUint32 {
		return span.Error(ErrOffsetOverflow)
	}
	var carried []byte
	if switchingFile {
		if carried, err = w.uncommitted(length); err != nil {
			return span.Error(err)
		}
	}
	ptr := pointer{
		Start:   w.Start,
		End:     commitEnd,
		offset:  uint32(w.internal.Offset()),
		size:    uint32(length),
		fileKey: w.fileKey,
	}
	if err := w.index(ctx, ptr, shouldPersist, g); err != nil {
		return span.Error(err)
	}
	w.committed = length

	if switchingFile {
		if err := w.rollover(ctx, commitEnd, length, carried); err != nil {
			return span.Error(err)
		}
	}

	return nil
}

// commitLength returns the committed length of the file after a commit of size bytes
// at end. It returns an error when the writer is closed, when end is after a preset
// end, or when size is out of range.
func (w *Writer) commitLength(end telem.TimeStamp, size int64) (int64, error) {
	if w.closed {
		return 0, ErrWriterClosed
	}
	if w.presetEnd && end.After(w.End) {
		return 0, errors.Newf(
			"commit timestamp %v cannot be greater than preset end timestamp %v: exceeded by a time span of %v",
			end,
			w.End,
			w.End.Span(end),
		)
	}
	length := w.internal.Len() - (w.len - size)
	if size > w.len || length < w.committed {
		return 0, errors.Wrapf(
			validate.ErrValidation,
			"commit size %d must be from %d to %d bytes",
			size,
			w.len-w.internal.Len()+w.committed,
			w.len,
		)
	}
	return length, nil
}

// index inserts or updates ptr in the index, persisting it when shouldPersist is true.
func (w *Writer) index(
	ctx context.Context,
	ptr pointer,
	shouldPersist bool,
	g *Group,
) error {
	f := lo.Ternary(w.prevCommit.IsZero(), w.idx.insert, w.idx.update)

	write, err := f(ctx, ptr, shouldPersist, g)
	if err != nil {
		return err
	}
	// The index holds the pointer even when persisting it fails, so a retry updates it.
	w.prevCommit = ptr.End
	if shouldPersist {
		return w.idx.run(write)
	}
	return nil
}

// uncommitted reads back the written bytes of the file past the first size bytes of the
// domain.
func (w *Writer) uncommitted(size int64) ([]byte, error) {
	n := w.internal.Len() - size
	if n == 0 {
		return nil, nil
	}
	buf := make([]byte, n)
	from := io.NewSectionReader(w.internal, w.internal.Offset()+size, n)
	if _, err := io.ReadFull(from, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// rollover moves the writer to a new file whose first domain starts at end, and writes
// carried there. The finished domain holds size bytes of the old file. The writer
// closes when it cannot write carried, since its new file lacks the bytes.
func (w *Writer) rollover(
	ctx context.Context,
	end telem.TimeStamp,
	size int64,
	carried []byte,
) error {
	if err := w.switchFile(ctx); err != nil {
		return err
	}
	if len(carried) > 0 {
		n, err := w.internal.Write(carried)
		w.fileSize += telem.Size(n)
		if err != nil {
			return errors.Combine(err, w.Close())
		}
	}
	w.Start = end
	w.prevCommit = 0
	if w.OnRollover != nil {
		w.OnRollover(end, size)
	}
	return nil
}

// resolveCommitEnd returns the resolved commit end, and whether a file change is
// needed.
func (w *Writer) resolveCommitEnd(end telem.TimeStamp) (telem.TimeStamp, bool) {
	// fc.Config.FileSize is the nominal file size to not exceed, in reality, this value
	// is set to 0.8 * the actual file size cap. Therefore, we only need to switch files
	// once we write to over 1.25 * that nominal value.
	if w.fileSize >= w.fc.realFileSizeCap() {
		return end, true
	}

	return lo.Ternary(w.presetEnd, w.End, end), false
}

// Close closes the writer, releasing any resources it may have been holding. Any
// uncommitted data will be discarded. Any committed, but unpersisted data will be
// persisted. Close is idempotent and is also not safe to call concurrently with any
// other writer methods.
func (w *Writer) Close() error {
	if w.closed {
		return nil
	}
	return errors.Combine(w.internal.Close(), w.release())
}

// release closes a writer that no longer holds a file handle.
func (w *Writer) release() error {
	defer w.onClose()
	w.closed = true
	if *w.EnableAutoCommit && w.AutoIndexPersistInterval > 0 {
		return w.idx.persist()
	}
	return nil
}

func (w *Writer) validateCommitRange(end telem.TimeStamp) error {
	if !w.prevCommit.IsZero() && !w.presetEnd && end.Before(w.prevCommit) {
		return errors.Wrapf(
			validate.ErrValidation,
			"commit timestamp %s must not be less than the previous commit timestamp %s: it is less by a time span of %v",
			end,
			w.prevCommit,
			end.Span(w.prevCommit),
		)
	}
	if !w.Start.Before(end) {
		return errors.Wrapf(
			validate.ErrValidation,
			"commit timestamp %s must be strictly greater than the starting timestamp %s: it is less by a time span of %v",
			end,
			w.Start,
			end.Span(w.Start),
		)
	}
	return nil
}
