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
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// MigrateICD lifts a v0 ICD to v1.
func MigrateICD(ctx context.Context, old v0.ICD) (ICD, error) {
	return autoMigrateICD(ctx, old)
}

// maxFrameLength is the most bytes that one classic CAN frame carries.
const maxFrameLength = 8

// MigrateMessage lifts a v0 message to v1, with no cycle time. Each binary field takes
// the variant of its kind, with no default. A binary field that is not a number becomes
// unsigned, which reads the same bits. A J1939 group longer than 8 bytes, which the DBC
// import of v0 made a CAN FD message, gets the J1939 transport.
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
	if binary.Length != nil && *binary.Length > maxFrameLength &&
		binary.Identifier != nil {
		if can, ok := binary.Identifier.Variant.(CANIdentifier); ok && isJ1939(can) {
			can.Fd = false
			can.Transport.Variant = J1939Transport{}
			binary.Identifier.Variant = can
		}
	}
	m.Payload.Variant = binary
	return m, nil
}

// isJ1939 reports whether id, a CAN identifier that v0 stored for a message longer than
// 8 bytes, is the identifier of a J1939 group: its mask holds each bit of the parameter
// group number and drops the priority. The DBC import of v0 gave a mask to J1939 groups
// only. A group that switches bitrates is a CAN FD frame.
func isJ1939(id CANIdentifier) bool {
	if !id.Extended || id.BitrateSwitched || id.Mask == nil {
		return false
	}
	const (
		priority = 0x1C000000
		// A group with a PDU format under 240 holds a destination address in the byte
		// under its format.
		minPDU2Format = 240
		pdu1          = 0x03FF0000
		pdu2          = 0x03FFFF00
	)
	group := uint32(pdu2)
	if id.ID>>16&0xFF < minPDU2Format {
		group = pdu1
	}
	return *id.Mask&(priority|group) == group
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

// MigrateReadMessage lifts a v0 read message to v1. A binding with an empty data type
// gets none.
func MigrateReadMessage(_ context.Context, old v0.ReadMessage) (ReadMessage, error) {
	return ReadMessage{
		Message:  old.Message,
		Index:    old.Index,
		Bindings: lo.Map(old.Bindings, migrateReadBinding),
	}, nil
}

func migrateReadBinding(old v0.ReadBinding, _ int) ReadBinding {
	b := ReadBinding{Field: old.Field, Channel: old.Channel}
	if old.DataType != "" {
		b.DataType = &old.DataType
	}
	return b
}
