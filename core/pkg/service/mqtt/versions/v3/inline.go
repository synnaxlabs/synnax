// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icd "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/x/set"
)

// ResolveReadConfig moves the fields of the inline entries of cfg into a new ICD named
// name, with one JSON message for each entry, named after its topic, and adds each
// entry back to the entries of cfg, read from its message. It returns the ICD, which
// the caller must create, and false when cfg holds no inline entries. A field takes the
// kind of its channel, read through snap with channels, and binds no channel when that
// channel does not exist. A number or boolean field with enum values gets states
// through intern, as icd.InternStates gives them. A disabled field gets no binding.
// note receives the path and each change of a field.
func ResolveReadConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	channels icdv0.Channels,
	name string,
	cfg *ReadConfig,
	intern icd.Intern,
	note func(path, change string),
) (icd.ICD, bool, error) {
	if cfg.Inline == nil {
		return icd.ICD{}, false, nil
	}
	staged := cfg.Inline.Entries
	found, err := channels.Of(
		ctx,
		snap,
		lo.FlatMap(staged, func(e InlineEntry, _ int) []icdv0.InlineField {
			return lo.Map(e.Fields, toInline)
		}),
	)
	if err != nil {
		return icd.ICD{}, false, err
	}
	old := icdv0.ICD{
		Key:      uuid.New(),
		Name:     name,
		Messages: make([]icdv0.Message, len(staged)),
	}
	var (
		names = make(set.Set[string])
		paths = make([]string, len(staged))
	)
	for i, e := range staged {
		paths[i] = "entries." + strconv.Itoa(int(e.At))
		msg, read, off := icdv0.LiftMessage(
			lo.Map(e.Fields, toInline),
			e.Index,
			found,
			paths[i],
			note,
		)
		msg.Name = icdv0.UniqueName(names, lo.CoalesceOrEmpty(e.Topic, "Untitled"))
		old.Messages[i] = msg
		lifted, err := icd.LiftReadMessage(ctx, read, off, found)
		if err != nil {
			return icd.ICD{}, false, err
		}
		at := min(int(e.At), len(cfg.Entries))
		cfg.Entries = slices.Insert(cfg.Entries, at, resolvedEntry(e, old.Key, lifted))
	}
	ic, err := icd.MigrateICD(ctx, old)
	if err != nil {
		return icd.ICD{}, false, err
	}
	if err := icd.InternStates(ctx, &ic, old, paths, intern, note); err != nil {
		return icd.ICD{}, false, err
	}
	cfg.Inline = nil
	return ic, true, nil
}

// resolvedEntry returns the entry that reads what e reads from msg, a message of the
// ICD at key.
func resolvedEntry(e InlineEntry, key icdv0.Key, msg icd.ReadMessage) ReadEntry {
	return ReadEntry{Variant: PlainReadEntry{
		BaseReadEntry:   e.BaseReadEntry,
		Topic:           e.Topic,
		Qos:             e.Qos,
		RetainedIgnored: e.RetainedIgnored,
		ICD:             key,
		Messages:        []icd.ReadMessage{msg},
	}}
}

func toInline(f ReadField, _ int) icdv0.InlineField {
	return icdv0.InlineField{
		Key:        f.Key,
		Name:       f.Name,
		Disabled:   f.Disabled,
		Channel:    f.Channel,
		Pointer:    f.Pointer,
		DataType:   f.DataType,
		TimeFormat: f.TimeFormat,
		EnumValues: f.EnumValues,
	}
}
