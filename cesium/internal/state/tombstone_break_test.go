// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Tombstone, broken", func() {
	It("Should remove a segment that a replayed Seal sealed and a replayed Tombstone "+
		"left with no live pointer", func() {
		a := &appended{}
		s := MustSucceed(state.Open(config(a), sample()))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 4, Length: 16, TailCRC: 2},
			&log.Tombstone{Key: 5, Start: 35, End: 60},
		})).To(Succeed())
		run(s)
		MustSucceed(s.Snapshot())
		Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(4, 5, 10)))
		Expect(segments(s.Channel(5))).To(HaveLen(1))
	})

	It("Should remove a segment that a Tombstone left with no live pointer once a "+
		"later Seal seals it", func() {
		a := &appended{}
		s := MustSucceed(state.Open(config(a), sample()))
		Expect(s.Replay(10, []log.Record{
			&log.Tombstone{Key: 5, Start: 35, End: 60},
			&log.Seal{Segment: 4, Length: 16, TailCRC: 2},
		})).To(Succeed())
		run(s)
		MustSucceed(s.Snapshot())
		Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(4, 5, 10)))
		Expect(segments(s.Channel(5))).To(HaveLen(1))
	})
})
