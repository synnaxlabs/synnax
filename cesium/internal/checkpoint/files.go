// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint

import (
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
)

// Write writes the head of generation in database db that holds s and names no part to
// the root fs. Its bytes depend on db, generation, and s alone. Write creates the file,
// sets its size, writes and syncs the body, syncs the root, then writes and syncs the
// header sector. That last sync is the commit point. On an error, Write removes the
// file with no further sync of it, and syncs the root.
func Write(fs xfs.FS, db, generation uint64, s *state.Snapshot) error {
	b := encodeHead(db, generation, s, fileChannels(s.Channels), nil, nil)
	_, err := writeFile(fs, Name(generation), b)
	return err
}

// writeFile writes the checkpoint file b to name in the root fs, as Write does a head.
// On an error, it returns true when no file of the attempt is left: the create failed,
// or the remove and the sync of the root after it succeeded.
func writeFile(fs xfs.FS, name string, b []byte) (gone bool, err error) {
	f, err := fs.Open(name, os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		return true, err
	}
	if err = errors.Join(write(fs, f, b), f.Close()); err == nil {
		return false, nil
	}
	if rmErr := fs.Remove(name); rmErr != nil {
		return false, errors.Join(err, rmErr)
	}
	if syncErr := fs.SyncDir(""); syncErr != nil {
		return false, errors.Join(err, syncErr)
	}
	return true, err
}

func write(fs xfs.FS, f xfs.File, b []byte) error {
	if err := f.Truncate(int64(len(b))); err != nil {
		return err
	}
	if _, err := f.WriteAt(b[sectorSize:], sectorSize); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := fs.SyncDir(""); err != nil {
		return err
	}
	if _, err := f.WriteAt(b[:sectorSize], 0); err != nil {
		return err
	}
	return f.Sync()
}

// Sync syncs the head of generation in the root fs, so that a head that a stopped
// process wrote but did not sync is durable. It writes nothing to the head.
func Sync(fs xfs.FS, generation uint64) (err error) {
	// FlushFileBuffers on Windows needs write access.
	f, err := fs.Open(Name(generation), os.O_RDWR)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return f.Sync()
}

// Read reads and checks the head of generation in the root fs, and returns the state
// that the head itself holds, without the records of the parts that it names. A failed
// read of the file, and a header sector, chunk table, or chunk that fails its check, is
// read a second time, and only a second failure of the same range decides. It checks
// no byte between the header sector and the body, which no checksum covers. It returns
// ErrIncomplete for a zero header sector, an error for a format this binary does not
// know, and an error that wraps place.ErrCorrupt for any other check that fails.
func Read(fs xfs.FS, generation uint64) (Header, *state.Snapshot, error) {
	h, b, err := headFormat.load(fs, Name(generation), generation)
	if err != nil {
		return Header{}, nil, err
	}
	bd, err := headFormat.parse(b, h)
	if err != nil {
		return Header{}, nil, err
	}
	h.parts = bd.parts
	return h, &state.Snapshot{
		Sequence: bd.sequence,
		Limits:   bd.limits,
		Channels: stateChannels(bd.channels),
		Intents:  bd.intents,
		Kills:    bd.kills,
	}, nil
}

// Part is a part file that ReadPart reads.
type Part struct {
	// DB is the identity of the database that wrote the part, and Switch the generation
	// of the switch that wrote it.
	DB, Switch uint64
	header     Header
	channels   []channel
}

// Channels returns the segments of p by key, in rising order of key.
func (p Part) Channels() []*state.Channel { return stateChannels(p.channels) }

// ReadPart reads and checks the part id in the root fs, as Read does a head, with no
// head to name it. The caller checks DB. It returns an error that wraps
// place.ErrCorrupt for a check that fails, a zero header sector included, and one that
// wraps os.ErrNotExist when the root lacks the part.
func ReadPart(fs xfs.FS, id uint64) (Part, error) {
	h, b, err := partFormat.load(fs, PartName(id), id)
	var bd body
	if err == nil {
		bd, err = partFormat.parse(b, h)
	}
	if err != nil {
		return Part{}, err
	}
	return Part{DB: h.DB, Switch: h.sequence, header: h, channels: bd.channels}, nil
}

// readChannels reads and checks p, a part that a head names in the root fs of database
// db, as ReadPart does. It returns the channels of the part, and an error that wraps
// place.ErrCorrupt when the part is missing or not the one that the head names.
func (p *part) readChannels(fs xfs.FS, db uint64) ([]channel, error) {
	pt, err := ReadPart(fs, p.ID)
	if errors.Is(err, errAbsent) {
		return nil, missingPart(p.ID)
	}
	if err != nil {
		return nil, err
	}
	if err = p.check(pt.header, db); err != nil {
		return nil, err
	}
	return pt.channels, nil
}

// check returns a corrupt error when h is not the header of p in database db.
func (p *part) check(h Header, db uint64) error {
	if h.DB != db || h.Generation != p.ID || h.sequence != p.Generation ||
		h.length != p.Length || h.crc != p.CRC {
		return p.mismatch()
	}
	return nil
}

func (p *part) mismatch() error {
	return partFormat.corrupt("part %d is not the part that its head names", p.ID)
}

// Only a bare EOF means the file ended. A joined error carries another failure.
func bareEOF(err error) bool {
	return reflect.ValueOf(io.EOF).Equal(reflect.ValueOf(err))
}

func readFullAt(f xfs.File, b []byte, off uint64) error {
	_, err := f.ReadAt(b, int64(off))
	if err != nil && bareEOF(err) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// errAbsent marks a file that the root lacks when load opens it, unlike a read that
// fails with os.ErrNotExist after the open.
var errAbsent = errors.Wrap(os.ErrNotExist, "file is absent")

// missingPart returns the error of a read of the part id, which a head names and the
// root lacks.
func missingPart(id uint64) error {
	return partFormat.corrupt("part %d is missing", id)
}

// load reads and checks the file name of the head of generation file, or of the part of
// identity file, as Read does a head, and returns its header and its bytes. It opens
// the file a second time after an error, and only the second error decides.
func (f *format) load(
	fs xfs.FS,
	name string,
	file uint64,
) (h Header, b []byte, err error) {
	var handle xfs.File
	open := func() (err error) {
		handle, err = fs.Open(name, os.O_RDONLY)
		return err
	}
	if err = again(open(), open); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Wrap(errAbsent, name)
		}
		return Header{}, nil, err
	}
	defer func() {
		if err = errors.Join(err, handle.Close()); err != nil {
			h, b = Header{}, nil
		}
	}()
	info, err := handle.Stat()
	if err != nil {
		return h, b, err
	}
	b = make([]byte, info.Size())
	if len(b) > 0 {
		read := func() error { return readFullAt(handle, b, 0) }
		if err = again(read(), read); err != nil {
			return h, b, err
		}
	}
	h, err = f.checkFile(handle, b, file)
	return h, b, err
}

func (f *format) checkFile(handle xfs.File, b []byte, file uint64) (Header, error) {
	readRange := func(lo, hi uint64) error {
		if lo == hi {
			return nil
		}
		return readFullAt(handle, b[lo:hi], lo)
	}
	h, err := f.decodeSector(b, file)
	if errors.Is(err, place.ErrCorrupt) || errors.Is(err, ErrIncomplete) {
		if err = readRange(0, min(sectorSize, uint64(len(b)))); err != nil {
			return Header{}, err
		}
		h, err = f.decodeSector(b, file)
	}
	if err != nil {
		return Header{}, err
	}
	if err = f.checkChunks(b, h, readRange); err != nil {
		return Header{}, err
	}
	return h, nil
}

// checkChunks checks the chunk table and each chunk of b, the file of h. It reads a
// range that fails its check again with readRange, and checks it once more.
func (f *format) checkChunks(
	b []byte,
	h Header,
	readRange func(lo, hi uint64) error,
) error {
	err := again(f.checkChunkTable(b, h), func() error {
		if err := readRange(h.chunks, h.length); err != nil {
			return err
		}
		return f.checkChunkTable(b, h)
	})
	for i := uint64(0); err == nil && i < chunkCount(h); i++ {
		lo, hi := chunkRange(h, i)
		err = again(f.checkChunk(b, h, i), func() error {
			if err := readRange(lo, hi); err != nil {
				return err
			}
			return f.checkChunk(b, h, i)
		})
	}
	return err
}

// readParts reads and checks the head of generation in the root fs, as Read does, and
// returns the parts that it names. It parses no channel record.
func readParts(fs xfs.FS, generation uint64) (set.Set[uint64], error) {
	h, b, err := headFormat.load(fs, Name(generation), generation)
	if err != nil {
		return nil, err
	}
	secs, err := headFormat.sectionsOf(b[h.table:h.chunks], h)
	if err != nil {
		return nil, err
	}
	parts, err := headFormat.parseParts(b, secs)
	if err != nil {
		return nil, err
	}
	ids := set.New[uint64]()
	for _, p := range parts {
		ids.Add(p.ID)
	}
	return ids, nil
}

// again returns nil when err is nil, and else the result of retry. A failed read and a
// failed check each get one second try, and only the second failure decides.
func again(err error, retry func() error) error {
	if err != nil {
		return retry()
	}
	return nil
}

// prepareLog makes the file of the log of generation next in the root fs when it is
// missing or not size bytes long, and removes a leftover head of generation next. It
// syncs a file of size bytes that it finds, and then the root, as it does a file that
// it makes. It removes a found file whose sync fails.
func prepareLog(fs xfs.FS, next uint64, size int64) error {
	if err := fs.Remove(Name(next)); err != nil {
		return err
	}
	info, err := fs.Stat(log.Name(next))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err != nil || info.Size() != size {
		return log.Prepare(fs, next, size)
	}
	f, err := fs.Open(log.Name(next), os.O_RDWR)
	if err != nil {
		return err
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		// A file whose sync failed is never synced again, so the next ask makes it
		// anew.
		return errors.Join(err, fs.Remove(log.Name(next)))
	}
	return fs.SyncDir("")
}

func rootFiles(fs xfs.FS) (heads, logs, parts set.Set[uint64], err error) {
	entries, err := fs.List("")
	if err != nil {
		return nil, nil, nil, err
	}
	heads, logs = set.Set[uint64]{}, set.Set[uint64]{}
	parts = set.New[uint64]()
	for _, e := range entries {
		if g, ok := generationOf(e.Name(), ".head"); ok {
			heads.Add(g)
		} else if g, ok = generationOf(e.Name(), ".log"); ok {
			logs.Add(g)
		} else if id, ok := generationOf(e.Name(), ".part"); ok {
			parts.Add(id)
		}
	}
	return heads, logs, parts, nil
}

// cleanHeads returns nil parts only if the root listing fails. Even on a later error,
// parts contains all listed IDs for the caller to reserve. The named set holds the IDs
// in the last usable predecessor. If named is nil, a retained head may name any part.
func cleanHeads(fs xfs.FS, live uint64) (parts, named set.Set[uint64], err error) {
	heads, logs, parts, err := rootFiles(fs)
	if err != nil {
		return nil, nil, err
	}
	keep, named := live, set.New[uint64]()
	for g := live - 1; g >= 1 && logs.Contains(g); g-- {
		if !heads.Contains(g) {
			continue
		}
		older, err := readParts(fs, g)
		if err == nil {
			keep, named = g, older
			break
		}
		if !errors.Is(err, ErrIncomplete) && !errors.Is(err, place.ErrCorrupt) {
			return parts, nil, err
		}
	}
	var errs []error
	for _, g := range slices.Sorted(maps.Keys(heads)) {
		if g < keep {
			errs = append(errs, fs.Remove(Name(g)))
		} else if g != keep && g != live {
			named = nil
		}
	}
	for _, g := range slices.Sorted(maps.Keys(logs)) {
		if g < keep {
			errs = append(errs, fs.Remove(log.Name(g)))
		}
	}
	// A crash must not bring back a head after its parts are gone.
	if err := errors.Join(append(errs, fs.SyncDir(""))...); err != nil {
		return parts, nil, err
	}
	return parts, named, nil
}

// removeParts returns only failed removals. The next head cleanup syncs the root again
// if the sync after a successful removal fails.
func removeParts(fs xfs.FS, ids []uint64) (failed []uint64, err error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var errs []error
	for _, id := range ids {
		if err := fs.Remove(PartName(id)); err != nil {
			failed = append(failed, id)
			errs = append(errs, err)
		}
	}
	return failed, errors.Join(append(errs, fs.SyncDir(""))...)
}

// generationOf returns the generation of a filename of 16 hex digits and suffix.
func generationOf(name, suffix string) (uint64, bool) {
	hex, ok := strings.CutSuffix(name, suffix)
	if !ok || len(hex) != 16 {
		return 0, false
	}
	g, err := strconv.ParseUint(hex, 16, 64)
	return g, err == nil
}
