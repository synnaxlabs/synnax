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

	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
)

// HistoryChange names a time range of a channel's stored data that changed: by a
// delete, by a write before the channel's newest data, by a failed sync that took
// committed samples out of view, or by the check of converted data that took out
// samples whose stamps do not rise.
type HistoryChange struct {
	// Key is the channel whose data changed.
	Key ChannelKey `json:"key"`
	// TimeRange holds every sample the change added or removed.
	TimeRange telem.TimeRange `json:"time_range"`
}

// OnHistoryChange registers handler to receive every HistoryChange. The DB calls
// handlers after it releases its locks, so a handler may call the DB. The returned
// function unregisters the handler.
func (db *DB) OnHistoryChange(
	handler func(context.Context, HistoryChange),
) observe.Disconnect {
	db.guard.check()
	return db.historyChanges.OnChange(handler)
}
