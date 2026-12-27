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

var _ = Describe("A delete of BeginIntents", func() {
	var (
		s *state.State
		a *appended
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
		a.s, a.seq = s, 9
		run(s)
	})
	// logged calls LogIntents of d, makes the entry that it appends durable, and
	// returns the records of that entry.
	logged := func(d *state.Delete) []log.Record {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- d.LogIntents() }()
		Eventually(a.all).Should(HaveLen(1))
		entry := a.all()[0]
		Expect(a.durable(entry)).To(Succeed())
		Eventually(done).Should(Receive(BeNil()))
		return entry
	}
	// returned calls LogIntents of d and returns its error. It fails the spec when the
	// call waits for an entry to become durable, so a call that must log nothing fails
	// fast instead of a hang.
	returned := func(d *state.Delete) error {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- d.LogIntents() }()
		var err error
		Eventually(done).Should(Receive(&err))
		return err
	}

	It("Should log the intent of each key, then of each clock that no other key "+
		"uses, in one entry", func() {
		d := MustSucceed(s.BeginIntents([]uint32{6}, []uint32{5}))
		Expect(logged(d)).To(Equal([]log.Record{
			&log.Intent{Key: 6},
			&log.Intent{Key: 5},
		}))
		Expect(d.EndedClocks).To(Equal([]uint32{5}))
	})

	It("Should log nothing when another key uses each clock", func() {
		d := MustSucceed(s.BeginIntents(nil, []uint32{5}))
		Expect(returned(d)).To(Succeed())
		Expect(a.all()).To(BeEmpty())
		Expect(d.EndedClocks).To(BeEmpty())
	})

	It("Should log nothing and return ErrStale when a delete on the clock began "+
		"since the begin, and log once it begins again", func() {
		d := MustSucceed(s.BeginIntents([]uint32{6}, []uint32{5}))
		other := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, 100, 5))
		Expect(returned(d)).To(SatisfyAll(
			MatchError(state.ErrStale),
			MatchError(ContainSubstring("delete in flight on a clock")),
		))
		Expect(a.all()).To(BeEmpty())
		Expect(other.Release()).To(Succeed())
		d = MustSucceed(s.BeginIntents([]uint32{6}, []uint32{5}))
		Expect(logged(d)).To(HaveLen(2))
	})

	It("Should log nothing and return ErrStale when parts came since the begin",
		func() {
			d := MustSucceed(s.BeginIntents([]uint32{6}, []uint32{5}))
			Expect(s.Parted(
				5,
				nil,
				[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7}},
				[]state.Part{{ID: 7}},
				nil,
				func(uint64) {},
			)).To(Succeed())
			Expect(returned(d)).To(SatisfyAll(
				MatchError(state.ErrStale),
				MatchError(ContainSubstring("part records missing")),
			))
			Expect(a.all()).To(BeEmpty())
		})
})
