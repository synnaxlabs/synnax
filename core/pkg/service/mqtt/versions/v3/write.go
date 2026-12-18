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
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icd "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	v1 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// MigrateWriteTarget lifts a v2 write target to v3. A plain target has no ICD until
// MigrateWriteConfig stages it. A Sparkplug B target holds its command channel in one
// union: a channel key wins over a name, as the Core read it, and a name with no key
// is a command channel the Console creates at configure.
func MigrateWriteTarget(ctx context.Context, old v2.WriteTarget) (WriteTarget, error) {
	t, err := autoMigrateWriteTarget(ctx, old)
	if err != nil {
		return WriteTarget{}, err
	}
	oldSp, wasSp := old.Variant.(v2.SparkplugWriteTarget)
	sp, isSp := t.Variant.(SparkplugWriteTarget)
	if !wasSp || !isSp {
		return t, nil
	}
	switch {
	case oldSp.Channel != 0:
		sp.Command.Variant = ChannelWriteCommand{Channel: oldSp.Channel}
	case oldSp.Name != "":
		sp.Command.Variant = CreateWriteCommand{Name: oldSp.Name}
	default:
		sp.Command.Variant = NoneWriteCommand{}
	}
	t.Variant = sp
	return t, nil
}

// MigrateWriteConfig lifts a v2 write config to v3. It moves each plain target into
// Inline, for ResolveWriteConfig to add back with an ICD.
func MigrateWriteConfig(ctx context.Context, old v2.WriteConfig) (WriteConfig, error) {
	cfg, err := autoMigrateWriteConfig(ctx, old)
	if err != nil {
		return WriteConfig{}, err
	}
	var (
		targets = make([]WriteTarget, 0, len(cfg.Targets))
		staged  []InlineTarget
	)
	for i, t := range old.Targets {
		plain, ok := t.Variant.(v1.PlainWriteTarget)
		if !ok {
			targets = append(targets, cfg.Targets[i])
			continue
		}
		staged = append(staged, InlineTarget{
			BaseWriteTarget: plain.BaseWriteTarget,
			At:              uint32(i),
			Topic:           plain.Topic,
			Qos:             plain.Qos,
			Retained:        plain.Retained,
			Channel:         plain.Channel,
			Fields:          plain.Fields,
		})
	}
	if len(staged) > 0 {
		cfg.Targets, cfg.Inline = targets, &InlineWrite{Targets: staged}
	}
	return cfg, nil
}

// NoteLift returns the note for ResolveWriteConfig that logs each change to a field of
// the config with key through ins.
func NoteLift(ins alamos.Instrumentation, key uuid.UUID) func(path, change string) {
	return func(path, change string) {
		ins.L.Warn(
			"changed an MQTT write field to v3",
			zap.Stringer("config", key),
			zap.String("field", path),
			zap.String("change", change),
		)
	}
}

// ResolveWriteConfig moves the payloads of the inline targets of cfg into a new ICD
// named name, with one JSON message for each target, named after its topic, and adds
// each target back to the targets of cfg, sending its message. It returns the ICD,
// which the caller must create, and false when cfg holds no inline targets. The channel
// field of a target takes the kind of its channel, read through snap with channels.
// When that channel does not exist, its binding holds no channel and the data type of a
// new one. A channel field with enum values gets states through intern, as
// icd.LiftWrite gives them. note receives the path and each change of a field.
func ResolveWriteConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	channels icdv0.Channels,
	name string,
	cfg *WriteConfig,
	intern icd.Intern,
	note func(path, change string),
) (icd.ICD, bool, error) {
	if cfg.Inline == nil {
		return icd.ICD{}, false, nil
	}
	staged := cfg.Inline.Targets
	found, err := channels.Of(
		ctx,
		snap,
		lo.Map(staged, func(t InlineTarget, _ int) icdv0.InlineField {
			return icdv0.InlineField{Channel: t.Channel.Channel}
		}),
	)
	if err != nil {
		return icd.ICD{}, false, err
	}
	ic := icd.ICD{
		Key:      uuid.New(),
		Name:     name,
		Messages: make([]icd.Message, len(staged)),
	}
	names := make(set.Set[string])
	for i, t := range staged {
		msg, write, err := icd.LiftWrite(
			ctx, inlineWrite(t, note), found, name, intern, note,
		)
		if err != nil {
			return icd.ICD{}, false, err
		}
		msg.Name = icdv0.UniqueName(names, lo.CoalesceOrEmpty(t.Topic, "Untitled"))
		ic.Messages[i] = msg
		cfg.Targets = slices.Insert(
			cfg.Targets,
			min(int(t.At), len(cfg.Targets)),
			WriteTarget{Variant: PlainWriteTarget{
				BaseWriteTarget: t.BaseWriteTarget,
				Topic:           t.Topic,
				Qos:             t.Qos,
				Retained:        t.Retained,
				ICD:             ic.Key,
				Message:         write,
			}},
		)
	}
	cfg.Inline = nil
	return ic, true, nil
}

// StagedTargetsKVPrefix is the KV key prefix under which WriteMigration stages the
// plain targets of each config. The rest of the key is the config key as a string, and
// the value is the InlineWrite that holds the targets, as JSON.
const StagedTargetsKVPrefix = "sy_mqtt_write_staged_targets/"

// StagedTargetsKVKey returns the staging KV key of the plain targets of the config with
// the given key.
func StagedTargetsKVKey(key uuid.UUID) []byte {
	return []byte(StagedTargetsKVPrefix + key.String())
}

// WriteMigration lifts each stored v2 write config to v3. The v3 shape stores no inline
// targets, so WriteMigration stages the plain targets of each config under
// StagedTargetsKVPrefix.
var WriteMigration = migrate.New(
	"v63_mqtt_write_icd",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		var olds []v2.WriteConfig
		if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *v2.WriteConfig](), &olds).
			Exec(ctx, tx); err != nil ||
			len(olds) == 0 {
			return err
		}
		news := make([]WriteConfig, len(olds))
		for i, old := range olds {
			cfg, err := MigrateWriteConfig(ctx, old)
			if err != nil {
				return errors.Wrapf(err, "config %s", old.Key)
			}
			if cfg.Inline != nil {
				b, err := json.Marshal(cfg.Inline)
				if err != nil {
					return errors.Wrapf(err, "config %s", old.Key)
				}
				if err := tx.Set(ctx, StagedTargetsKVKey(cfg.Key), b); err != nil {
					return err
				}
				cfg.Inline = nil
			}
			news[i] = cfg
		}
		return gorp.WrapWriter[uuid.UUID, *WriteConfig](
			tx,
		).Set(ctx, lo.ToSlicePtr(news)...)
	},
)

// inlineWrite returns the write that t held inline. Each field takes its path in the
// config. A null field is dropped, and note receives its path.
func inlineWrite(t InlineTarget, note func(path, change string)) icd.InlineWrite {
	var (
		path   = "targets." + strconv.Itoa(int(t.At))
		c      = t.Channel
		fields = make([]icd.InlineWriteField, 0, len(t.Fields))
	)
	for i, f := range t.Fields {
		fieldPath := path + ".fields." + strconv.Itoa(i)
		switch v := f.Variant.(type) {
		case v1.StaticWriteField:
			fields = append(fields, icd.StaticInlineField{
				Path:    fieldPath,
				Pointer: v.Pointer,
				Value:   v.Value,
			})
		case v1.GeneratedWriteField:
			fields = append(fields, icd.GeneratedInlineField{
				Path:       fieldPath,
				Pointer:    v.Pointer,
				Generator:  v.Generator,
				TimeFormat: v.TimeFormat,
			})
		case nil:
			note(fieldPath, "a null field was dropped")
		default:
			panic(fmt.Sprintf("unknown write field variant %T", f.Variant))
		}
	}
	return icd.InlineWrite{
		Target: "topic " + t.Topic,
		Channel: icd.InlineChannelField{
			Path:       path + ".channel",
			Pointer:    c.Pointer,
			JSONType:   c.JSONType,
			Channel:    c.Channel,
			Name:       c.Name,
			DataType:   c.DataType,
			TimeFormat: c.TimeFormat,
			EnumValues: c.EnumValues,
		},
		Fields: fields,
	}
}
