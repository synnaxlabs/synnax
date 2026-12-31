// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	icd "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/x/set"
)

// ResolveReadConfig moves the fields of the inline records of cfg into a new ICD named
// name, with one JSON message for each record, named after its record key, and adds
// each record, read from its message, to the topic of cfg named by the inline topic. It
// adds that topic when cfg lacks it. It returns the ICD, which the caller must create,
// and false when cfg holds no inline records. A field takes the kind of its channel,
// read through snap with channels, and binds no channel when that channel does not
// exist. A number or boolean field with enum values gets states through intern, as
// icdv1.InternStates gives them. A disabled field gets no binding, and a record with no
// binding is disabled. note receives the path and each change of a field.
func ResolveReadConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	channels icd.Channels,
	name string,
	cfg *ReadConfig,
	intern icdv1.Intern,
	note func(path, change string),
) (icdv1.ICD, bool, error) {
	if cfg.Inline == nil {
		return icdv1.ICD{}, false, nil
	}
	staged := cfg.Inline.Records
	fields := lo.FlatMap(staged, func(r InlineRecord, _ int) []icd.InlineField {
		return lo.Map(r.Fields, toInline)
	})
	found, err := channels.Of(ctx, snap, fields)
	if err != nil {
		return icdv1.ICD{}, false, err
	}
	old := icd.ICD{
		Key:      uuid.New(),
		Name:     name,
		Messages: make([]icd.Message, len(staged)),
	}
	topic := inlineTopic(cfg)
	names, paths := make(set.Set[string]), make([]string, len(staged))
	for i, r := range staged {
		paths[i] = "records." + strconv.Itoa(i)
		msg, read, off := icd.LiftMessage(
			lo.Map(r.Fields, toInline),
			r.Index,
			found,
			paths[i],
			note,
		)
		msg.Name = icd.UniqueName(names, lo.CoalesceOrEmpty(r.RecordKey, "Any key"))
		old.Messages[i] = msg
		lifted, err := icdv1.LiftReadMessage(ctx, read, off, found)
		if err != nil {
			return icdv1.ICD{}, false, err
		}
		topic.Records = append(topic.Records, ReadRecord{
			Key:       lo.CoalesceOrEmpty(r.Key, uuid.New().String()),
			Disabled:  len(read.Bindings) == 0,
			RecordKey: r.RecordKey,
			ICD:       old.Key,
			Messages:  []icdv1.ReadMessage{lifted},
		})
	}
	ic, err := icdv1.MigrateICD(ctx, old)
	if err != nil {
		return icdv1.ICD{}, false, err
	}
	if err := icdv1.InternStates(ctx, &ic, old, paths, intern, note); err != nil {
		return icdv1.ICD{}, false, err
	}
	cfg.Inline = nil
	return ic, true, nil
}

// inlineTopic returns the topic of cfg that its inline topic names. It adds that topic
// when cfg lacks it.
func inlineTopic(cfg *ReadConfig) *ReadTopic {
	t := slices.IndexFunc(cfg.Topics, func(topic ReadTopic) bool {
		return topic.Name == cfg.Inline.Topic
	})
	if t < 0 {
		t = len(cfg.Topics)
		cfg.Topics = append(cfg.Topics, ReadTopic{
			Key:     uuid.New().String(),
			Name:    cfg.Inline.Topic,
			Records: []ReadRecord{},
		})
	}
	return &cfg.Topics[t]
}

func toInline(f ReadField, _ int) icd.InlineField {
	return icd.InlineField{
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
