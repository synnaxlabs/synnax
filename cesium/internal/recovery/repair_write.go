// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package recovery

import (
	"context"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
)

// damagedSuffix ends the name of each damaged file that a repair keeps aside.
const damagedSuffix = ".damaged"

// write commits the repair. First it renames each unrecovered segment file, the file
// of each bad part, and each part file of the bad files aside and syncs their
// directories, so no orphan pass after a crash removes a file that the repair keeps.
// Then it writes the log of the next generation with one Restart frame, then the head
// of that generation with the repaired state. The header sector of the head is the
// commit point. Last it renames each log with a bad frame and each other bad file of
// the report aside, and syncs the root. ctx ends the
// repair only before the first write.
func (rp *repairer) write(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	snapshot := rp.state.ReplaySnapshot()
	if rp.r.headless != nil || len(rp.rep.BadParts) > 0 {
		unpart(snapshot)
	}
	parts, err := rp.r.partLimit()
	if err != nil {
		return err
	}
	snapshot.Limits.Parts = max(snapshot.Limits.Parts, parts)
	if err = rp.setAsideFiles(); err != nil {
		return err
	}
	if err = rp.setAsideParts(); err != nil {
		return err
	}
	if err = rp.setAsideBadParts(); err != nil {
		return err
	}
	g := rp.next
	if err = log.Prepare(rp.fs, g, rp.r.LogSize); err != nil {
		return err
	}
	rp.r.Gen = g - 1
	prev, err := rp.r.next()
	if err != nil {
		return err
	}
	if err = rp.r.restartFrame(prev); err != nil {
		return err
	}
	if err = rp.writeHead(g, snapshot); err != nil {
		return err
	}
	rp.rep.Repaired, rp.rep.Generation = true, g
	if err = rp.setAsideDamaged(); err != nil {
		return CommittedError{Report: rp.rep, Err: errors.Wrapf(
			err,
			"the repair committed and the database opens, but the repair did not set "+
				"each damaged file aside. A log switch removes a log with a bad frame, so "+
				"copy %s before the next open to keep its bytes",
			strings.Join(rp.damagedFiles(), ", "),
		)}
	}
	return nil
}

// damagedFiles returns the name of each log with a bad frame, in log order, and then
// each bad file of the report.
func (rp *repairer) damagedFiles() []string {
	var files []string
	add := func(name string) {
		if !slices.Contains(files, name) {
			files = append(files, name)
		}
	}
	for _, bf := range rp.rep.BadFrames {
		add(log.Name(bf.Generation))
	}
	for _, bf := range rp.rep.BadFiles {
		if bf.Name == "" {
			add(bf.File)
		}
	}
	return files
}

// lostHeadsReason is the reason of each segment file and each part file of a root whose
// heads and logs are lost.
const lostHeadsReason = "the heads and logs of its database are lost"

// listLost lists as unrecovered each segment file of the root of rp, a root whose
// heads and logs are lost, and as bad each part file, which holds the records of those
// segments.
func (rp *repairer) listLost() error {
	keys, err := names.ListDirs(rp.fs)
	if err != nil {
		return err
	}
	infos, err := rp.fs.List("")
	if err != nil {
		return err
	}
	for _, info := range infos {
		if id, ok := names.ParseNumber(info.Name(), ".part"); ok && !info.IsDir() {
			rp.rep.BadParts = append(
				rp.rep.BadParts,
				BadPart{ID: id, Reason: lostHeadsReason},
			)
		}
	}
	for _, key := range keys {
		infos, err := rp.fs.List(names.Dir(key))
		if err != nil {
			return err
		}
		for _, info := range infos {
			id, ok := names.ParseNumber(info.Name(), ".seg")
			if !ok || info.IsDir() {
				continue
			}
			rp.unrecover(orphan{key: key, id: id, size: info.Size()}, lostHeadsReason)
		}
	}
	rp.rep.sort()
	return nil
}

// writeLost makes a new database in the root of rp, whose heads and logs are lost. It
// renames each segment file and each part file aside first, so that neither the orphan
// pass nor a log switch of the new database removes them, then writes head 1 and log 1
// with a new identity, which the identity store gets before head 1 commits, as a create
// does. ctx ends the repair only before the first write.
func (rp *repairer) writeLost(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := rp.setAsideFiles(); err != nil {
		return err
	}
	if err := rp.setAsideParts(); err != nil {
		return err
	}
	if err := rp.r.Create(rp.cfg); err != nil {
		return err
	}
	if err := rp.r.Commit(rp.cfg, &state.Snapshot{}); err != nil {
		return err
	}
	rp.rep.Repaired, rp.rep.Generation = true, 1
	return nil
}

// writeHead writes the head of generation g that holds snapshot, with the parts that
// the head of recovery names, as a switch does. When no head passes, the head names no
// part, and writeHead removes no file.
func (rp *repairer) writeHead(g uint64, snapshot *state.Snapshot) error {
	if rp.r.headless != nil {
		// With no older head that passes, the clean of a switch removes every log below
		// g, the bad logs included.
		return checkpoint.Write(rp.fs, rp.r.DB, g, snapshot)
	}
	rp.ckpt.Head(g, snapshot)
	// The owner runs the queued head, then stops, once its context is done.
	done, cancel := context.WithCancel(context.Background())
	cancel()
	rp.ckpt.Run(done)
	return rp.failed
}

// unpart takes the part tags and the kills out of s, for a head that names no part. A
// key that only parts held leaves s.
func unpart(s *state.Snapshot) {
	chs := s.Channels[:0]
	for _, ch := range s.Channels {
		segs := make([]state.Segment, 0, ch.Len())
		for seg := range ch.All() {
			c := *seg
			c.Part = 0
			segs = append(segs, c)
		}
		if len(segs) > 0 {
			chs = append(chs, state.NewChannel(ch.Key, segs...))
		}
	}
	s.Channels, s.Kills = chs, nil
}

// setAsideDamaged renames each log of the report with a bad frame, and each bad file
// that setAsideBadParts did not rename, with the suffix .damaged, then syncs the root,
// and sets the names that it used in the report. It must not rename a head or a log
// before the commit: a root with no head reads as new.
func (rp *repairer) setAsideDamaged() error {
	// A log can be in both lists.
	renamed := make(map[string]string)
	setAside := func(file string) (string, error) {
		if name, ok := renamed[file]; ok {
			return name, nil
		}
		exists, err := rp.fs.Exists(file)
		if err != nil || !exists {
			return "", err
		}
		renamed[file], err = renameAside(rp.fs, file, damagedSuffix)
		return renamed[file], err
	}
	var err error
	for i := range rp.rep.BadFrames {
		bf := &rp.rep.BadFrames[i]
		if bf.Name, err = setAside(log.Name(bf.Generation)); err != nil {
			return err
		}
	}
	for i := range rp.rep.BadFiles {
		bf := &rp.rep.BadFiles[i]
		if bf.Name != "" {
			continue
		}
		if bf.Name, err = setAside(bf.File); err != nil {
			return err
		}
	}
	return rp.fs.SyncDir("")
}

// setAsideBadParts renames each part file of the bad files of the report aside and
// syncs the root. It runs before the commit point, as the first open after the commit
// removes each part file that the new head does not name.
func (rp *repairer) setAsideBadParts() error {
	renamed := false
	for i := range rp.rep.BadFiles {
		bf := &rp.rep.BadFiles[i]
		if _, ok := names.ParseNumber(bf.File, ".part"); !ok {
			continue
		}
		exists, err := rp.fs.Exists(bf.File)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if bf.Name, err = renameAside(rp.fs, bf.File, damagedSuffix); err != nil {
			return err
		}
		renamed = true
	}
	if !renamed {
		return nil
	}
	return rp.fs.SyncDir("")
}

// setAsideFiles renames each unrecovered segment file of the report with the suffix
// .unrecovered, unless an earlier repair did, then syncs each channel directory that it
// changed, and sets the name of each file in the report.
func (rp *repairer) setAsideFiles() error {
	dirs := set.New[channel.Key]()
	for i, f := range rp.rep.Unrecovered {
		if f.file != 0 {
			continue
		}
		if rp.aside.Contains(f.Segment) {
			rp.rep.Unrecovered[i].Name = names.Segment(f.Key, f.Segment) +
				names.UnrecoveredSuffix
			continue
		}
		name, err := renameAside(
			rp.fs,
			names.Segment(f.Key, f.Segment),
			names.UnrecoveredSuffix,
		)
		if err != nil {
			return err
		}
		rp.rep.Unrecovered[i].Name = name
		dirs.Add(f.Key)
	}
	for _, key := range slices.Sorted(maps.Keys(dirs)) {
		if err := rp.fs.SyncDir(names.Dir(key)); err != nil {
			return err
		}
	}
	return nil
}

// setAsideParts renames the file of each bad part of the report with the suffix
// .damaged, then syncs the root, and sets the name that it used in the report. A
// missing file stays missing.
func (rp *repairer) setAsideParts() error {
	if len(rp.rep.BadParts) == 0 {
		return nil
	}
	for i, bp := range rp.rep.BadParts {
		name := checkpoint.PartName(bp.ID)
		exists, err := rp.fs.Exists(name)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if rp.rep.BadParts[i].Name, err = renameAside(
			rp.fs,
			name,
			damagedSuffix,
		); err != nil {
			return err
		}
	}
	return rp.fs.SyncDir("")
}

// AsideStem returns the name of the segment file that a repair renamed to name, or name
// when name is not such a file. Only a later repair reads a segment file that a repair
// set aside, so only that file leaves its database at an undo.
func AsideStem(name string) string {
	base := name
	if head, tail, ok := strings.CutLast(name, "."); ok {
		if _, err := strconv.ParseUint(tail, 10, 64); err == nil {
			base = head
		}
	}
	if stem, ok := strings.CutSuffix(base, names.UnrecoveredSuffix); ok &&
		strings.HasSuffix(stem, ".seg") {
		return stem
	}
	return name
}

// renameAside renames name in fs to name with suffix, or with suffix and the next free
// .<k> when that name is in use, so it never replaces a file, and returns the name that
// it used.
func renameAside(fs xfs.FS, name, suffix string) (string, error) {
	to := name + suffix
	for k := 1; ; k++ {
		used, err := fs.Exists(to)
		if err != nil {
			return "", err
		}
		if !used {
			break
		}
		to = name + suffix + "." + strconv.Itoa(k)
	}
	return to, xfs.Replace(fs, name, to)
}

// restartFrame writes one frame of a Restart entry at the start of the frames of the
// log of r.Gen, which links to prev, and syncs it.
func (r *Recovery) restartFrame(prev uint32) error {
	var e log.Entry
	e.Add(&log.Restart{})
	frame := log.Frame{
		Count:    1,
		Sequence: r.Pos.Sequence,
		PrevCRC:  prev,
		Entries:  e.Bytes(),
	}
	b := frame.Append(nil, r.DB, r.Gen, log.FramesStart)
	f, err := r.FS.Open(log.Name(r.Gen), os.O_RDWR)
	if err != nil {
		return err
	}
	if _, err = f.WriteAt(b, log.FramesStart); err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
