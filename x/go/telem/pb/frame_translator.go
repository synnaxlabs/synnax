// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pb holds the protobuf messages for the telemetry types. It converts frames,
// series, and time ranges to and from them.
package pb

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

// FrameToPB converts telem.Frame to protobuf Frame using provided key converter.
func FrameToPB[Key types.SizedNumeric](
	r telem.Frame[Key],
) (*Frame, error) {
	seriesVal, err := ManySeriesToPB(r.SeriesSlice())
	if err != nil {
		return nil, err
	}
	pb := &Frame{
		Keys:   unsafe.CastSlice[Key, uint32](r.KeysSlice()),
		Series: seriesVal,
	}
	return pb, nil
}

// FrameFromPB converts protobuf Frame to telem.Frame using provided key converter.
func FrameFromPB[Key types.SizedNumeric](
	pb *Frame,
) (telem.Frame[Key], error) {
	if pb == nil {
		return telem.Frame[Key]{}, nil
	}
	if len(pb.Keys) != len(pb.Series) {
		return telem.Frame[Key]{}, errors.Wrapf(
			validate.ErrValidation,
			"frame has %d keys but %d series",
			len(pb.Keys), len(pb.Series),
		)
	}
	series, err := ManySeriesFromPB(pb.Series)
	if err != nil {
		return telem.Frame[Key]{}, err
	}
	return telem.MultiFrame(unsafe.CastSlice[uint32, Key](pb.Keys), series), nil
}

// SeriesToPB converts Series to Series.
func SeriesToPB(r telem.Series) (*Series, error) {
	timeRangeVal, err := TimeRangeToPB(r.TimeRange)
	if err != nil {
		return nil, err
	}
	pb := &Series{
		DataType:          string(r.DataType),
		Data:              r.Data,
		Alignment:         uint64(r.Alignment),
		AlignmentMultiple: r.AlignmentMultiple,
		Clock:             r.Clock,
		UnitKey:           uint32(r.Unit),
		TimeRange:         timeRangeVal,
	}
	return pb, nil
}

// SeriesFromPB converts Series to Series.
func SeriesFromPB(pb *Series) (telem.Series, error) {
	var r telem.Series
	if pb == nil {
		return r, nil
	}
	var err error
	r.TimeRange, err = TimeRangeFromPB(pb.TimeRange)
	if err != nil {
		return r, err
	}
	r.DataType = telem.DataType(pb.DataType)
	r.Data = pb.Data
	r.Alignment = telem.Alignment(pb.Alignment)
	r.AlignmentMultiple = pb.AlignmentMultiple
	r.Clock = pb.Clock
	r.Unit = uint16(pb.UnitKey)
	return r, nil
}

// ManySeriesToPB converts a slice of telem.Series to protobuf Series.
func ManySeriesToPB(rs []telem.Series) ([]*Series, error) {
	result := make([]*Series, len(rs))
	for i := range rs {
		var err error
		result[i], err = SeriesToPB(rs[i])
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// ManySeriesFromPB converts a slice of protobuf Series to telem.Series.
func ManySeriesFromPB(pbs []*Series) ([]telem.Series, error) {
	result := make([]telem.Series, len(pbs))
	for i, pb := range pbs {
		var err error
		result[i], err = SeriesFromPB(pb)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
