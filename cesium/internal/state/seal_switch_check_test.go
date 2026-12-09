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
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a refused Seal that a delete logs again, at a switch before "+
	"the delete's entry is durable", func() {
	It("Should list the segment once, log its Seal once, and apply each entry once "+
		"the log makes them durable",
		func() {
			a := &appended{}
			s := MustSucceed(state.Open(config(a), sample()))
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 40,
			}))
			seal := MustSucceed(w.Seal(6))
			Expect(s.Refused([]log.Record{&seal}, errors.New("log file is full"))).
				To(Succeed())
			Expect(w.Close()).To(Succeed())
			Expect(s.Durable(10, []log.Record{
				&log.Tombstone{Key: 6, Start: 0, End: 35},
			})).To(Succeed())
			MustSucceed(s.Snapshot())
			seen := set.New[uint64]()
			for seg := range s.Channel(6).All() {
				Expect(seen.Contains(seg.ID)).To(BeFalse(), "segment %d", seg.ID)
				seen.Add(seg.ID)
			}
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(a.seals()).To(HaveExactElements(
				seal,
				log.Seal{Segment: 4, Length: 16, TailCRC: 2},
			))
			a.mu.Lock()
			entries := slices.Clone(a.entries)
			a.mu.Unlock()
			for i, b := range entries {
				Expect(s.Durable(uint64(11+i), decode(b))).To(Succeed())
			}
			MustSucceed(s.Snapshot())
			Expect(s.Err()).To(Succeed())
		})
})

var _ = Describe("Check: a refused Seal that goes back to the log at once", func() {
	// retried opens the state, empties segment 3 of key 6 while a writer holds it,
	// and gives the log the Seal of the writer, which the log refuses once. It returns
	// the state, the log, and the Seal.
	retried := func() (*state.State, *appended, log.Seal) {
		GinkgoHelper()
		a := &appended{}
		s := MustSucceed(state.Open(config(a), sample()))
		run(s)
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		Expect(s.Durable(10, []log.Record{
			&log.Tombstone{Key: 6, Start: 0, End: 35},
		})).To(Succeed())
		seal := MustSucceed(w.Seal(6))
		Expect(s.Refused([]log.Record{&seal}, errors.New("log file is full"))).
			To(Succeed())
		Expect(w.Close()).To(Succeed())
		MustSucceed(s.Snapshot())
		Expect(a.seals()).To(HaveExactElements(seal))
		return s, a, seal
	}
	// applied makes each entry of a durable in order, from sequence first.
	applied := func(s *state.State, a *appended, first uint64) {
		GinkgoHelper()
		a.mu.Lock()
		entries := slices.Clone(a.entries)
		a.mu.Unlock()
		for i, b := range entries {
			Expect(s.Durable(first+uint64(i), decode(b))).To(Succeed())
		}
		MustSucceed(s.Snapshot())
		Expect(s.Err()).To(Succeed())
	}

	It("Should not log the Seal again at a switch before its entry is durable",
		func() {
			s, a, seal := retried()
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(a.seals()).To(HaveExactElements(
				seal,
				log.Seal{Segment: 4, Length: 16, TailCRC: 2},
			))
			applied(s, a, 11)
		})

	It("Should not log the Seal again with a delete that is durable before its entry",
		func() {
			s, a, seal := retried()
			Expect(s.Durable(11, []log.Record{
				&log.Tombstone{Key: 6, Start: 0, End: 35},
			})).To(Succeed())
			MustSucceed(s.Snapshot())
			Expect(a.seals()).To(HaveExactElements(seal))
			applied(s, a, 12)
		})
})
