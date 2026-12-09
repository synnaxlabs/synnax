// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"math"

	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
)

// reconcileNegChan returns the pair of port for a present negative channel, or ground
// when port has no pair. The bool is true when the result differs from neg.
func reconcileNegChan(port string, neg *uint16) (*uint16, bool) {
	if neg == nil {
		return nil, false
	}
	pair, ok := v3.PairOf(port)
	if !ok {
		return nil, true
	}
	return &pair, *neg != pair
}

// ReconcileReadChannels moves each negative channel to the pair of its port, or to
// ground when the port has no pair. It gives the default range to an analog channel
// whose range is not positive and finite. It returns the indices of the channels it
// changes.
func ReconcileReadChannels(channels []ReadChannel) []int {
	var (
		changed  []int
		defaults AnalogReadChannel
	)
	defaults.SetDefaults()
	for i := range channels {
		var negChanged, rangeChanged bool
		switch ch := channels[i].Variant.(type) {
		case AnalogReadChannel:
			ch.NegChan, negChanged = reconcileNegChan(ch.Port, ch.NegChan)
			if rangeChanged = !(ch.Range > 0) || math.IsInf(ch.Range, 1); rangeChanged {
				ch.Range = defaults.Range
			}
			channels[i].Variant = ch
		case ThermocoupleReadChannel:
			ch.NegChan, negChanged = reconcileNegChan(ch.Port, ch.NegChan)
			channels[i].Variant = ch
		}
		if negChanged || rangeChanged {
			changed = append(changed, i)
		}
	}
	return changed
}
