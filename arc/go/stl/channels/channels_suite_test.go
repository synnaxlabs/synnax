// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channels_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestChannel(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "STL Channels Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// newState returns the state of digests, in which every channel of digests is an
// output.
func newState(digests []channels.Digest) *channels.ProgramState {
	outputs := make(set.Set[uint32], len(digests))
	for _, d := range digests {
		outputs.Add(d.Key)
	}
	return channels.NewProgramState(digests, channels.NewGroups(digests, outputs, nil))
}

// clocked returns fr with each series of a channel that digests name on the index of
// the channel, as the Core's writer sets it. The series of an index is on the index
// itself.
func clocked(digests []channels.Digest, fr telem.Frame[uint32]) telem.Frame[uint32] {
	clocks := make(map[uint32]uint32, 2*len(digests))
	for _, d := range digests {
		clocks[d.Key] = d.Index
		if d.Index != 0 {
			clocks[d.Index] = d.Index
		}
	}
	for i, key := range fr.RawKeys() {
		s := fr.RawSeriesAt(i)
		s.Clock = clocks[key]
		fr.SetRawSeriesAt(i, s)
	}
	return fr
}

// onClock returns s on clock.
func onClock(s telem.Series, clock uint32) telem.Series {
	s.Clock = clock
	return s
}
