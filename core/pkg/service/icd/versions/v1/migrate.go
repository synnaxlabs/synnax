// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds version 1 of the ICD format, the current one. Its migration lifts v0
// ICDs, and task config migrations use it to move inline writes into ICD messages.
package v1

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// MigrateICD lifts a v0 ICD to v1.
func MigrateICD(ctx context.Context, old v0.ICD) (ICD, error) {
	return autoMigrateICD(ctx, old)
}

// MigrateMessage lifts a v0 message to v1, with no cycle time. Each binary field takes
// the variant of its kind, with no default. A binary field that is not a number becomes
// unsigned, which reads the same bits.
func MigrateMessage(ctx context.Context, old v0.Message) (Message, error) {
	m, err := autoMigrateMessage(ctx, old)
	if err != nil {
		return Message{}, err
	}
	oldBinary, ok := old.Payload.Variant.(v0.BinaryPayload)
	binary, migrated := m.Payload.Variant.(BinaryPayload)
	if !ok || !migrated {
		return m, nil
	}
	binary.Fields = lo.Map(oldBinary.Fields, migrateBinaryField)
	m.Payload.Variant = binary
	return m, nil
}

// MigrateIdentifier lifts a v0 identifier to v1. A CAN identifier gets the frame
// transport, the only one that v0 had. The value of a field identifier becomes a signed
// integer.
func MigrateIdentifier(ctx context.Context, old v0.Identifier) (Identifier, error) {
	if field, ok := old.Variant.(v0.FieldIdentifier); ok {
		return Identifier{Variant: FieldIdentifier{
			Field: field.Field,
			Value: RawValue{
				Variant: IntegerRawValue{Value: payload.Integer(field.Value)},
			},
		}}, nil
	}
	id, err := autoMigrateIdentifier(ctx, old)
	if err != nil {
		return Identifier{}, err
	}
	if can, ok := id.Variant.(CANIdentifier); ok {
		can.Transport.Variant = FrameTransport{}
		id.Variant = can
	}
	return id, nil
}

func migrateBinaryField(old v0.BinaryField, _ int) BinaryField {
	base := BinaryBaseField{
		BaseField:       old.BaseField,
		StartBit:        old.StartBit,
		BitLength:       old.BitLength,
		ByteOrder:       old.ByteOrder,
		Multiplexor:     old.Multiplexor,
		MultiplexValues: old.MultiplexValues,
	}
	switch old.Kind {
	case payload.KindFloat:
		return BinaryField{Variant: FloatBinaryField{BinaryBaseField: base}}
	case payload.KindInteger:
		return BinaryField{Variant: IntegerBinaryField{BinaryBaseField: base}}
	case payload.KindUnsigned,
		payload.KindString,
		payload.KindBoolean,
		payload.KindTimestamp,
		payload.KindJSON,
		payload.KindUUID,
		payload.KindBytes:
		fallthrough
	default:
		return BinaryField{Variant: UnsignedBinaryField{BinaryBaseField: base}}
	}
}

var numberKinds = set.New(payload.KindFloat, payload.KindInteger, payload.KindUnsigned)

// migrateStored lifts a stored v0 ICD and logs each binary field that is not a number.
func migrateStored(
	ctx context.Context,
	old v0.ICD,
	ins alamos.Instrumentation,
) (ICD, error) {
	for _, m := range old.Messages {
		b, ok := m.Payload.Variant.(v0.BinaryPayload)
		if !ok {
			continue
		}
		for _, f := range b.Fields {
			if numberKinds.Contains(f.Kind) {
				continue
			}
			ins.L.Warn(
				"lifted a binary field that is not a number to unsigned",
				zap.Stringer("icd", old.Key),
				zap.Stringer("message", m.Key),
				zap.Stringer("field", f.Key),
				zap.String("kind", string(f.Kind)),
			)
		}
	}
	return MigrateICD(ctx, old)
}

// MigrateTextField lifts a v0 text field to v1, with no default.
func MigrateTextField(ctx context.Context, old v0.TextField) (TextField, error) {
	f, err := autoMigrateTextField(ctx, old)
	if err != nil || f.Variant == nil {
		return f, err
	}
	f.SetBase(TextBaseField{BaseField: old.Base()})
	return f, nil
}

// MigrateJSONField lifts a v0 JSON field to v1. A timestamp default becomes a constant
// default. The fields of the JSON, UUID, and bytes types get no default.
func MigrateJSONField(ctx context.Context, old v0.JSONField) (JSONField, error) {
	oldStamp, ok := old.Variant.(v0.TimestampJSONField)
	if !ok {
		return autoMigrateJSONField(ctx, old)
	}
	stamp := TimestampJSONField{
		JSONBaseField: oldStamp.JSONBaseField,
		TimeFormat:    oldStamp.TimeFormat,
	}
	if oldStamp.Default != nil {
		stamp.Default = &TimestampDefault{
			Variant: ConstantTimestampDefault{Value: *oldStamp.Default},
		}
	}
	return JSONField{Variant: stamp}, nil
}

// MigrateJSONMatch lifts a v0 JSON match rule to v1.
func MigrateJSONMatch(ctx context.Context, old v0.JSONMatch) (JSONMatch, error) {
	return autoMigrateJSONMatch(ctx, old)
}

// LiftReadMessage lifts old, the read of a message that v0.LiftMessage lifted with
// found, to v1, with off as its disabled bindings. The field of a channel that found
// marks as removed binds no channel, and one of off gets no binding. Nor does a field
// of off with an index channel, which would keep the update from removing the index.
func LiftReadMessage(
	ctx context.Context,
	old v0.ReadMessage,
	off []v0.ReadBinding,
	found map[channel.Key]v0.Channel,
) (ReadMessage, error) {
	old.Bindings = lo.Map(old.Bindings, func(b v0.ReadBinding, _ int) v0.ReadBinding {
		if found[b.Channel].Removed {
			b.Channel = 0
		}
		return b
	})
	read, err := MigrateReadMessage(ctx, old)
	if err != nil {
		return ReadMessage{}, err
	}
	for _, b := range off {
		if ch := found[b.Channel]; ch.Removed || ch.Index {
			continue
		}
		read.DisabledBindings = append(
			read.DisabledBindings,
			ReadBinding{Field: b.Field, Channel: b.Channel},
		)
	}
	return read, nil
}

// MigrateReadMessage lifts a v0 read message to v1. Its index field becomes its time
// field. That field then writes no channel, as the channels of the other fields hold
// its time, so its binding goes unless no other field has one. A binding with an empty
// data type gets none.
func MigrateReadMessage(_ context.Context, old v0.ReadMessage) (ReadMessage, error) {
	bindings := old.Bindings
	if old.Index != nil {
		others := lo.Filter(bindings, func(b v0.ReadBinding, _ int) bool {
			return b.Field != *old.Index
		})
		if len(others) > 0 {
			bindings = others
		}
	}
	return ReadMessage{
		Message:  old.Message,
		Time:     old.Index,
		Bindings: lo.Map(bindings, migrateReadBinding),
	}, nil
}

func migrateReadBinding(old v0.ReadBinding, _ int) ReadBinding {
	b := ReadBinding{Field: old.Field, Channel: old.Channel}
	if old.DataType != "" {
		b.DataType = &old.DataType
	}
	return b
}

// NameMigration corrects the name of each stored ICD that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"ICD",
	func(i *ICD) string { return i.Name },
	func(i *ICD, name string) { i.Name = name },
)
