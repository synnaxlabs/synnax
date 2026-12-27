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

// HistoryChange names a time range of a channel's history that changed: by a delete or
// a write before the channel's newest data, or by a change to a calculation that the
// channel depends on. OnHistoryChange reports only the first two.
type HistoryChange struct {
	// Key is the channel whose history changed.
	Key channel.Key `json:"key"`
	// TimeRange holds every sample that the change added or removed.
	TimeRange telem.TimeRange `json:"time_range"`
	// Kind is how the stored data changed. The signal to clients leaves it out, because
	// it merges the changes of a channel and also names changes to calculations.
	Kind HistoryKind `json:"-"`
}

// HistoryKind is how a HistoryChange changed the stored data.
type HistoryKind = cesium.HistoryKind

const (
	// HistoryAdded is a write of samples before the newest data of the channel.
	HistoryAdded = cesium.HistoryAdded
	// HistoryDeleted is a delete that a client asked for.
	HistoryDeleted = cesium.HistoryDeleted
	// HistoryLost is a loss of samples that no client asked for, such as a failed sync
	// of a file.
	HistoryLost = cesium.HistoryLost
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
