// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log

import (
	"time"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// nextFile is what a log knows of the file of the next log.
type nextFile struct {
	// ready is the newest generation whose file is ready.
	ready uint64
	// err is the last failure of the file, in its Prepare, at its open, or at its
	// header, at failedAt. It is nil before a failure and once the file is ready.
	err      error
	failedAt time.Time
	// asked is true while the log waits for the answer to a Prepare that it asked again
	// after a failure.
	asked bool
}

// Prepared reports that the file of the log of generation next is ready, or the error
// that kept it from being made. The log switches to a ready file before a frame that
// would pass three quarters of the live log or that follows a Commit that did not fit,
// or at once for a Switch that waits for it. Entries that wait for the file go on at
// the next step. After an error, it asks for the file again on the first such frame at
// least PrepareRetry later, and the entries that wait are refused or go as when the
// file is full.
func (l *Log) Prepared(next uint64, err error) {
	l.mu.Lock()
	if err != nil {
		l.mu.next = nextFile{
			ready:    min(l.mu.next.ready, next-1),
			err:      errors.Wrapf(err, "the file of log %d is not ready", next),
			failedAt: l.cfg.Clock.Now(),
		}
	} else {
		l.mu.next = nextFile{ready: max(l.mu.next.ready, next)}
	}
	wake := l.mu.switchAsked || l.mu.held
	l.mu.Unlock()
	if wake {
		l.loop.Wake()
	}
}

// Switch asks the log to switch to the next log at the next step of the owner in which
// the live log holds an entry and the file of the next log is ready. It returns at
// once.
func (l *Log) Switch() {
	l.mu.Lock()
	l.mu.switchAsked = true
	l.mu.Unlock()
	l.loop.Wake()
}

// switchIfAsked switches to the next log when a Switch waits, the live log holds an
// entry, and the file of the next log is ready.
func (l *Log) switchIfAsked() {
	l.mu.Lock()
	asked := l.mu.switchAsked
	l.mu.Unlock()
	if !asked || !l.written {
		return
	}
	if ready, err := l.nextReady(); err != nil || !ready {
		return
	}
	l.advance()
}

// nextReady reports whether the file of the next log is ready, and asks for it again
// once PrepareRetry passed after a failed one. It returns the error of a failed log.
func (l *Log) nextReady() (bool, error) {
	next := l.gen + 1
	l.mu.Lock()
	file := &l.mu.next
	failed, ready := l.mu.err, file.ready >= next
	retry := !ready && file.err != nil && !file.asked &&
		l.cfg.Clock.Now().Sub(file.failedAt) >= l.cfg.PrepareRetry
	file.asked = file.asked || retry
	l.mu.Unlock()
	if failed != nil {
		return false, failed
	}
	if retry {
		l.cfg.Prepare(next)
	}
	return ready, nil
}

// switchIfReady flushes the batch with flush and switches to the next log when its file
// is ready, so a batch past three quarters goes on while it is not. It returns the
// error of a failed log, after a flush.
func (l *Log) switchIfReady(flush func()) error {
	if ready, err := l.nextReady(); err == nil && !ready {
		return nil
	}
	flush()
	// The flush can fail the log, which then must not switch.
	if err := l.failure(); err != nil {
		return err
	}
	l.advance()
	return l.failure()
}

// advance switches to the next log, whose file is ready: it writes and syncs both
// header copies of it, reports the switch, and asks for the log after it. When the file
// does not open, as while another program holds it, or the header does not reach it, as
// on a full disk, the live log goes on. Any other error fails the log.
func (l *Log) advance() {
	next := l.gen + 1
	old := l.file
	file, size, err := l.openFile(next)
	if err != nil {
		// The file holds no header, so the live log can go on beside it.
		l.Prepared(next, err)
		return
	}
	if err = l.begin(file, size, next); err != nil {
		l.discardNext(err)
		return
	}
	l.mu.Lock()
	l.mu.switchAsked = false
	l.mu.Unlock()
	if err = old.Close(); err != nil {
		l.fail(err)
		return
	}
	l.cfg.OnSwitched(next)
	l.cfg.Prepare(next + 1)
}

// discardNext removes the file of the next log, whose header failed with err, so the
// log asks for it again as after a failed Prepare. Recovery refuses a live log that
// went on past the frame that a later header links to, so the removal must be durable
// before the next frame. A failed sync, or a removal that is not durable, fails the
// log.
func (l *Log) discardNext(err error) {
	if errors.Is(err, ErrSyncFailed) {
		l.fail(err)
		return
	}
	next := l.gen + 1
	rmErr := xfs.Remove(l.cfg.FS, Name(next))
	if rmErr == nil {
		rmErr = l.cfg.FS.SyncDir("")
	}
	if rmErr != nil {
		l.fail(errors.Join(ErrSyncFailed, rmErr, err))
		return
	}
	l.Prepared(next, err)
}
