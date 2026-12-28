// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"time"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	calibratedField = "calibrated"
	dueField        = "due"
)

// File is the body of a scale file: the scale, with each date as a day, such as
// 2026-11-03.
type File struct {
	Scale
	// Calibrated is the day of the last calibration, or empty for none.
	Calibrated string `json:"calibrated,omitzero"`
	// Due is the day when the next calibration is due, or empty for none.
	Due string `json:"due,omitzero"`
}

// NewFile returns the body of the file of s.
func NewFile(s Scale) File {
	return File{Scale: s, Calibrated: day(s.Calibrated), Due: day(s.Due)}
}

// day returns the day of ts in UTC, or "" for nil.
func day(ts *telem.TimeStamp) string {
	if ts == nil {
		return ""
	}
	return time.Unix(0, int64(*ts)).UTC().Format(time.DateOnly)
}

// readDay returns midnight UTC of the day in field of body, or nil when it has none.
func readDay(body msgpack.EncodedJSON, field string) (*telem.TimeStamp, error) {
	v := body[field]
	if v == nil {
		return nil, nil
	}
	text, _ := v.(string)
	t, err := time.Parse(time.DateOnly, text)
	ts := new(telem.NewTimeStamp(t))
	// A time stamp holds no day before 1677 or after 2262.
	if err != nil || day(ts) != text {
		return nil, validate.PathedError(errors.Wrap(
			validate.ErrValidation, "must be a day, such as 2026-11-03",
		), field)
	}
	return ts, nil
}

// DecodeImExEnvelope materializes env's body, a File of any version, as a
// current-version Scale, keyless and named after the envelope. An unknown version and a
// date that is not a day are path-scoped validation errors.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Scale, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Scale{}, err
	}
	if err := imex.RequireFields(body, "a scale", "curve"); err != nil {
		return Scale{}, err
	}
	calibrated, err := readDay(body, calibratedField)
	if err != nil {
		return Scale{}, err
	}
	due, err := readDay(body, dueField)
	if err != nil {
		return Scale{}, err
	}
	s, err := autoDecodeEnvelope(ctx, env.WithDecodeOptions(
		json.WithUnmarshalers(json.UnmarshalFromFunc(
			func(dec *jsontext.Decoder, _ *telem.TimeStamp) error {
				return dec.SkipValue()
			},
		)),
	))
	if err != nil {
		return Scale{}, err
	}
	s.Key, s.Name, s.Calibrated, s.Due = uuid.Nil(), env.Name, calibrated, due
	return s, nil
}
