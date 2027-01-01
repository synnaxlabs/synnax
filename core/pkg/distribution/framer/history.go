// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"context"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
)

// HistoryChange names a time range of a channel's history that changed: by a change to
// its stored data, which Kind names, by a change to a calculation or a stored channel
// that the channel depends on, or by a new unit or a new label of a unit of the
// channel. OnHistoryChange reports only changes to stored data.
type HistoryChange struct {
	// Key is the channel whose history changed.
	Key channel.Key `json:"key"`
	// TimeRange holds every sample that the change added or removed.
	TimeRange telem.TimeRange `json:"time_range"`
	// Kind is how the stored data changed. The signal to clients leaves it out, because
	// it merges the changes of a channel and also names changes to calculations.
	Kind cesium.HistoryKind `json:"-"`
	// UnitChanged is true when the channel got another unit, or a unit of it got
	// another label. A reader then asks for the unit of the channel again.
	UnitChanged bool `json:"unit_changed"`
}

const (
	// HistoryAdded is a write of samples before the newest data of the channel.
	HistoryAdded = cesium.HistoryAdded
	// HistoryDeleted is a delete that a client asked for.
	HistoryDeleted = cesium.HistoryDeleted
	// HistoryLost is a loss of samples that no client asked for, such as a failed sync
	// of a file.
	HistoryLost = cesium.HistoryLost
	// HistoryCommitted is a commit, by a writer that does not auto commit, of samples
	// that start more than a second before it. They can be the newest samples of the
	// channel. A commit that is also a HistoryAdded reports both.
	HistoryCommitted = cesium.HistoryCommitted
)

// OnHistoryChange registers handler to receive every HistoryChange to channels stored
// on this Core. Changes to channels stored on other Cores never arrive. Storage calls
// handlers after it releases its locks. The returned function unregisters the handler.
func (s *Service) OnHistoryChange(
	handler func(context.Context, HistoryChange),
) observe.Disconnect {
	return s.cfg.TS.OnHistoryChange(func(ctx context.Context, c cesium.HistoryChange) {
		handler(ctx, HistoryChange{
			Key:       channel.Key(c.Key),
			TimeRange: c.TimeRange,
			Kind:      c.Kind,
		})
	})
}
