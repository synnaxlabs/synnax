// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package names makes and reads the names of the channel directories of a database and
// of the files in them. It also reads the numbers in the names of heads, logs, and
// parts, and opens an old data file under either of its names.
package names

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	xfs "github.com/synnaxlabs/x/io/fs"
)

const (
	// Channel is the name of the file in each channel directory of the pointer log
	// layout that holds the channel.
	Channel = "channel"
	// Dropped is the name of the empty file that marks a channel directory as that of a
	// dropped key when Open would not remove it by its files alone, such as one with
	// files of the old layout. The Drop clears the intent of the key, so only the mark
	// tells the next Open.
	Dropped = "0000000000000000.dropped"
	// UndoneSuffix ends the name that an undo gives each file of the pointer log
	// layout.
	UndoneSuffix = ".undone"
	// UnrecoveredSuffix follows the name of a segment file that a repair set aside. A
	// number can follow it.
	UnrecoveredSuffix = ".unrecovered"
)

// Dir returns the name of the directory of key.
func Dir(key channel.Key) string { return strconv.FormatUint(uint64(key), 10) }

// ParseDir returns the key whose directory is name, and false for a name that Dir does
// not make, such as 07.
func ParseDir(name string) (channel.Key, bool) {
	key, err := strconv.ParseUint(name, 10, 32)
	if err != nil || Dir(channel.Key(key)) != name {
		return 0, false
	}
	return channel.Key(key), true
}

// ListDirs returns the keys of the channel directories in fs, in rising order.
func ListDirs(fs xfs.FS) ([]channel.Key, error) {
	infos, err := fs.List("")
	if err != nil {
		return nil, err
	}
	var keys []channel.Key
	for _, info := range infos {
		if key, ok := ParseDir(info.Name()); ok && info.IsDir() {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

// ParseNumber returns the number in name, a name of 16 hex digits and suffix: the
// generation of a head or a log, or the identity of a part or a segment. It returns
// false for any other name.
func ParseNumber(name, suffix string) (uint64, bool) {
	hex, ok := strings.CutSuffix(name, suffix)
	if !ok || len(hex) != 16 {
		return 0, false
	}
	n, err := strconv.ParseUint(hex, 16, 64)
	return n, err == nil
}

// Segment returns the path of the file of segment id of key.
func Segment(key channel.Key, id uint64) string {
	return fmt.Sprintf("%d/%016x.seg", key, id)
}

// Check returns the path of the check file of version 0 segment id of key.
func Check(key channel.Key, id uint64) string {
	return fmt.Sprintf("%d/%016x.chk", key, id)
}

// Data returns the path of the file that holds the samples of segment id of key: old
// data file n for a version 0 segment, whose n is not zero, and the segment file
// otherwise. Only a sealed segment has an old data file.
func Data(key channel.Key, id uint64, n uint16) string {
	if n != 0 {
		return fmt.Sprintf("%d/%d.domain", key, n)
	}
	return Segment(key, id)
}

// ParseOldData returns the number in name, the name of an old data file: a number from
// 1 to 65,535 with no leading zero, and ".domain". It returns false for any other name.
func ParseOldData(name string) (uint16, bool) {
	stem, ok := strings.CutSuffix(name, ".domain")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(stem, 10, 16)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != stem {
		return 0, false
	}
	return uint16(n), true
}

// IsSegmentOrCheck reports whether name is that of the file of a segment or of its
// check.
func IsSegmentOrCheck(name string) bool {
	return strings.HasSuffix(name, ".seg") || strings.HasSuffix(name, ".chk")
}

// IsUndone reports whether name is one that an undo gave a file of the pointer log
// layout.
func IsUndone(name string) bool { return strings.HasSuffix(name, UndoneSuffix) }

// IsUnrecovered reports whether name is that of a segment file that a repair set aside.
func IsUnrecovered(name string) bool {
	return strings.Contains(name, ".seg"+UnrecoveredSuffix)
}
