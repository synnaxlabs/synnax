// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store

import (
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/telem"
)

// Identity is the identity of a database, and what the Open that returned it did.
type Identity struct {
	// DB is the database identity, which the caller keeps and passes to WithIdentity at
	// each later Open.
	DB uint64
	// Converted is true when the Open converted the old layout.
	Converted bool
	// Unread holds the old files and channel directories that the conversion left
	// unread, in rising order of channel key, then of file number, with the index file
	// of a key first.
	Unread []UnreadFile
}

// UnreadFile is a file of the old layout with no two agreeing reads in three, or the
// directory of a channel that does not convert. A conversion leaves it unread in place,
// where an undo still finds it. It converts the channel of a file without the samples
// of that file, and no sample of a directory.
type UnreadFile struct {
	// Channel is the key of the channel of the file.
	Channel channel.Key
	// Name is the path of the file or directory from the root of the DB.
	Name string
	// Cause is why the channel of a directory does not convert. It is nil for a file.
	Cause error
	// TimeRange is the time range of the samples of the file. It is zero for the index
	// file of a channel, whose time ranges are unread, so its channel converts with no
	// samples, and for a directory.
	TimeRange telem.TimeRange
}

// HistoryKind is how a HistoryChange changed the stored data.
type HistoryKind uint8

const (
	// HistoryAdded is a write of samples before the newest data of the channel.
	HistoryAdded HistoryKind = iota + 1
	// HistoryDeleted is a delete that a caller of the DB asked for, for any reason but
	// the one of HistoryExpired.
	HistoryDeleted
	// HistoryLost is a loss of samples that no caller asked for: a failed sync took
	// committed samples out of view, or the check of converted data took out samples
	// whose stamps do not rise.
	HistoryLost
	// HistoryExpired is a delete that a caller asked for because it keeps samples only
	// for a time, and that time ended. The samples were right.
	HistoryExpired
)

// HistoryChange names a time range of a channel's stored data that changed.
type HistoryChange struct {
	// Key is the channel whose data changed.
	Key channel.Key `json:"key"`
	// TimeRange holds every sample the change added or removed.
	TimeRange telem.TimeRange `json:"time_range"`
	// Kind is how the data changed.
	Kind HistoryKind `json:"kind"`
}
