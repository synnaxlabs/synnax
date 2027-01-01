// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale

import (
	"cmp"
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"go.uber.org/zap"
)

// InlineInput is an input or an output of a task config that a config from before
// scales were records could scale.
type InlineInput struct {
	// Key is the key of the input or the output within its config.
	Key string
	// Channel is the channel that an input writes, or the command channel of an output,
	// or 0 for none.
	Channel channel.Key
	// Unit is the unit of the port, or empty when the config does not say. The record
	// takes it when its scale names no raw unit of its own.
	Unit string
	// Use points the input or the output at the scale with key.
	Use func(key Key)
	// Disable excludes the input or the output from its task.
	Disable func()
}

// LiftInline points each input of inputs that list scales at a new record, and returns
// the write that creates the records, or nil when there are none. A record takes the
// name of the channel of its input, read through snap, or task, the name of the task,
// for an input with no channel or when channels is nil. The write numbers a name that
// is taken. A scale that was not finished gives no value, so LiftInline disables its
// input, which keeps raw readings out of a channel of scaled values, and logs it
// through ins. It skips a scale whose input is not in inputs.
func (s *Service) LiftInline(
	ctx context.Context,
	snap gorp.Snapshot,
	ins alamos.Instrumentation,
	channels *channel.Service,
	task string,
	list *InlineList,
	inputs []InlineInput,
) (func(context.Context, gorp.Tx) error, error) {
	if list == nil || len(list.Scales) == 0 {
		return nil, nil
	}
	byKey := lo.KeyBy(inputs, func(in InlineInput) string { return in.Key })
	names, err := channelNames(ctx, snap, channels, inputs)
	if err != nil {
		return nil, err
	}
	scales := make([]Scale, 0, len(list.Scales))
	for _, old := range list.Scales {
		in, ok := byKey[old.Channel]
		if !ok {
			continue
		}
		name, ok := names[in.Channel]
		if !ok {
			name = task
		}
		if old.Curve == nil {
			in.Disable()
			ins.L.Warn(
				"disabled a port of a task because its scale was not finished",
				zap.String("task", task),
				zap.String("channel", name),
				zap.String("key", in.Key),
			)
			continue
		}
		key := uuid.New()
		sc := Scale{
			Key: key,
			// A stored channel name can start or end with a space.
			Name:       resource.CleanName(name, "Scale", key.String()),
			RawUnit:    cmp.Or(old.RawUnit, in.Unit),
			ScaledUnit: old.ScaledUnit,
			Curve:      *old.Curve,
		}
		in.Use(sc.Key)
		scales = append(scales, sc)
	}
	if len(scales) == 0 {
		return nil, nil
	}
	return func(ctx context.Context, tx gorp.Tx) error {
		return s.NewWriter(tx).WithRenameIfTaken(true).CreateMany(ctx, scales)
	}, nil
}

func channelNames(
	ctx context.Context,
	snap gorp.Snapshot,
	svc *channel.Service,
	inputs []InlineInput,
) (map[channel.Key]string, error) {
	keys := lo.FilterMap(inputs, func(in InlineInput, _ int) (channel.Key, bool) {
		return in.Channel, in.Channel != 0
	})
	if svc == nil || len(keys) == 0 {
		return nil, nil
	}
	var found []channel.Channel
	if err := svc.NewRetrieve().
		Where(channel.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.SliceToMap(found, func(ch channel.Channel) (channel.Key, string) {
		return ch.Key(), channel.DisplayName(ch)
	}), nil
}
