// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment

import (
	"sync"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

// Budget limits the open file handles of a database, and runs every sync of their files
// in one pool. To open a handle when the limit is reached, it closes the idle handle
// that was used least recently, and syncs that handle first when it has unsynced bytes.
// When every open handle is in use, the open waits for one to become idle. A held
// handle stays open outside the limit, and a Hold opens past the limit instead of
// waiting. At most width file and directory syncs run at once. A Budget is safe for
// concurrent use.
type Budget struct {
	limit int
	exec  func(f func())
	slots chan struct{}
	mu    sync.Mutex
	cond  sync.Cond
	// open counts the handles that are open, opening, or closing, apart from held ones.
	open int
	// idle is the sentinel of a ring of the open handles that no call uses, the most
	// recently used first.
	idle Handle
}

// NewBudget returns a budget of limit open handles and width syncs at once, both at
// least 1, that runs each sync on exec. exec must run every function it gets, at once
// or on another goroutine.
func NewBudget(limit, width int, exec func(f func())) (*Budget, error) {
	v := validate.New()
	v.Positive("limit", limit)
	v.Positive("width", width)
	v.NotNil("executor", exec)
	if err := v.Error(); err != nil {
		return nil, err
	}
	b := &Budget{limit: limit, exec: exec, slots: make(chan struct{}, width)}
	b.cond.L = &b.mu
	b.idle.prev, b.idle.next = &b.idle, &b.idle
	return b, nil
}

// Create creates the file name in fs, which must not exist, and returns its handle. The
// first Sync of the handle also syncs the directory of name.
func (b *Budget) Create(fs xfs.FS, name string) (*Handle, error) {
	h := &Handle{b: b, fs: fs, name: name, flag: createFlag, fresh: true}
	if _, err := h.acquire(false); err != nil {
		return nil, err
	}
	h.release(false)
	return h, nil
}

// CreateHeld creates the file name in fs, which must not exist, and returns its handle,
// which stays open outside the limit of b until Close. The first Sync of the handle
// also syncs the directory of name.
func (b *Budget) CreateHeld(fs xfs.FS, name string) (*Handle, error) {
	h := &Handle{b: b, fs: fs, name: name, flag: createFlag, fresh: true, held: true}
	if _, err := h.acquire(false); err != nil {
		return nil, err
	}
	h.release(false)
	return h, nil
}

// OpenHeld opens the file name in fs, which exists, and returns its handle, which stays
// open outside the limit of b until Close. When the file is missing, it returns the
// error of the file system marked with place.ErrCorrupt.
func (b *Budget) OpenHeld(fs xfs.FS, name string) (*Handle, error) {
	h := &Handle{b: b, fs: fs, name: name, flag: openFlag, held: true}
	if _, err := h.acquire(false); err != nil {
		return nil, err
	}
	h.release(false)
	return h, nil
}

// Open returns the handle of the file name in fs, which exists. The file opens on the
// first call that uses it. When the file is missing, that call returns the error of the
// file system marked with place.ErrCorrupt.
func (b *Budget) Open(fs xfs.FS, name string) *Handle {
	return &Handle{b: b, fs: fs, name: name, flag: openFlag}
}

// Sync makes every write to each handle of hs that returned before the call durable,
// and the directory entry of a created file, with one job per handle on the executor.
// It returns once every sync returned, with the errors of the failed syncs in the order
// of hs. A sync that fails, from any caller, marks its handle failed for good.
// errors.Is matches a failed sync of a directory with ErrDirSync.
func (b *Budget) Sync(hs []*Handle) error { return errors.Join(b.SyncEach(hs)...) }

// SyncEach syncs hs as Sync does, and returns the error of each handle at its index in
// hs, nil for a handle whose sync succeeded.
func (b *Budget) SyncEach(hs []*Handle) []error {
	var wg sync.WaitGroup
	errs := make([]error, len(hs))
	wg.Add(len(hs))
	for i, h := range hs {
		b.exec(func() {
			defer wg.Done()
			errs[i] = h.sync()
		})
	}
	wg.Wait()
	return errs
}

// do runs f in a slot of the pool, on the calling goroutine.
func (b *Budget) do(f func() error) error {
	b.slots <- struct{}{}
	defer func() { <-b.slots }()
	return f()
}

// evict syncs v when it has unsynced bytes, then closes it. The sync runs in a slot of
// the pool on the caller's goroutine, so a job of the executor never waits for another
// job. The caller holds b.mu, which evict releases while the file syncs and closes. A
// failed sync or close marks v failed.
func (b *Budget) evict(v *Handle) {
	v.unlink()
	v.busy = true
	file, written, dirty := v.file, v.written, v.failed == nil && v.written != v.synced
	b.mu.Unlock()
	var err error
	if dirty {
		err = b.do(file.Sync)
	}
	err = errors.Join(err, file.Close())
	b.mu.Lock()
	v.file, v.busy = nil, false
	b.open--
	if err != nil {
		v.fail(err)
	} else if dirty {
		v.synced = written
	}
	b.cond.Broadcast()
}
