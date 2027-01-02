// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
)

// SlotWrite is a Write with what a deploy needs to make its command channels.
type SlotWrite struct {
	Write
	// Keys is Path with the key of each list entry in place of its position.
	Keys []string
	// Prefix starts the name of each channel that the deploy makes for the write.
	Prefix string
	// Disabled is whether the task skips the write.
	Disabled bool
}

// Slots returns the slot of each channel binding of writes. It leaves out a binding of
// a field that its ICD, read through snap, does not hold, or that fills a parameter.
func (r Resolver) Slots(
	ctx context.Context,
	snap gorp.Snapshot,
	writes []SlotWrite,
) ([]config.Slot, error) {
	if len(writes) == 0 {
		return nil, nil
	}
	icds, err := r.icds.NewRetrieve().
		Where(icd.MatchKeys(
			lo.Uniq(
				lo.Map(writes, func(w SlotWrite, _ int) icd.Key { return w.ICD }),
			)...,
		)).
		SkipMissingKeys().
		ByKey(ctx, snap)
	if err != nil {
		return nil, err
	}
	var slots []config.Slot
	for _, w := range writes {
		if msg, ok := icds[w.ICD].Message(w.Message.Message); ok {
			slots = append(slots, w.slots(msg)...)
		}
	}
	return slots, nil
}

// slots returns the slots of w, a write of msg.
func (w SlotWrite) slots(msg icd.Message) []config.Slot {
	// bindings takes the keys of the new channels, one call of Set after another.
	bindings := slices.Clone(w.Message.Bindings)
	fields := lo.KeyBy(
		fieldsOf(msg.Payload),
		func(f field) icd.FieldKey { return f.key },
	)
	var slots []config.Slot
	for j, b := range bindings {
		bound, ok := b.Variant.(icd.ChannelWriteBinding)
		if !ok {
			continue
		}
		f, ok := fields[bound.Field]
		if !ok {
			continue
		}
		accepts := lo.Filter(codec.ChannelTypes(), func(dt telem.DataType, _ int) bool {
			return codec.Encodes(f.kind, dt, f.scaled)
		})
		dataType := codec.DefaultType(f.kind, f.scaled)
		if bound.DataType != nil && slices.Contains(accepts, *bound.DataType) {
			dataType = *bound.DataType
		}
		entry := "field " + f.name + " of message " + msg.Name
		if w.Name != "" {
			entry += " (" + w.Name + ")"
		}
		at := []string{"bindings", strconv.Itoa(j)}
		slots = append(slots, config.Slot{
			Name:         bound.Name,
			Default:      w.Prefix + "_" + channel.EscapeName(f.name) + "_cmd",
			Path:         slices.Concat(w.Keys, at, []string{"channel"}),
			Position:     slices.Concat(w.Path, at, []string{"channel"}),
			NamePosition: slices.Concat(w.Path, at, []string{"name"}),
			Channel:      bound.Channel,
			DataType:     dataType,
			Accepts:      accepts,
			Misfit:       config.MisfitRefuse,
			Virtual:      dataType.IsVariable(),
			Entry:        entry,
			Unit:         f.unit,
			Command:      true,
			Disabled:     w.Disabled,
			Set: func(key channel.Key) ([]string, any) {
				bound.Channel = key
				bindings[j].Variant = bound
				return append(slices.Clone(w.Keys), "bindings"), bindings
			},
		})
	}
	return slots
}
