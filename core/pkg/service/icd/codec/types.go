// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
)

// ChannelTypes returns the data types that a channel of a message field may have, for a
// field of any kind.
func ChannelTypes() []telem.DataType {
	return []telem.DataType{
		telem.Float64T, telem.Float32T,
		telem.Int64T, telem.Int32T, telem.Int16T, telem.Int8T,
		telem.Uint64T, telem.Uint32T, telem.Uint16T, telem.Uint8T,
		telem.BooleanT, telem.TimestampT, telem.UUIDT,
		telem.StringT, telem.JSONT, telem.BytesT,
	}
}

// DefaultType returns the data type of a new channel of a message field of kind k. A
// scaled field takes float64, because it converts to and from floats only.
func DefaultType(k payload.Kind, scaled bool) telem.DataType {
	if scaled {
		return telem.Float64T
	}
	switch k {
	case payload.KindFloat:
		return telem.Float64T
	case payload.KindInteger:
		return telem.Int64T
	case payload.KindUnsigned:
		return telem.Uint64T
	case payload.KindBoolean:
		return telem.Uint8T
	case payload.KindTimestamp:
		return telem.TimestampT
	case payload.KindUUID:
		return telem.UUIDT
	case payload.KindString:
		return telem.StringT
	case payload.KindJSON:
		return telem.JSONT
	case payload.KindBytes:
		return telem.BytesT
	default:
		panic(errors.Newf("codec: unknown kind %s", k))
	}
}

// Encodes reports whether samples of dt write to a field of kind k. Numbers and
// booleans write to each other, and only a float writes to a scaled field.
func Encodes(k payload.Kind, dt telem.DataType, scaled bool) bool {
	return checkWrite(k, scaled, dt) == nil
}
