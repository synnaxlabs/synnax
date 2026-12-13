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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a writer against the stamps of a clock that a delete claims",
	func() {
		var (
			s       *state.State
			a       *appended
			clockID uint64
			n       uint32
			d       *state.Delete
		)
		BeforeEach(func(ctx SpecContext) {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), head(10, 4)))
			a.s = s
			run(s)
			clock := MustSucceed(s.OpenWriter(ctx, clockWriter(100, false, 5)))
			clockID = MustSucceed(clock.NewSegment(5))
			n = MustSucceed(clock.NewAlignment())
			stamps := commit(3, n, 0, 100, 120, slot(clockID, 24))
			Expect(clock.Commit(stamps)).To(Succeed())
			Expect(
				a.durable([]log.Record{create(clockID, 5, 5), stamps}),
			).To(Succeed())
			Expect(clock.Close()).To(Succeed())
			d = MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 110, 121))
		})

		// tombstone logs the delete of the stamps from 110 to 121.
		tombstone := func() {
			GinkgoHelper()
			Expect(d.Log([]*log.Tombstone{{
				Key:   5,
				Start: 110,
				End:   121,
				Left: &log.Cut{
					Segment:   clockID,
					Offset:    8,
					Alignment: uint64(telem.NewAlignment(n, 1)),
					Stamp:     100,
				},
			}})).To(Succeed())
		}

		dataWriter := func(bounded bool) state.WriterConfig {
			return state.WriterConfig{
				Keys:    []state.WriterKey{{Key: 6, DataType: 4}},
				Clock:   5,
				Start:   100,
				Bounded: bounded,
			}
		}

		It("Should refuse a commit of a bounded writer, so no visible sample loses "+
			"its stamps to the delete", func(ctx SpecContext) {
			data := MustSucceed(s.OpenWriter(ctx, dataWriter(true)))
			id := MustSucceed(data.NewSegment(6))
			deleted := telem.TimeRange{Start: 110, End: 121}
			Expect(data.Commit(commit(2, n, 1, 110, 120, slot(id, 16)))).Error().
				To(held(5, deleted, deleted, true))
			tombstone()
			_, visible := s.Channel(6).At(0)
			Expect(visible).To(BeFalse())
		})

		It("Should wait to open a writer that is not bounded until the delete "+
			"ends", func(ctx SpecContext) {
			opened := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				_, err := s.OpenWriter(ctx, dataWriter(false))
				opened <- err
			}()
			Consistently(opened, 50*time.Millisecond).ShouldNot(Receive())
			tombstone()
			Eventually(opened).Should(Receive(BeNil()))
		})

		It("Should wait to hand on a writer to a start that the delete reaches until "+
			"the delete ends", func(ctx SpecContext) {
			data := MustSucceed(s.OpenWriter(ctx, dataWriter(true)))
			moved := make(chan bool, 1)
			go func() {
				defer GinkgoRecover()
				moved <- MustSucceed(data.HandOn(ctx, 115, "next"))
			}()
			Consistently(moved, 50*time.Millisecond).ShouldNot(Receive())
			tombstone()
			Eventually(moved).Should(Receive(BeTrue()))
		})
	})
