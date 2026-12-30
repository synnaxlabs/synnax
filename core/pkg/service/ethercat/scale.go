// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// ScaleMigration returns the migration that moves the scales that a read config held
// before scales were records into records.
func (s *Service) ScaleMigration(names config.TaskNames) gorp.Migration {
	return config.StagedMigration(
		"v63_ethercat_read_scales",
		v4.StagedScalesKVPrefix,
		names,
		func(
			ctx context.Context,
			tx gorp.Tx,
			ins alamos.Instrumentation,
			task string,
			cfg *ReadConfig,
			staged scale.InlineList,
		) error {
			cfg.Inline = &staged
			create, err := s.liftScales(ctx, tx, ins, task, cfg)
			if err != nil || create == nil {
				return err
			}
			return create(ctx, tx)
		},
	)
}

// liftScales points the channels of c at a new record for each of its inline scales,
// and clears them. task is the name of the task of c. It returns the write that creates
// the records, or nil when there are none.
func (s *Service) liftScales(
	ctx context.Context,
	snap gorp.Snapshot,
	ins alamos.Instrumentation,
	task string,
	c *ReadConfig,
) (func(context.Context, gorp.Tx) error, error) {
	list := c.Inline
	c.Inline = nil
	return s.scales.LiftInline(ctx, snap, ins, s.channels, task, list, inlineInputs(c))
}

// inlineInputs returns the channels of c that can take a scale. The unit of a PDO entry
// is not known.
func inlineInputs(c *ReadConfig) []scale.InlineInput {
	inputs := make([]scale.InlineInput, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		if v, ok := ch.Variant.(EntryReadChannel); ok {
			inputs = append(inputs, scale.InlineInput{
				Key:     v.Key,
				Channel: v.Channel,
				Use:     func(key scale.Key) { v.Scale = &key; ch.Variant = v },
				Disable: func() { v.Disabled = true; ch.Variant = v },
			})
		}
	}
	return inputs
}
