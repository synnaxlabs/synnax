// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"

	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var validateCommand = validate.NewInclusiveBoundsChecker(
	writer.CommandOpen,
	writer.CommandEndDomain,
)

// validator checks every request against the writer's key set and channel metadata
// before forwarding it to the distribution-layer writer, failing the pipeline on the
// first invalid request. It sets the clock of each written series to the clock of its
// group: the index of its channel, the clock that storage picked for a stored channel
// with no index, or zero for a virtual channel. It takes a series under a picked clock
// as the time of its group. It also takes a series of the index of a stored data
// channel of the writer when the config's Clocks hold that index. It checks each series
// against the data type that the config's DataTypes names for its channel, or else the
// data type of the channel. In a calculation session, it keeps the clock of each series
// that the calculator sets, and takes a time series under the key of its clock, which
// goes to the relay only.
type validator struct {
	confluence.LinearTransform[Request, Request]
	// channels maps each channel key the writer was opened with to its metadata.
	channels map[channel.Key]channel.Channel
	// clocks holds the indexes outside channels that the writer takes a series of: the
	// indexes of its stored channels that the config's Clocks hold.
	clocks set.Set[channel.Key]
	// denied holds the other indexes of its stored channels outside channels.
	denied set.Set[channel.Key]
	// picked maps each stored channel with no index to the clock that storage picked
	// for its group.
	picked writer.PickedClocks
	// dataTypes holds the data types that the config names, by key.
	dataTypes map[channel.Key]telem.DataType
	// calculated is true in a calculation session: a writer opened with Aligned.
	calculated bool
}

func newValidator(
	channels map[channel.Key]channel.Channel,
	clocks channel.Keys,
	picked writer.PickedClocks,
	dataTypes map[channel.Key]telem.DataType,
	calculated bool,
) *validator {
	v := &validator{
		channels:   channels,
		clocks:     set.New[channel.Key](),
		denied:     set.New[channel.Key](),
		picked:     picked,
		dataTypes:  dataTypes,
		calculated: calculated,
	}
	for _, clock := range picked {
		v.clocks.Add(clock)
	}
	for _, ch := range channels {
		idx := ch.Index()
		_, opened := channels[idx]
		if idx == 0 || ch.Virtual || opened {
			continue
		}
		if clocks.Contains(idx) {
			v.clocks.Add(idx)
		} else {
			v.denied.Add(idx)
		}
	}
	v.Transform = v.transform
	return v
}

func (v *validator) transform(
	_ context.Context,
	req Request,
) (Request, bool, error) {
	if err := v.validate(req); err != nil {
		return req, false, err
	}
	return req, true, nil
}

func (v *validator) validate(req Request) error {
	if err := validateCommand(req.Command); err != nil {
		return err
	}
	if req.Command == writer.CommandEndDomain {
		return v.validateIndexes(req.Config.Keys)
	}
	if req.Command != writer.CommandWrite {
		return nil
	}
	for rawI, k := range req.Frame.RawKeys() {
		if req.Frame.ShouldExcludeRaw(rawI) {
			continue
		}
		var (
			dataType telem.DataType
			clock    channel.Key
			s        = req.Frame.RawSeriesAt(rawI)
		)
		if ch, ok := v.channels[k]; ok {
			dataType, clock = ch.DataType, ch.Index()
			if picked, isPicked := v.picked[k]; isPicked {
				clock = picked
			}
			if clock == 0 && !ch.Virtual && !k.Free() && !v.calculated {
				return distchannel.Error{Key: k, Err: errors.Newf(
					"writer: stored channel %d has no clock in the writer",
					k,
				)}
			}
			if dt, named := v.dataTypes[k]; named {
				dataType = dt
			}
		} else if v.clocks.Contains(k) ||
			(v.calculated && channel.Key(s.Clock) == k) {
			dataType, clock = telem.TimestampT, k
		} else {
			return v.unopenedError(k)
		}
		if err := s.Validate(); err != nil {
			return distchannel.Error{Key: k, Err: err}
		}
		if err := validateSeriesDataType(k, dataType, s); err != nil {
			return err
		}
		if dataType == telem.VideoT {
			if err := validateVideo(k, s); err != nil {
				return err
			}
		}
		if !v.calculated {
			s.Clock = uint32(clock)
			req.Frame.SetRawSeriesAt(rawI, s)
		}
	}
	return nil
}

// unopenedError returns the error for a key outside channels and clocks. The writer may
// not write a denied index, and was not opened with any other key.
func (v *validator) unopenedError(k channel.Key) error {
	if v.denied.Contains(k) {
		return distchannel.Error{
			Key: k,
			Err: errors.Wrap(access.ErrDenied, "writer may not write the index"),
		}
	}
	return distchannel.Error{
		Key: k,
		Err: errors.Wrap(validate.ErrValidation, "not opened by the writer"),
	}
}

func validateSeriesDataType(k channel.Key, cDt telem.DataType, s telem.Series) error {
	sDt := s.DataType
	isEquivalent := (sDt == telem.Int64T || sDt == telem.TimestampT) &&
		(cDt == telem.Int64T || cDt == telem.TimestampT)
	if cDt != sDt && !isEquivalent {
		return distchannel.Error{Key: k, Err: errors.Wrapf(
			validate.ErrValidation,
			"expected data type %s, got %s",
			cDt,
			sDt,
		)}
	}
	return nil
}

// validateVideo returns an error when a sample of s has no valid header, so each reader
// of the header can trust it.
func validateVideo(k channel.Key, s telem.Series) error {
	for sample := range s.Samples() {
		if _, err := telem.DecodeVideoSample(sample); err != nil {
			return distchannel.Error{Key: k, Err: err}
		}
	}
	return nil
}

func (v *validator) validateIndexes(keys channel.Keys) error {
	if len(keys) == 0 {
		return errors.Wrap(validate.ErrValidation, "no indexes to end domains of")
	}
	for _, k := range keys {
		if v.clocks.Contains(k) {
			continue
		}
		ch, ok := v.channels[k]
		if !ok {
			return v.unopenedError(k)
		}
		if !ch.IsIndex {
			return distchannel.Error{
				Key: k,
				Err: errors.Wrap(validate.ErrValidation, "not an index"),
			}
		}
	}
	return nil
}
