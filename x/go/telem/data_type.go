// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"fmt"
	"uuid"

	"github.com/synnaxlabs/x/telem/versions"
)

const (
	// Uint8T is a data type for an 8-bit unsigned integer, i.e., a single byte.
	Uint8T DataType = versions.Uint8T
	// Uint16T is a data type for a 16-bit unsigned integer.
	Uint16T DataType = versions.Uint16T
	// Uint32T is a data type for a 32-bit unsigned integer.
	Uint32T DataType = versions.Uint32T
	// Uint64T is a data type for a 64-bit unsigned integer.
	Uint64T DataType = versions.Uint64T
	// Int8T is a data type for an 8-bit integer.
	Int8T DataType = versions.Int8T
	// Int16T is a data type for a 16-bit integer.
	Int16T DataType = versions.Int16T
	// Int32T is a data type for a 32-bit integer.
	Int32T DataType = versions.Int32T
	// Int64T is a data type for a 64-bit integer.
	Int64T DataType = versions.Int64T
	// Float32T is a data type for a 32-bit IEEE-754 floating point number.
	Float32T DataType = versions.Float32T
	// Float64T is a data type for a 64-bit IEEE-754 floating point number.
	Float64T DataType = versions.Float64T
	// TimestampT is a data type for a signed 64-bit nanosecond count since the Unix
	// epoch.
	TimestampT DataType = versions.TimestampT
	// UUIDT is a data type for a 128-bit UUID value.
	UUIDT DataType = versions.UUIDT
	// StringT is a variable density data type for a UTF-8 encoded string.
	StringT DataType = versions.StringT
	// BytesT is a variable density data type for an arbitrary byte array.
	BytesT DataType = versions.BytesT
	// JSONT is a variable density data type for UTF-8 encoded JSON text.
	JSONT DataType = versions.JSONT
	// BooleanT is a data type for a boolean value. Samples are a single byte with
	// canonical values 0x00 (false) and 0x01 (true).
	BooleanT DataType = versions.BooleanT
	// VideoT is a variable density data type for encoded video. Each sample is one
	// frame, which NewVideoSeriesV writes and DecodeVideoFrame reads.
	VideoT DataType = versions.VideoT
)

// InferDataType infers the data type of the given Sample.
func InferDataType[T Sample]() DataType {
	var t T
	switch any(t).(type) {
	case uint8:
		return Uint8T
	case uint16:
		return Uint16T
	case uint32:
		return Uint32T
	case uint64:
		return Uint64T
	case int8:
		return Int8T
	case int16:
		return Int16T
	case int32:
		return Int32T
	case int64:
		return Int64T
	case float32:
		return Float32T
	case float64:
		return Float64T
	case TimeStamp:
		return TimestampT
	case uuid.UUID:
		return UUIDT
	case bool:
		return BooleanT
	case string:
		return StringT
	case []byte:
		return BytesT
	default:
		panic(fmt.Sprintf("telem: no data type for sample type %T", t))
	}
}

// dataTypesByCode holds the data type of each DataTypeCode, indexed by code.
// DataTypeCodeUnknown holds the empty data type.
var dataTypesByCode = [...]DataType{
	DataTypeCodeUint8:     Uint8T,
	DataTypeCodeUint16:    Uint16T,
	DataTypeCodeUint32:    Uint32T,
	DataTypeCodeUint64:    Uint64T,
	DataTypeCodeInt8:      Int8T,
	DataTypeCodeInt16:     Int16T,
	DataTypeCodeInt32:     Int32T,
	DataTypeCodeInt64:     Int64T,
	DataTypeCodeFloat32:   Float32T,
	DataTypeCodeFloat64:   Float64T,
	DataTypeCodeTimestamp: TimestampT,
	DataTypeCodeUUID:      UUIDT,
	DataTypeCodeString:    StringT,
	DataTypeCodeBytes:     BytesT,
	DataTypeCodeJSON:      JSONT,
	DataTypeCodeBoolean:   BooleanT,
	DataTypeCodeVideo:     VideoT,
}

// DataType returns the data type of c, or the empty data type for a code with no
// data type.
func (c DataTypeCode) DataType() DataType {
	if int(c) < len(dataTypesByCode) {
		return dataTypesByCode[c]
	}
	return ""
}

// CodeOf returns the code of dt, or DataTypeCodeUnknown for a data type with no code.
func CodeOf(dt DataType) DataTypeCode {
	for c, t := range dataTypesByCode {
		if t == dt {
			return DataTypeCode(c)
		}
	}
	return DataTypeCodeUnknown
}
