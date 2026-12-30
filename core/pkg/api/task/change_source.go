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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
)

// ChangeSourceRequest changes where channels get their values, or where outputs send
// them.
type ChangeSourceRequest struct {
	// Changes are the moves. The Core makes all of them or none.
	Changes []move.Change `json:"changes"`
	// Swap gives a channel that holds the target of a change the address that the
	// change leaves. Without it, an address in use fails the request.
	Swap bool `json:"swap"`
	// DryRun returns what the request would change, and changes nothing.
	DryRun bool `json:"dry_run"`
}

var (
	_ bind.Named     = ChangeSourceRequest{}
	_ bind.Rehearsal = ChangeSourceRequest{}
)

// Named implements bind.Named.
func (r ChangeSourceRequest) Named() []resource.ID {
	var ids []resource.ID
	for _, c := range r.Changes {
		ids = append(ids, channel.ResourceID(c.Channel))
		if c.Task != nil {
			ids = append(ids, task.ResourceID(*c.Task))
		}
	}
	return ids
}

// Rehearses implements bind.Rehearsal.
func (r ChangeSourceRequest) Rehearses() bool { return r.DryRun }

// ChangeSourceResponse is what a request changed.
type ChangeSourceResponse = move.Result

// ChangeSource changes the sources and outputs of channels in tx, as move.Writer does.
func (s *Service) ChangeSource(
	ctx context.Context,
	tx gorp.Tx,
	visible bind.Retrievable,
	req ChangeSourceRequest,
) (ChangeSourceResponse, error) {
	return s.move.NewWriter(tx, visible).Apply(ctx, req.Changes, req.Swap)
}
