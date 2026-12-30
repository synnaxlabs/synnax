// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
)

// Unsent is a time of a channel that a stream task still sends to Sift from storage.
type Unsent struct {
	// Task is the name of the stream task.
	Task string
	// Channel is the channel that the task sends.
	Channel channel.Key
	// TimeRange holds every stored sample that Sift has not confirmed.
	TimeRange telem.TimeRange
}

// Unsent returns what each stream task still sends to Sift, whether or not the task
// runs. A task that never started sends nothing from storage.
func (f *Factory) Unsent(ctx context.Context) ([]Unsent, error) {
	f.progress.save(ctx)
	var unsent []Unsent
	err := f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var tasks []task.Task
		if err := f.cfg.Task.NewRetrieve().
			Where(task.MatchTypes(StreamTaskType)).
			Entries(&tasks).
			Exec(ctx, snap); err != nil {
			return err
		}
		for _, t := range tasks {
			var s ProgressStatus
			err := retrieveProgress(ctx, f.cfg, snap, t.Key, &s)
			if errors.Is(err, query.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			var cfg StreamConfig
			if err = t.Config.Unmarshal(&cfg); err != nil {
				return errors.Wrapf(err, "failed to read the config of %s", t)
			}
			add := func(key channel.Key, tr telem.TimeRange) {
				if slices.Contains(cfg.Channels, key) {
					unsent = append(unsent, Unsent{
						Task: t.Name, Channel: key, TimeRange: tr,
					})
				}
			}
			for _, p := range s.Details.Positions {
				add(p.Channel, p.Time.Range(telem.TimeStampMax))
			}
			for _, fill := range s.Details.Fills {
				add(fill.Channel, fill.TimeRange)
			}
		}
		return nil
	})
	return unsent, err
}
