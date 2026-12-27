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
	"cmp"
	"context"
	"os"
	"path"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// pushDead takes dead, which the owner of the state pushes from its step, into cover,
// and unlinks on the executor each dead segment that the log covers and that no read
// may use.
func (e *engine) pushDead(dead []state.Dead) {
	e.cover.Lock()
	e.cover.dead = append(e.cover.dead, dead...)
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
	e.askDelete()
}

// covered unlinks, off the step of the log, the file of each dead segment whose record
// the log now covers and that no read may use.
func (e *engine) covered(sequence uint64) {
	e.cover.Lock()
	if sequence > e.cover.covered {
		e.cover.covered = sequence
		close(e.cover.advanced)
		e.cover.advanced = make(chan struct{})
	}
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// waitCovered returns once the log covers the entry of sequence, or with the error of
// ctx.
func (e *engine) waitCovered(ctx context.Context, sequence uint64) error {
	for {
		e.cover.Lock()
		covered, advanced := e.cover.covered, e.cover.advanced
		e.cover.Unlock()
		if sequence < covered {
			return nil
		}
		select {
		case <-advanced:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// readCount is a publish count that reads registered, with the number of them.
type readCount struct {
	count uint64
	reads int
}

// register registers the publish count of the state for a read, which then loads with
// State.Load, and returns it. Until unregister, cover keeps each dead segment, dropped
// part, and directory of a dropped key whose count is past the count. A file that free
// took before the call has a count at most one past it, and Load waits out that
// request.
func (e *engine) register() uint64 {
	e.cover.Lock()
	defer e.cover.Unlock()
	count := e.state.Count()
	if n := len(e.cover.reads); n > 0 && e.cover.reads[n-1].count == count {
		e.cover.reads[n-1].reads++
	} else {
		e.cover.reads = append(e.cover.reads, readCount{count: count, reads: 1})
	}
	return count
}

// unregister drops a read of count, which register returned, and unlinks on the
// executor each file that free takes after it.
func (e *engine) unregister(count uint64) {
	e.cover.Lock()
	i, found := slices.BinarySearchFunc(
		e.cover.reads,
		count,
		func(r readCount, c uint64) int { return cmp.Compare(r.count, c) },
	)
	if !found {
		e.cover.Unlock()
		panic(errors.Newf("cesium: unregister of count %d, which no read holds", count))
	}
	var free freed
	if e.cover.reads[i].reads--; e.cover.reads[i].reads == 0 {
		e.cover.reads = slices.Delete(e.cover.reads, i, i+1)
		if i == 0 {
			free = e.free()
		}
	}
	e.cover.Unlock()
	e.unlinkLater(free)
}

// freed is what free takes out of cover for an unlink: the files of dead segments, the
// directories of dropped keys, and the parts that switches dropped.
type freed struct {
	dead  []state.Dead
	dirs  []ChannelKey
	parts []uint64
}

// free takes out of cover and returns each dead segment that the log covers and that no
// read may use: no read holds it or a count below that of the segment. A segment of an
// old data file also waits for countOldFiles. It also takes each dropped part that no
// read may use in the same way, and has the part cache forget it, and each directory
// that is due. After close, it takes none, and the next Open removes the files. The
// caller holds e.cover, and passes the result to unlinkLater.
func (e *engine) free() freed {
	if e.cover.closed {
		return freed{}
	}
	var f freed
	waiting := e.cover.dead[:0]
	for _, d := range e.cover.dead {
		if d.Sequence < e.cover.covered && e.cover.unread(d.Count) &&
			(d.File == 0 || e.cover.counted) {
			f.dead = append(f.dead, d)
			e.cover.unlinking[d.Key]++
		} else {
			waiting = append(waiting, d)
		}
	}
	e.cover.dead = waiting
	e.cover.parts = slices.DeleteFunc(e.cover.parts, func(p retired) bool {
		if !e.cover.unread(p.count) {
			return false
		}
		e.ckpt.Cache().Forget(p.id)
		f.parts = append(f.parts, p.id)
		e.cover.partUnlinks++
		return true
	})
	for key := range e.cover.dropped {
		if e.cover.takeDir(key) {
			f.dirs = append(f.dirs, key)
		}
	}
	return f
}

// unread reports whether no read registered a count below count, so no read may use
// what the step that ended at count took out of the published state. The caller holds
// the lock.
func (c *cover) unread(count uint64) bool {
	return len(c.reads) == 0 || c.reads[0].count >= count
}

// retired is a part that a switch dropped from both of the last two heads, with the
// publish count of the step that took it out of the published state.
type retired struct {
	id, count uint64
}

// cover holds the dead segments whose files wait until the log covers the record that
// took them out of the state, so no crash cuts that record while the file is gone, and
// until no read may use them. It also holds the parts that switches dropped until no
// read may use them. Every entry below covered is covered. Its lock is never held while
// waiting on the owner of the state or across an unlink. The push of the owner takes it
// to append and free, which do no I/O, so the owner never waits on a read or an unlink.
type cover struct {
	sync.Mutex
	// marking orders the Drop marks in dropped with the writes of check files: dropDir
	// holds it to mark a key, and the check pass holds it from its look at the mark to
	// the close of a check file, so a check file is whole and closed before the mark or
	// never made. It is taken before the lock of cover, and held across file I/O, which
	// the lock of cover never is.
	marking sync.Mutex
	covered uint64
	dead    []state.Dead
	// advanced is closed and replaced each time covered rises.
	advanced chan struct{}
	// reads holds the publish counts that reads registered, in rising order.
	reads []readCount
	// unlinking counts the unlinks of each key that have not ended: its segments that
	// free took, and the removal of its directory. unlinked is closed and replaced each
	// time an unlink ends.
	unlinking map[ChannelKey]int
	unlinked  chan struct{}
	// dropped holds each key that a Drop took out of the state and whose directory has
	// not gone.
	dropped map[ChannelKey]droppedKey
	// closed is true once the engine closes. From then on, free takes no file.
	closed bool
	// oldFiles counts, for each old data file, the version 0 segments that name it and
	// that no unlink has taken. A conversion can split one old file into several
	// segments, so only the unlink of the last one removes the file. Until counted is
	// true, free keeps each dead segment that names an old data file, so countOldFiles
	// counts it.
	oldFiles map[oldFile]int
	counted  bool
	// parts holds the parts that switches dropped, whose files reads may still use.
	// partUnlinks counts the unlinks of parts that have not ended.
	parts       []retired
	partUnlinks int
}

// droppedKey is a key that a Drop took out of the state and whose directory has not
// gone.
type droppedKey struct {
	// count is a publish count from which no Load sees the key. No Dead names the
	// segment of a record in a part, so the directory waits for the reads below it.
	count uint64
	// taken is true once takeDir gave the directory to a removal. Only a later dropDir
	// tries a removal that failed again.
	taken bool
}

// oldFile is old data file n of key.
type oldFile struct {
	key ChannelKey
	n   uint16
}

func newCover() cover {
	return cover{
		advanced:  make(chan struct{}),
		unlinking: map[ChannelKey]int{},
		unlinked:  make(chan struct{}),
		dropped:   map[ChannelKey]droppedKey{},
		oldFiles:  map[oldFile]int{},
	}
}

// takeDir reports whether the directory of key is due: a Drop took key out of the
// state, no read may use a file in it, no segment of key is dead or in an unlink, and
// no removal took it since the last dropDir. When it is due, takeDir counts its removal
// as an unlink of key. The caller holds the lock.
func (c *cover) takeDir(key ChannelKey) bool {
	d, dropped := c.dropped[key]
	if !dropped || d.taken || !c.unread(d.count) ||
		c.unlinking[key] > 0 ||
		slices.ContainsFunc(c.dead, func(d state.Dead) bool { return d.Key == key }) {
		return false
	}
	d.taken = true
	c.dropped[key] = d
	c.unlinking[key] = 1
	return true
}

// ended wakes each wait after an unlink ends. The caller holds the lock.
func (c *cover) ended() {
	close(c.unlinked)
	c.unlinked = make(chan struct{})
}

// waitAll returns once no unlink is in flight.
func (c *cover) waitAll() {
	for {
		c.Lock()
		busy, unlinked := len(c.unlinking) > 0 || c.partUnlinks > 0, c.unlinked
		c.Unlock()
		if !busy {
			return
		}
		<-unlinked
	}
}

// unlinkLater unlinks what free took on the executor, then removes each directory that
// is due, and sends each failure to the error handler. It cannot take the lock of the
// keys there: a Delete holds that lock while it waits for a step that the executor
// runs.
func (e *engine) unlinkLater(f freed) {
	if len(f.dead) == 0 && len(f.dirs) == 0 && len(f.parts) == 0 {
		return
	}
	e.exec(func() {
		if err := e.unlinkParts(f.parts); err != nil {
			e.errorHandler(errors.Mark(
				errors.Wrap(err, "failed to remove a part that a switch dropped"),
				ErrCleanFailed,
			))
		}
		dirs, err := e.unlink(f.dead)
		dirs = append(dirs, f.dirs...)
		if err != nil {
			e.errorHandler(errors.Mark(
				errors.Wrap(err, "failed to unlink the file of a dead segment"),
				ErrCleanFailed,
			))
		}
		for _, key := range dirs {
			if err = e.removeDir(key); err != nil {
				e.errorHandler(removeFailedError(key, err))
			}
		}
	})
}

// unlink closes the read handles of each segment of dead, which free took, and removes
// its check file, and its file once no other segment names the file. It tries every
// removal, then ends the unlink of each segment, and returns the keys whose directory
// is due. The orphan pass of the next Open removes a segment or check file that unlink
// fails to remove. An old data file stays.
func (e *engine) unlink(dead []state.Dead) ([]ChannelKey, error) {
	if len(dead) == 0 {
		return nil, nil
	}
	var err error
	for _, d := range dead {
		segErr := e.files.closeSegment(d.Key, d.Segment)
		if e.lastOfFile(d) {
			segErr = errors.Join(segErr, e.files.remove(d.Key, d.Segment, d.File))
		}
		if d.Checked {
			segErr = errors.Join(segErr, e.fs.Remove(names.Check(d.Key, d.Segment)))
		}
		if segErr != nil {
			err = errors.Join(err, errors.Wrapf(
				segErr,
				"segment %d of channel %d",
				d.Segment,
				d.Key,
			))
		}
	}
	var dirs []ChannelKey
	e.cover.Lock()
	for _, d := range dead {
		if e.cover.unlinking[d.Key]--; e.cover.unlinking[d.Key] > 0 {
			continue
		}
		delete(e.cover.unlinking, d.Key)
		if e.cover.takeDir(d.Key) {
			dirs = append(dirs, d.Key)
		}
	}
	e.cover.ended()
	e.cover.Unlock()
	e.rewrites.removed()
	return dirs, err
}

// countOldFiles adds the deaths that replay queued to the live counts. No new delete
// can start until the orphan pass ends. A failed scan leaves the files of each key
// it could not count, or all old files when files is nil.
func (e *engine) countOldFiles(files map[oldFile]int, unread set.Set[ChannelKey]) {
	for f := range files {
		if unread.Contains(f.key) {
			delete(files, f)
		}
	}
	e.cover.Lock()
	if files == nil {
		files = make(map[oldFile]int)
	} else {
		for _, d := range e.cover.dead {
			if d.File != 0 && !unread.Contains(d.Key) {
				files[oldFile{key: d.Key, n: d.File}]++
			}
		}
	}
	e.cover.oldFiles, e.cover.counted = files, true
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// lastOfFile reports whether no other segment names the file of d: always for a segment
// file, and for an old data file once the unlink of each version 0 segment that names
// it has taken it.
func (e *engine) lastOfFile(d state.Dead) bool {
	if d.File == 0 {
		return true
	}
	f := oldFile{key: d.Key, n: d.File}
	e.cover.Lock()
	defer e.cover.Unlock()
	n := e.cover.oldFiles[f]
	if n == 0 {
		return false
	}
	if n > 1 {
		e.cover.oldFiles[f] = n - 1
		return false
	}
	delete(e.cover.oldFiles, f)
	return true
}

// unlinkParts removes the file of each part of ids, which free took, then syncs the
// root, and ends their unlinks. It tries every removal. The next Open removes a part
// that unlinkParts fails to remove.
func (e *engine) unlinkParts(ids []uint64) error {
	if len(ids) == 0 {
		return nil
	}
	var err error
	for _, id := range ids {
		err = errors.Join(err, e.fs.Remove(checkpoint.PartName(id)))
	}
	err = errors.Join(err, e.fs.SyncDir(""))
	e.cover.Lock()
	e.cover.partUnlinks -= len(ids)
	e.cover.ended()
	e.cover.Unlock()
	return err
}

// dropDir removes the directory of key, which a Drop that the log covers took out of
// the state, once no read may use a file in it and no segment of key is dead or in an
// unlink: at once, or after the last such read or unlink. Until the removal ends,
// dropping reports true for key.
func (e *engine) dropDir(key ChannelKey) error {
	e.cover.marking.Lock()
	e.cover.Lock()
	e.cover.dropped[key] = droppedKey{count: e.state.Count()}
	due := e.cover.takeDir(key)
	e.cover.Unlock()
	e.cover.marking.Unlock()
	if !due {
		return nil
	}
	return e.removeDir(key)
}

// errUnsynced marks a failed sync after the files of a key went: a sync of the root
// after its directory went, or of a directory that keeps the files of an undo.
var errUnsynced = errors.New("files removed before a failed sync")

// removeDir closes the read handles of key, removes its directory with the files in it,
// as removeLogDir does, and ends its unlink, which takeDir counted. No unlink of a Dead
// closed the handles of a segment that only a part held. It sends a failed close to the
// error handler. A key whose files fail to go stays dropped until a later dropDir or
// the next Open. A failed sync after its files went is marked with errUnsynced.
func (e *engine) removeDir(key ChannelKey) error {
	if err := e.files.closeKey(key); err != nil {
		e.errorHandler(removeFailedError(key, err))
	}
	kept, err := removeLogDir(e.fs, names.Dir(key))
	gone := err == nil || errors.Is(err, errUnsynced)
	if err == nil && !kept {
		if err = e.fs.SyncDir(""); err != nil {
			err = errors.Mark(err, errUnsynced)
		}
	}
	e.cover.Lock()
	delete(e.cover.unlinking, key)
	if gone {
		delete(e.cover.dropped, key)
	}
	e.cover.ended()
	e.cover.Unlock()
	return err
}

// droppingKeys returns the keys for which dropping reports true: in left those whose
// last removal ended and left the directory, and in waiting the others.
func (e *engine) droppingKeys() (waiting, left set.Set[ChannelKey]) {
	e.cover.Lock()
	defer e.cover.Unlock()
	waiting, left = set.New[ChannelKey](), set.New[ChannelKey]()
	for key, d := range e.cover.dropped {
		if d.taken && e.cover.unlinking[key] == 0 {
			left.Add(key)
		} else {
			waiting.Add(key)
		}
	}
	return waiting, left
}

// dropping reports whether a Drop took key out of the state and the removal of its
// directory has not ended.
func (e *engine) dropping(key ChannelKey) bool {
	e.cover.Lock()
	defer e.cover.Unlock()
	_, dropped := e.cover.dropped[key]
	return dropped
}

// createChecks writes b to the check file name of key, and syncs and closes it, under
// the lock that a Drop takes to mark key. A Drop then never removes the directory of
// key while the file is open or not yet made. It writes nothing once a Drop took key.
func (e *engine) createChecks(key ChannelKey, name string, b []byte) error {
	e.cover.marking.Lock()
	defer e.cover.marking.Unlock()
	if e.dropping(key) {
		return errors.Wrapf(state.ErrStale, "a Drop took key %d before the write of %s",
			key, name)
	}
	f, err := e.fs.Open(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if errors.Is(err, os.ErrNotExist) {
		return errors.Wrapf(state.ErrStale, "a Drop took key %d before the write of "+
			"%s: %v", key, name, err)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// rewriteSignal wakes the owner of the rewrites when the engine made a candidate, or
// freed the disk space that the last pass lacked.
type rewriteSignal struct {
	wake chan struct{}
	// starved is true when the last pass ended for want of disk space, and removals
	// counts the calls of removed.
	starved  atomic.Bool
	removals atomic.Uint64
	// mu guards tracked and changed.
	mu sync.Mutex
	// tracked holds the keys of the old data files, and changed the time range of the
	// records of each of them that changed since the last takeChanged.
	tracked set.Set[ChannelKey]
	changed map[ChannelKey]telem.TimeRange
}

func newRewriteSignal() rewriteSignal {
	return rewriteSignal{
		wake:    make(chan struct{}, 1),
		tracked: set.New[ChannelKey](),
		changed: make(map[ChannelKey]telem.TimeRange),
	}
}

// track makes r keep the changes of key.
func (r *rewriteSignal) track(key ChannelKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tracked.Add(key)
}

// change tells r that the state changed records of key in tr, and returns at once.
func (r *rewriteSignal) change(key ChannelKey, tr telem.TimeRange) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.tracked.Contains(key) {
		return
	}
	if last, ok := r.changed[key]; ok {
		tr = last.Union(tr)
	}
	r.changed[key] = tr
}

// takeChanged returns the changes of the tracked keys since the last call.
func (r *rewriteSignal) takeChanged() map[ChannelKey]telem.TimeRange {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := r.changed
	r.changed = make(map[ChannelKey]telem.TimeRange)
	return changed
}

// signal asks for a look for candidates, and returns at once.
func (r *rewriteSignal) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// removed tells r that segment files are gone, and returns at once. It signals when the
// last pass ended for want of disk space.
func (r *rewriteSignal) removed() {
	r.removals.Add(1)
	if r.starved.Swap(false) {
		r.signal()
	}
}

// starve keeps that a pass ended for want of disk space. removals is the count from
// before the pass, as the space can have come after the copy that found none.
func (r *rewriteSignal) starve(removals uint64) {
	r.starved.Store(true)
	if r.removals.Load() != removals {
		r.signal()
	}
}

// removeFailedError returns err, a failed removal of the files of the deleted key,
// marked with ErrRemoveFailed.
func removeFailedError(key ChannelKey, err error) error {
	return channel.Wrap(key, errors.Mark(
		errors.Wrap(err, "failed to remove the files of a deleted channel"),
		ErrRemoveFailed,
	))
}

// removeLogDir removes the channel directory name from fs, with the files in it, and
// reports whether it kept the directory. It keeps the files of an undone pointer log
// layout and the segment files that a repair set aside, and then syncs the directory
// so that the removals of the other files last. A failed sync is marked with
// errUnsynced. It removes names.Dropped only once the removals of the other files last,
// so a removal that a crash or a failed sync cuts short leaves it for the next Open. A
// missing directory counts as removed.
func removeLogDir(fs xfs.FS, name string) (kept bool, err error) {
	entries, err := fs.List(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	dropped := false
	for _, e := range entries {
		dropped = dropped || e.Name() == names.Dropped
		kept = kept || names.IsUndone(e.Name()) || names.IsUnrecovered(e.Name())
	}
	if !kept && !dropped {
		return false, fs.Remove(name)
	}
	for _, e := range entries {
		file := e.Name()
		if names.IsUndone(file) || names.IsUnrecovered(file) || file == names.Dropped {
			continue
		}
		if err = fs.Remove(path.Join(name, file)); err != nil {
			return true, err
		}
	}
	if err = fs.SyncDir(name); err != nil {
		return true, errors.Mark(err, errUnsynced)
	}
	if !dropped {
		return true, nil
	}
	if !kept {
		return false, fs.Remove(name)
	}
	if err = fs.Remove(path.Join(name, names.Dropped)); err != nil {
		return true, err
	}
	if err = fs.SyncDir(name); err != nil {
		return true, errors.Mark(err, errUnsynced)
	}
	return true, nil
}
