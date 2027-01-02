// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Scaler scales the inputs of one task, and tells which channels do not hold their
// scaled values as they are. The zero Scaler holds no scale. Its methods are safe for
// concurrent use.
type Scaler struct {
	scales map[Key]Scale
	mu     struct {
		// truncated names the scaled channels of an integer type.
		truncated set.Set[string]
		// misfits names the channels that did not hold a value since the last Reset.
		misfits set.Set[string]
		// message and description are the current warning.
		message, description string
		sync.Mutex
	}
}

// NewScaler returns a Scaler that holds the scales with keys, read through snap. It
// skips a scale that does not exist, which Converter reports.
func (s *Service) NewScaler(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) (*Scaler, error) {
	scales, err := s.ByKey(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	sc := &Scaler{scales: scales}
	sc.mu.truncated = make(set.Set[string])
	sc.mu.misfits = make(set.Set[string])
	return sc, nil
}

// Converter turns the readings of one input into samples of its channel.
type Converter struct {
	scaler *Scaler
	curve  curve.Curve
	// channel names the channel and its data type.
	channel  string
	dataType telem.DataType
}

// Converter returns the Converter of an input that uses the scale with key and writes
// to the channel named name, of the number type dt. It returns an error wrapping
// validate.ErrValidation when the scale does not exist.
func (s *Scaler) Converter(
	key Key,
	name string,
	dt telem.DataType,
) (*Converter, error) {
	sc, ok := s.scales[key]
	if !ok {
		return nil, validate.Errorf("scale %s of channel %s does not exist", key, name)
	}
	c := &Converter{
		scaler:   s,
		curve:    sc.Curve,
		channel:  fmt.Sprintf("%s (%s)", name, dt),
		dataType: dt,
	}
	if telem.Truncates(telem.Float64T, dt) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.mu.truncated.Add(c.channel)
		s.warn()
	}
	return c, nil
}

// Convert returns the sample of the channel for reading, one float64 sample. A value
// out of the range of the channel is the closest value that it holds. The result
// replaces reading in its memory.
func (c *Converter) Convert(reading []byte) []byte {
	value := [1]float64{math.Float64frombits(telem.ByteOrder.Uint64(reading))}
	curve.Evaluate(c.curve, value[:])
	sample, fits := telem.AppendSaturated(reading[:0], c.dataType, value[0])
	if !fits {
		c.scaler.misfit(c.channel)
	}
	return sample
}

// misfit records that channel did not hold a value.
func (s *Scaler) misfit(channel string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mu.misfits.Contains(channel) {
		return
	}
	s.mu.misfits.Add(channel)
	s.warn()
}

// Reset forgets the values that did not fit.
func (s *Scaler) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.mu.misfits)
	s.warn()
}

// Warning returns the message and the description of a status that warns of the values
// that did not fit since the last Reset, or else of the channels that drop the fraction
// of each value. Both are empty when there is nothing to warn of.
func (s *Scaler) Warning() (message, description string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mu.message, s.mu.description
}

// warn sets the warning after a change to the channels that it names. The caller holds
// mu.
func (s *Scaler) warn() {
	switch {
	case len(s.mu.misfits) > 0:
		s.mu.message = "Scaled values do not fit"
		s.mu.description = fmt.Sprintf(
			"Some scaled values are out of the range of %s, so the Core writes the "+
				"closest value that fits. Check the scale, or use a float64 channel.",
			list(s.mu.misfits),
		)
	case len(s.mu.truncated) > 0:
		s.mu.message = "Scaled values lose their fraction"
		s.mu.description = fmt.Sprintf(
			"The Core drops the fraction of each scaled value in %s. To keep it, use a "+
				"float channel.",
			list(s.mu.truncated),
		)
	default:
		s.mu.message, s.mu.description = "", ""
	}
}

// list returns the names of channels, in order, after the word "channel" or "channels".
func list(channels set.Set[string]) string {
	noun := "channel "
	if len(channels) > 1 {
		noun = "channels "
	}
	return noun + strings.Join(slices.Sorted(maps.Keys(channels)), ", ")
}
