// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// ChannelProject returns the project that a channel in the channel folder of t belongs
// to, or nil when t has no folder or a Core-wide one. It returns a validation error on
// channel_group when the folder cannot hold channels, or is in another project than t,
// since t could not use its channels.
func ChannelProject(
	ctx context.Context,
	snap gorp.Snapshot,
	t Task,
) (*project.Key, error) {
	owner, err := project.GroupProject(ctx, snap, t.ChannelGroup, resource.TypeChannel)
	if err != nil {
		// The path names the field of a member of the group, which t is not.
		if pathed, ok := errors.AsType[validate.PathError](err); ok {
			err = pathed.Err
		}
		return nil, validate.PathedError(err, "channel_group")
	}
	if owner != nil && *owner != lo.FromPtr(t.Project) {
		return nil, validate.PathedError(errors.Wrap(
			validate.ErrValidation, "the folder belongs to another project",
		), "channel_group")
	}
	return owner, nil
}

// settleChannelGroup checks the channel folder of next when its edit sets the folder or
// moves the task out of prev's project. A move clears a folder that next cannot keep,
// and settleChannelGroup then returns the action that clears it.
func (w Writer) settleChannelGroup(
	ctx context.Context,
	prev Task,
	next *Task,
) ([]Action, error) {
	kept := sameKey(prev.ChannelGroup, next.ChannelGroup)
	if kept && sameKey(prev.Project, next.Project) {
		return nil, nil
	}
	_, err := ChannelProject(ctx, w.tx, *next)
	if !kept || !errors.Is(err, validate.ErrValidation) {
		return nil, err
	}
	next.ChannelGroup = nil
	return []Action{NewRemoveAction(RemovePayload{Key: "channel_group"})}, nil
}
