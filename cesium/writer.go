// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/control"
	"github.com/synnaxlabs/cesium/internal/resource"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer writes frames to a set of channels and commits them. A Writer is not safe for
// concurrent use.
//
// The first error that is not control.ErrUnauthorized breaks the writer: every later
// call returns that error, and Close returns it after it releases the writer. An error
// that wraps control.ErrUnauthorized leaves the writer open, so that it can regain
// control.
type Writer struct {
	// internal holds a writer for each index group, in the order of their index keys.
	internal []*idxWriter
	virtual  *virtualWriter
	// keyToIdx maps every channel key the writer is responsible for to its owning
	// idxWriter.
	keyToIdx           map[ChannelKey]*idxWriter
	updateDBControl    func(u ControlUpdate)
	authorizeEndDomain func(index ChannelKey, own map[ChannelKey]*unaryWriterState) error
	// autoCommit commits each index group right after Write writes it.
	autoCommit bool
	// err is the error that broke the writer.
	err    error
	closed bool
}

// ErrWriterClosed is returned by a call to a Writer that is closed.
var ErrWriterClosed = resource.NewClosedError("cesium.writer")

// check returns the error that a call to the writer must return before it runs.
func (w *Writer) check() error {
	if w.err != nil {
		return w.err
	}
	if w.closed {
		return ErrWriterClosed
	}
	return nil
}

// fail breaks the writer with err when err is not nil, and returns err. Callers run
// check first and pass no error that wraps control.ErrUnauthorized.
func (w *Writer) fail(err error) error {
	if err != nil {
		w.err = err
	}
	return err
}

// Sync makes the commits of the writer durable. On the old layout, it persists the
// index of each channel that the writer stores, and syncs no file.
func (w *Writer) Sync() error {
	if err := w.check(); err != nil {
		return err
	}
	return w.fail(w.persist())
}

// persist persists each index before the data channels it indexes, as Commit commits
// them, so a reopen never sees data that its index cannot resolve. It persists the
// index
// of a group that another writer writes through the DB of the index.
func (w *Writer) persist() error {
	for _, idx := range w.internal {
		if idx.writingToIdx {
			if err := idx.internal[idx.idx.ch.Key].Persist(); err != nil {
				return err
			}
		} else if err := idx.idx.db.Persist(); err != nil {
			return err
		}
		for key, u := range idx.internal {
			if key == idx.idx.ch.Key {
				continue
			}
			if err := u.Persist(); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close releases the writer and makes its commits durable, as Sync does. It does not
// commit. It returns the error that broke the writer, if any, joined with any error
// from the release. A second Close returns the same error.
func (w *Writer) Close() error {
	if w.closed {
		return w.err
	}
	w.err = errors.Combine(w.err, errors.Join(w.persist(), w.release()))
	return w.err
}

// release closes the internal writers and hands the control they free to the DB.
func (w *Writer) release() error {
	w.closed = true
	var (
		err    error
		update = ControlUpdate{
			Transfers: make([]control.Transfer, 0, len(w.internal)),
		}
	)
	for _, idx := range w.internal {
		u, errClose := idx.Close()
		if errClose != nil {
			err = errors.Join(err, errClose)
		} else {
			update.Transfers = append(update.Transfers, u.Transfers...)
		}
	}
	if w.virtual.internal != nil {
		u, errClose := w.virtual.Close()
		if errClose != nil {
			err = errors.Join(err, errClose)
		} else {
			update.Transfers = append(update.Transfers, u.Transfers...)
		}
	}
	if len(update.Transfers) > 0 {
		w.updateDBControl(update)
	}
	return err
}

// SetAuthority sets the control authority of the writer over its channels. Naming a
// data channel also moves its written index to the max across that index's data
// channels, unless the index is named explicitly.
func (w *Writer) SetAuthority(cfg WriterConfig) error {
	if err := w.check(); err != nil {
		return err
	}
	if len(cfg.Authorities) == 0 {
		return nil
	}
	if len(cfg.Authorities) != 1 &&
		len(cfg.Authorities) != len(cfg.Channels) {
		return w.fail(errors.Wrap(
			validate.ErrValidation,
			"authority count must be 1 or equal to channel count",
		))
	}
	cfg = w.propagateAuthority(cfg)
	var (
		u = ControlUpdate{
			Transfers: make([]control.Transfer, 0, len(w.internal)),
		}
		getAuth = func(ch ChannelKey) (xcontrol.Authority, bool) {
			return cfg.Authorities[0], true
		}
	)

	if len(cfg.Channels) > 0 {
		values := make(map[ChannelKey]xcontrol.Authority, len(cfg.Channels))
		for i, ch := range cfg.Channels {
			values[ch] = cfg.authority(i)
		}
		getAuth = func(ch ChannelKey) (xcontrol.Authority, bool) {
			v, ok := values[ch]
			return v, ok
		}
	}
	for _, chW := range w.virtual.internal {
		if auth, ok := getAuth(chW.Channel.Key); ok {
			if t := chW.SetAuthority(auth); t.Occurred() {
				u.Transfers = append(u.Transfers, t)
			}
		}
	}

	for _, idx := range w.internal {
		for _, chW := range idx.internal {
			if auth, ok := getAuth(chW.Channel.Key); ok {
				if t := chW.SetAuthority(auth); t.Occurred() {
					u.Transfers = append(u.Transfers, t)
				}
			}
		}
	}

	if len(u.Transfers) > 0 {
		w.updateDBControl(u)
	}
	return nil
}

// Write writes fr and returns it with the alignment and time range of each written
// series set. When the writer lacks control of some channels, Write writes the others
// and returns the frame without the refused channels, with an error that wraps
// control.ErrUnauthorized. With EnableAutoCommit, Write commits each index group right
// after it writes the group, so a failure in a later group leaves the earlier groups
// committed.
func (w *Writer) Write(ctx context.Context, fr Frame) (Frame, error) {
	if err := w.check(); err != nil {
		return Frame{}, err
	}
	var (
		unauthorized        error
		err                 error
		excludeUnauthorized []ChannelKey
	)
	for _, idx := range w.internal {
		if fr, err = idx.write(&excludeUnauthorized, fr); err != nil {
			if !errors.Is(err, xcontrol.ErrUnauthorized) {
				return Frame{}, w.fail(err)
			}
			unauthorized = err
			continue
		}
		if w.autoCommit {
			if _, err = idx.Commit(ctx); err != nil {
				if !errors.Is(err, xcontrol.ErrUnauthorized) {
					return Frame{}, w.fail(err)
				}
				unauthorized = err
			}
		}
	}
	if w.virtual.internal != nil {
		if fr, err = w.virtual.write(&excludeUnauthorized, fr); err != nil {
			if !errors.Is(err, xcontrol.ErrUnauthorized) {
				return Frame{}, w.fail(err)
			}
			unauthorized = err
		}
	}
	return fr.ExcludeKeys(excludeUnauthorized), unauthorized
}

// propagateAuthority synchronizes each idxWriter's per-data-channel authority tracking
// with the incoming SetAuthority config and augments cfg with an updated authority for
// each written index whose referencing data channels' max may have changed. Broadcast
// calls (cfg.Channels empty) are forwarded unchanged — the caller already applies the
// broadcast across every channel in the writer, including indexes — but the tracked
// state is refreshed so the next per-channel call computes correctly. Indexes the
// caller explicitly included in cfg.Channels are left untouched.
//
// propagateAuthority may append to cfg.Channels and cfg.Authorities, so a caller of
// SetAuthority must not retain or share the underlying arrays of cfg.Channels and
// cfg.Authorities.
func (w *Writer) propagateAuthority(cfg WriterConfig) WriterConfig {
	if len(cfg.Channels) == 0 {
		for _, idx := range w.internal {
			idx.broadcastDataAuth(cfg.Authorities[0])
		}
		return cfg
	}
	for _, idx := range w.internal {
		idx.setAuthExplicit = false
	}
	nExplicit := len(cfg.Channels)
	// If the caller broadcast a single authority across multiple channels, materialize
	// a per-channel authorities slice so the loop below can index Authorities[i]
	// directly and the implicit-index append loop has the right starting length.
	if len(cfg.Authorities) < nExplicit {
		auths := make([]xcontrol.Authority, nExplicit, nExplicit+len(w.internal))
		for i := range auths {
			auths[i] = cfg.Authorities[0]
		}
		cfg.Authorities = auths
	}
	for i, k := range cfg.Channels {
		idx, ok := w.keyToIdx[k]
		if !ok {
			continue
		}
		if k == idx.idx.ch.Key {
			idx.setAuthExplicit = true
			continue
		}
		idx.setDataAuth(k, cfg.Authorities[i])
	}
	for _, idx := range w.internal {
		if !idx.writingToIdx || idx.setAuthExplicit || len(idx.dataAuth) == 0 {
			continue
		}
		cfg.Channels = append(cfg.Channels, idx.idx.ch.Key)
		cfg.Authorities = append(cfg.Authorities, idx.maxDataAuth())
	}
	return cfg
}

// Commit makes the written samples available to reads and returns the end of the
// commit. When the writer lacks control of a channel with samples to commit, Commit
// returns an error that wraps control.ErrUnauthorized and a zero end, and the writer
// stays open so that it can regain control.
func (w *Writer) Commit(ctx context.Context) (telem.TimeStamp, error) {
	if err := w.check(); err != nil {
		return 0, err
	}
	var (
		maxTS        = telem.TimeStampMin
		unauthorized error
	)
	for _, idxW := range w.internal {
		ts, err := idxW.Commit(ctx)
		if errors.Is(err, xcontrol.ErrUnauthorized) {
			unauthorized = err
			continue
		}
		if err != nil {
			return 0, w.fail(err)
		}
		if ts > maxTS {
			maxTS = ts
		}
	}
	if unauthorized != nil {
		return 0, unauthorized
	}
	return maxTS, nil
}

// EndDomain commits the writer, then ends the domains of the given indexes and of the
// data channels they index. The next write to an index starts a new domain at its first
// timestamp, which frees the time before that timestamp for another writer. Indexes the
// writer does not write are ignored, and an index with no data keeps its domains.
// EndDomain returns an error that wraps control.ErrUnauthorized if another writer
// controls an index or one of its data channels. The index then keeps its domain, and
// some of its data channels may end theirs.
func (w *Writer) EndDomain(ctx context.Context, indexes ...ChannelKey) error {
	if err := w.check(); err != nil {
		return err
	}
	var unauthorized error
	for _, idx := range w.internal {
		if !idx.writingToIdx || !slices.Contains(indexes, idx.idx.ch.Key) {
			continue
		}
		if err := idx.endDomain(ctx, w.authorizeEndDomain); err != nil {
			if !errors.Is(err, xcontrol.ErrUnauthorized) {
				return w.fail(err)
			}
			unauthorized = err
		}
	}
	return unauthorized
}
