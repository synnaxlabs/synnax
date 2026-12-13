// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package oldlayout writes and reads the files of the old Cesium layout, the format of
// v0.62, for the specs of its conversion. It writes no sync, so a crash image of a
// fault file system can lose any of its writes. meta.json takes the encoding of v0.62,
// and its shape when the channel has a name.
package oldlayout

import (
	"cmp"
	"encoding/binary"
	jsonv2 "encoding/json/v2"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

const (
	metaFile    = "meta.json"
	indexFile   = "index.domain"
	counterFile = "counter.domain"
	extension   = ".domain"
	// pointerSize is the size of a record of index.domain.
	pointerSize = 26
)

// codec is the encoding of meta.json in v0.62.
var codec = json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true))

// Pointer is a record of index.domain: the time range of a domain, and where its bytes
// lie in a data file.
type Pointer struct {
	// TimeRange is the range of the samples, its end exclusive.
	telem.TimeRange
	// File is the number N of the data file N.domain that holds the bytes.
	File uint16
	// Offset and Size are the place of the bytes in the file.
	Offset, Size uint32
}

// Channel is meta.json of a channel, in the shape that v0.62 writes.
type Channel struct {
	// Name is the name of the channel. v0.62 refuses an empty name, and Cesium after
	// v0.62 writes none, so meta.json holds no name when it is empty.
	Name string `json:"name,omitempty"`
	// DataType is the type of the samples of the channel.
	DataType telem.DataType `json:"data_type"`
	// Key is the key of the channel, and the name of its directory.
	Key channel.Key `json:"key"`
	// Index is the key of the index that times the channel, or zero.
	Index channel.Key `json:"index"`
	// IsIndex is true when the channel is an index.
	IsIndex bool `json:"is_index"`
	// Virtual is true when the channel stores no samples.
	Virtual bool `json:"virtual"`
	// Concurrency is the concurrency of the writers of the channel.
	Concurrency control.Concurrency `json:"concurrency"`
	// Version is the version of the files of the channel. v0.62 writes 3.
	Version uint8 `json:"version"`
}

// Key is the directory of one channel in the old layout. The directory of a virtual
// channel holds meta.json alone, so its Counter, Pointers, and Files are empty.
type Key struct {
	// Channel is the channel that meta.json holds.
	Channel Channel
	// Counter is the value of counter.domain: the number of data files that the
	// channel made. counter.domain is empty while the channel made none.
	Counter uint32
	// Pointers are the records of index.domain, in file order.
	Pointers []Pointer
	// Files holds the bytes of each data file N.domain by N, empty files included.
	Files map[uint16][]byte
	// Leftovers holds the bytes of each other file of the directory by name, such as
	// N.domain_temp and N.domain_gc of an old compaction.
	Leftovers map[string][]byte
}

// Write writes the directory of each of keys to fs as the old layout does: meta.json
// when the directory lacks one, since the old layout writes it once at the create of
// the channel, then counter.domain, index.domain, each data file in rising order of N,
// and each leftover in rising order of name. The directory of a virtual channel gets
// meta.json and its leftovers alone, and Write fails on a virtual key that holds a
// counter, pointers, or data files. It syncs nothing.
func Write(fs xfs.FS, keys ...Key) error {
	for _, k := range keys {
		if err := writeKey(fs, k); err != nil {
			return err
		}
	}
	return nil
}

// writeKey writes the directory of k to fs.
func writeKey(fs xfs.FS, k Key) error {
	if k.Channel.Virtual &&
		(k.Counter != 0 || len(k.Pointers) > 0 || len(k.Files) > 0) {
		return errors.Newf(
			"virtual key %d holds a counter, pointers, or data files",
			k.Channel.Key,
		)
	}
	sub, err := fs.Sub(strconv.FormatUint(uint64(k.Channel.Key), 10))
	if err != nil {
		return err
	}
	if err = writeMeta(sub, k.Channel); err != nil {
		return err
	}
	if !k.Channel.Virtual {
		if err = writeDomain(sub, k); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(k.Leftovers)) {
		if err = write(sub, name, k.Leftovers[name]); err != nil {
			return err
		}
	}
	return nil
}

// writeDomain writes counter.domain, index.domain, and each data file of k to fs.
// counter.domain is empty while the counter is zero, as the old layout creates it.
func writeDomain(fs xfs.FS, k Key) error {
	var counter []byte
	if k.Counter != 0 {
		counter = binary.LittleEndian.AppendUint32(nil, k.Counter)
	}
	if err := write(fs, counterFile, counter); err != nil {
		return err
	}
	b := make([]byte, 0, pointerSize*len(k.Pointers))
	for _, p := range k.Pointers {
		b = binary.LittleEndian.AppendUint64(b, uint64(p.Start))
		b = binary.LittleEndian.AppendUint64(b, uint64(p.End))
		b = binary.LittleEndian.AppendUint16(b, p.File)
		b = binary.LittleEndian.AppendUint32(b, p.Offset)
		b = binary.LittleEndian.AppendUint32(b, p.Size)
	}
	if err := write(fs, indexFile, b); err != nil {
		return err
	}
	for _, n := range slices.Sorted(maps.Keys(k.Files)) {
		if err := write(fs, fileName(n), k.Files[n]); err != nil {
			return err
		}
	}
	return nil
}

// Read reads the directory of each channel of the old layout in fs, in rising order of
// key. It fails on a torn file: a counter.domain that holds neither 0 nor 4 bytes, or
// an index.domain that does not hold whole pointers.
func Read(fs xfs.FS) ([]Key, error) {
	infos, err := fs.List("")
	if err != nil {
		return nil, err
	}
	var keys []Key
	for _, info := range infos {
		if _, err := strconv.ParseUint(
			info.Name(),
			10,
			32,
		); err != nil ||
			!info.IsDir() {
			continue
		}
		sub, err := fs.Sub(info.Name())
		if err != nil {
			return nil, err
		}
		k, err := readKey(sub)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b Key) int {
		return cmp.Compare(a.Channel.Key, b.Channel.Key)
	})
	return keys, nil
}

// readKey reads the directory of one channel in fs.
func readKey(fs xfs.FS) (Key, error) {
	b, err := xfs.ReadFile(fs, metaFile)
	if err != nil {
		return Key{}, err
	}
	var ch Channel
	if err = codec.Decode(b, &ch); err != nil {
		return Key{}, err
	}
	k := Key{
		Channel:   ch,
		Files:     make(map[uint16][]byte),
		Leftovers: make(map[string][]byte),
	}
	if !ch.Virtual {
		if k.Counter, err = readCounter(fs, ch.Key); err != nil {
			return Key{}, err
		}
		if k.Pointers, err = readPointers(fs, ch.Key); err != nil {
			return Key{}, err
		}
	}
	infos, err := fs.List("")
	if err != nil {
		return Key{}, err
	}
	for _, info := range infos {
		name := info.Name()
		if name == metaFile ||
			(!ch.Virtual && (name == counterFile || name == indexFile)) {
			continue
		}
		b, err := xfs.ReadFile(fs, name)
		if err != nil {
			return Key{}, err
		}
		num, ok := strings.CutSuffix(name, extension)
		if n, err := strconv.ParseUint(num, 10, 16); ok && err == nil && !ch.Virtual {
			k.Files[uint16(n)] = b
		} else {
			k.Leftovers[name] = b
		}
	}
	return k, nil
}

// readCounter reads counter.domain in fs, the directory of key. An empty file holds
// zero, as the old layout reads it.
func readCounter(fs xfs.FS, key channel.Key) (uint32, error) {
	b, err := xfs.ReadFile(fs, counterFile)
	if err != nil {
		return 0, err
	}
	switch len(b) {
	case 0:
		return 0, nil
	case 4:
		return binary.LittleEndian.Uint32(b), nil
	default:
		return 0, errors.Newf(
			"%s of key %d holds %d bytes, not 4",
			counterFile,
			key,
			len(b),
		)
	}
}

// readPointers reads the pointers of index.domain in fs, the directory of key.
func readPointers(fs xfs.FS, key channel.Key) ([]Pointer, error) {
	b, err := xfs.ReadFile(fs, indexFile)
	if err != nil {
		return nil, err
	}
	if len(b)%pointerSize != 0 {
		return nil, errors.Newf(
			"%s of key %d holds %d bytes, not whole pointers of %d",
			indexFile,
			key,
			len(b),
			pointerSize,
		)
	}
	var pointers []Pointer
	for i := 0; i < len(b); i += pointerSize {
		pointers = append(pointers, Pointer{
			Start:  telem.TimeStamp(binary.LittleEndian.Uint64(b[i:])),
			End:    telem.TimeStamp(binary.LittleEndian.Uint64(b[i+8:])),
			File:   binary.LittleEndian.Uint16(b[i+16:]),
			Offset: binary.LittleEndian.Uint32(b[i+18:]),
			Size:   binary.LittleEndian.Uint32(b[i+22:]),
		})
	}
	return pointers, nil
}

// writeMeta writes meta.json of ch to fs when fs lacks one. As v0.62 does, it writes
// meta.json.tmp and renames it, with no sync.
func writeMeta(fs xfs.FS, ch Channel) error {
	exists, err := fs.Exists(metaFile)
	if err != nil || exists {
		return err
	}
	b, err := codec.Encode(ch)
	if err != nil {
		return err
	}
	tmp := metaFile + ".tmp"
	if err = write(fs, tmp, b); err != nil {
		return err
	}
	return fs.Rename(tmp, metaFile)
}

// fileName returns the name of data file n.
func fileName(n uint16) string { return strconv.FormatUint(uint64(n), 10) + extension }

// write writes b to the file name of fs, which it creates or empties first.
func write(fs xfs.FS, name string, b []byte) error {
	f, err := fs.Open(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}
