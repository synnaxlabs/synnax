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

var _ = Describe("Version 0", func() {
	// old makes segment 3 of key 6 an old data file, as a conversion does.
	old := func(d *draft) {
		d.six[0].Version, d.six[0].File, d.six[0].Sealed, d.six[0].TailCRC = 0, 4, true, 0
	}

	It("Should open on a head with an old data file and give back the same state",
		func() {
			s := MustSucceed(state.Open(config(&appended{}), sample(old)))
			run(s)
			Expect(MustSucceed(s.Snapshot())).To(Equal(sample(old)))
			Expect(segments(s.Channel(6))).To(HaveExactElements(
				HaveField("File", uint16(4)),
			))
		})

	It("Should leave a state with no open segment as it is at a Restart", func() {
		sealed := func(d *draft) { d.five[1].Sealed, d.six[0].Sealed = true, true }
		a := &appended{}
		s := MustSucceed(state.Open(config(a), sample(old, sealed)))
		run(s)
		Expect(s.Durable(10, []log.Record{&log.Restart{}})).To(Succeed())
		want := sample(old, sealed)
		want.Sequence = 10
		Expect(MustSucceed(s.Snapshot())).To(Equal(want))
		Expect(a.takeDead(s)).To(BeEmpty())
	})

	It("Should give the old file number of a dropped segment with its Dead", func() {
		a := &appended{}
		s := MustSucceed(state.Open(config(a), sample(old)))
		run(s)
		Expect(s.Durable(10, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Expect(a.takeDead(s)).To(HaveExactElements(SatisfyAll(
			deadSegment(3, 6, 10),
			HaveField("File", uint16(4)),
		)))
	})
})
