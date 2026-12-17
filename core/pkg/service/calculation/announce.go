// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// keyOf returns the channel action that sets the calculation of the output of c to the
// key of c, or to none when c no longer writes it.
func keyOf(c Calculation, writes bool) channel.Action {
	var key *uuid.UUID
	if writes {
		key = new(c.Key)
	}
	return channel.NewSetAction(channel.SetPayload{
		Path:  []string{"calculation"},
		Value: key,
	})
}

// announce attaches through cw a set of whether c writes its output, in a batch that
// goes to every subject who reads the output, then the key of c as announceKey does.
func (s *Service) announce(tx gorp.Tx, cw channel.Writer, c Calculation, writes bool) {
	cw.Announce(c.Output, channel.NewSetAction(channel.SetPayload{
		Path:  []string{"calculated"},
		Value: writes,
	}))
	s.announceKey(tx, cw, c, writes)
}

// announceKey attaches through cw a set of the calculation of the output of c to the
// key of c, or to none when writes is false, as one batch that goes only to a subject
// who reads c. The channels that c links decide who reads it, so an update that changes
// them announces the key again.
func (s *Service) announceKey(
	tx gorp.Tx,
	cw channel.Writer,
	c Calculation,
	writes bool,
) {
	id := cw.Announce(c.Output, keyOf(c, writes))
	s.outputChecks.Add(tx, batchCheck[channel.Key]{
		batch: batchID[channel.Key]{key: c.Output, id: id},
		check: s.Readable(c),
	})
}

// AnnounceOutputs announces through w, in tx, that a calculation writes each channel
// among keys that one writes, and the key of that calculation.
func (s *Service) AnnounceOutputs(
	ctx context.Context,
	tx gorp.Tx,
	w channel.Writer,
	keys ...channel.Key,
) error {
	calcs, err := s.Outputs(ctx, tx, keys...)
	if err != nil {
		return err
	}
	for _, c := range calcs {
		s.announce(tx, w, c, true)
	}
	return nil
}

// ChannelBatchChecks returns the lookup of the check of each channel action batch that
// c holds, by the key of its channel and its ID. A batch that announces the calculation
// of an output goes only to a subject who reads the calculation, and any other batch
// has no check of its own.
func (s *Service) ChannelBatchChecks(
	c gorp.Commit,
) func(key channel.Key, id uint64) (func(allowed func(resource.ID) bool) bool, bool) {
	attached := s.outputChecks.Of(c)
	if len(attached) == 0 {
		return noChannelCheck
	}
	byBatch := checksOf(attached)
	return func(
		key channel.Key,
		id uint64,
	) (func(allowed func(resource.ID) bool) bool, bool) {
		return byBatch[batchID[channel.Key]{key: key, id: id}], true
	}
}

func noChannelCheck(
	channel.Key,
	uint64,
) (func(allowed func(resource.ID) bool) bool, bool) {
	return nil, true
}
