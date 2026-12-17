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
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"sync"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
)

const (
	// intentsFile is the root file that makes delete intents durable. It is append only
	// and never renamed, since a rename is not durable where SyncDir does nothing.
	intentsFile = "delete-intents"
	// batchHeaderSize is the size of the header of one append: the record count, then a
	// CRC32C of the batch's file offset and its records.
	batchHeaderSize = 8
	// intentRecordSize is the size of one record: the key, then the flags.
	intentRecordSize = 8
	// flagClear marks a record that clears the intent of its key.
	flagClear uint32 = 1
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// intents holds the keys that a delete intends to drop, and the file that makes them
// durable. It is safe for concurrent use.
type intents struct {
	file xfs.File
	keys set.Set[ChannelKey]
	// err is the error of a failed append. The state of the file is then unknown, so
	// every later append fails until a restart.
	err  error
	size int64
	mu   sync.Mutex
}

// replay is the state that the batches of an intents file hold.
type replay struct {
	keys set.Set[ChannelKey]
	// size is the end of the last good batch.
	size int64
	// corrupt is the number of bad batches before the last good one.
	corrupt int
}

// openIntents opens the intents file in fs, creating it if it is missing, and replays
// its batches. A batch whose checksum fails holds nothing. The bytes after the last
// good batch are the torn tail of an append that never returned, and openIntents cuts
// them. When no intent is live, it empties the file. It also returns the number of bad
// batches before the last good one, which a torn append cannot leave.
func openIntents(fs xfs.FS) (_ *intents, corrupt int, err error) {
	file, err := fs.Open(intentsFile, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, file.Close())
		}
	}()
	// A created file is durable only once its entry in the root is.
	if err = fs.SyncDir(""); err != nil {
		return nil, 0, err
	}
	r, n, err := readIntents(file)
	if err != nil {
		return nil, 0, err
	}
	if len(r.keys) == 0 {
		r.size = 0
	}
	if r.size < n {
		if err = file.Truncate(r.size); err == nil {
			err = file.Sync()
		}
		if err != nil {
			return nil, 0, err
		}
	}
	return &intents{file: file, keys: r.keys, size: r.size}, r.corrupt, nil
}

// damagedIntentsError returns the error of corrupt damaged batches of the intents file
// before an intact one.
func damagedIntentsError(corrupt int) error {
	return errors.Wrapf(
		ErrDeletesDamaged,
		"%d damaged batches of the delete intents come before an intact one, so the "+
			"channels that they deleted keep their data",
		corrupt,
	)
}

// readIntents replays the batches of the intents file f, and returns the length of the
// read that it replayed.
func readIntents(f xfs.File) (replay, int64, error) {
	data, err := readAll(f)
	if err != nil {
		return replay{}, 0, err
	}
	r := replayIntents(data)
	if r.size < int64(len(data)) || r.corrupt > 0 {
		// One bad read must not cost an intent, so a second read comes before the
		// verdict. A failed checksum never passes by chance, so the read that keeps
		// more is the right one.
		again, err := readAll(f)
		if err != nil {
			return replay{}, 0, err
		}
		if r2 := replayIntents(again); r2.size > r.size ||
			(r2.size == r.size && r2.corrupt < r.corrupt) {
			r, data = r2, again
		}
	}
	return r, int64(len(data)), nil
}

func readAll(f xfs.File) ([]byte, error) {
	return io.ReadAll(io.NewSectionReader(f, 0, 1<<62))
}

// replayIntents replays the batches of data in order. A bad batch can have a damaged
// count, which gives no length to skip, so the replay finds the next batch whose
// checksum matches at its own offset.
func replayIntents(data []byte) replay {
	var (
		r   = replay{keys: set.New[ChannelKey]()}
		bad int
	)
	for off := 0; off+batchHeaderSize <= len(data); {
		records, ok := batchAt(data, off)
		if !ok {
			if off = nextBatch(data, off+intentRecordSize); off < 0 {
				break
			}
			bad++
			continue
		}
		for at := 0; at < len(records); at += intentRecordSize {
			key := binary.LittleEndian.Uint32(records[at:])
			if binary.LittleEndian.Uint32(records[at+4:])&flagClear != 0 {
				r.keys.Remove(key)
			} else {
				r.keys.Add(key)
			}
		}
		off += batchHeaderSize + len(records)
		r.size = int64(off)
		r.corrupt = bad
	}
	return r
}

// batchAt returns the records of the batch at off, and false when no good batch starts
// there: its count is zero or runs past data, its checksum fails, or a flag is unknown.
func batchAt(data []byte, off int) ([]byte, bool) {
	count := uint64(binary.LittleEndian.Uint32(data[off:]))
	if count == 0 ||
		count > uint64(len(data)-off-batchHeaderSize)/intentRecordSize {
		return nil, false
	}
	end := off + batchHeaderSize + int(count)*intentRecordSize
	records := data[off+batchHeaderSize : end]
	if binary.LittleEndian.Uint32(data[off+4:]) != batchCRC(int64(off), records) ||
		!knownFlags(records) {
		return nil, false
	}
	return records, true
}

// nextBatch returns the offset of the first good batch at or after from, or -1 when
// none starts there. Every batch starts at a multiple of intentRecordSize.
func nextBatch(data []byte, from int) int {
	for off := from; off+batchHeaderSize <= len(data); off += intentRecordSize {
		if _, ok := batchAt(data, off); ok {
			return off
		}
	}
	return -1
}

func knownFlags(records []byte) bool {
	for at := 0; at < len(records); at += intentRecordSize {
		if binary.LittleEndian.Uint32(records[at+4:])&^flagClear != 0 {
			return false
		}
	}
	return true
}

// batchCRC returns the checksum of the records of a batch at off.
func batchCRC(off int64, records []byte) uint32 {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(off))
	return crc32.Update(crc32.Update(0, castagnoli, b[:]), castagnoli, records)
}

// encodeBatch returns the batch of keys with flags at off.
func encodeBatch(off int64, keys []ChannelKey, flags uint32) []byte {
	buf := make([]byte, batchHeaderSize+len(keys)*intentRecordSize)
	records := buf[batchHeaderSize:]
	for i, k := range keys {
		binary.LittleEndian.PutUint32(records[i*intentRecordSize:], k)
		binary.LittleEndian.PutUint32(records[i*intentRecordSize+4:], flags)
	}
	binary.LittleEndian.PutUint32(buf, uint32(len(keys)))
	binary.LittleEndian.PutUint32(buf[4:], batchCRC(off, records))
	return buf
}

// add makes the intents of keys durable with one append and one sync.
func (in *intents) add(keys []ChannelKey) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := in.append(keys, 0); err != nil {
		return err
	}
	in.keys.Add(keys...)
	return nil
}

// clear clears the live intent of key with one append and one sync.
func (in *intents) clear(key ChannelKey) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := in.append([]ChannelKey{key}, flagClear); err != nil {
		return err
	}
	in.keys.Remove(key)
	return nil
}

// append appends one batch of the records of keys with flags, then syncs the file. The
// caller must hold in.mu.
func (in *intents) append(keys []ChannelKey, flags uint32) error {
	if in.err != nil {
		return in.err
	}
	_, err := in.file.WriteAt(encodeBatch(in.size, keys, flags), in.size)
	if err == nil {
		err = in.file.Sync()
	}
	if err != nil {
		in.err = errors.Wrap(
			err,
			"failed to append to the delete intents, so no delete can run until a restart",
		)
		return errors.Join(in.err, in.file.Close())
	}
	in.size += int64(batchHeaderSize + len(keys)*intentRecordSize)
	return nil
}

// reset empties the intents file and syncs it, which clears every intent.
func (in *intents) reset() error {
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := in.file.Truncate(0); err != nil {
		return err
	}
	if err := in.file.Sync(); err != nil {
		return err
	}
	in.keys, in.size = set.New[ChannelKey](), 0
	return nil
}

func (in *intents) has(key ChannelKey) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.keys.Contains(key)
}

func (in *intents) live() []ChannelKey {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.keys.Slice()
}

// Close closes the intents file, unless a failed append closed it.
func (in *intents) Close() error {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.err != nil {
		return nil
	}
	return in.file.Close()
}
