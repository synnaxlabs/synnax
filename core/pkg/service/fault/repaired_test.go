// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// keepCopy is the advice of a status of a repair that took a file out of the database.
const keepCopy = "A start removes a `.seg` file that is put back, so keep a copy of each " +
	"file that you need in another directory."

var _ = Describe("The status of a repair", func() {
	var store statusStore
	BeforeEach(func(ctx SpecContext) { store = openStore(ctx) })
	// start raises errs as one start of the Core does.
	start := func(errs ...error) {
		GinkgoHelper()
		r := fault.New(fault.Config{})
		for _, err := range errs {
			r.Handle(err)
		}
		r.Bind(store.db, store.statuses)
		DeferCleanup(StartRun(r.Run))
	}
	raised := func(ctx context.Context, key string) (status.Status[any], error) {
		var st status.Status[any]
		err := store.statuses.NewRetrieve[any]().
			Where(status.MatchKeys[any](key)).
			Entry(&st).
			Exec(ctx, store.db)
		return st, err
	}
	// described returns the description of the status of the repair of rep.
	described := func(ctx context.Context, rep cesium.Report) string {
		GinkgoHelper()
		rep.Repaired, rep.Generation = true, 2
		start(storage.RepairedError{Report: rep})
		var st status.Status[any]
		Eventually(func() (err error) {
			st, err = raised(ctx, "storage_fault/repaired/2")
			return err
		}).Should(Succeed())
		Expect(st.Variant).To(Equal(status.VariantWarning))
		Expect(st.Message).To(Equal("Repaired damaged telemetry files"))
		return st.Description
	}

	It("Should say that nothing is missing when the repair placed all it found", func(
		ctx SpecContext,
	) {
		Expect(described(ctx, cesium.Report{Rebuilt: []cesium.RepairExtent{
			{Key: 7, Segment: 1, Samples: 3},
			{Key: 9, Segment: 2, Samples: 4},
		}})).To(Equal("At a start, the Core found damage in its telemetry files and " +
			"repaired it. It rebuilt 7 samples from the telemetry files. It found no " +
			"data that it could not place. Delete this status once you no longer need " +
			"it."))
	})

	It("Should name the data that is missing, with its channel and time range, and "+
		"tell the user to keep a copy", func(ctx SpecContext) {
		tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
		Expect(described(ctx, cesium.Report{
			Removed: []cesium.RepairSegment{{Key: 7, Segment: 1}},
			Untimed: []cesium.RepairExtent{{Key: 8, Segment: 5, Samples: 2}},
			Unplaced: []cesium.RepairExtent{
				{Key: 8, Segment: 2, Samples: 5, TimeRange: tr, Reason: "no clock"},
				{Key: 8, Segment: 3, Reason: "cut short"},
			},
			Unrecovered: []cesium.RepairFile{{
				Key:     9,
				Segment: 4,
				Name:    "9/4.seg.unrecovered",
				Reason:  "no record names it",
			}},
		})).To(ContainSubstring(
			"The database does not hold: segment 1 of channel 7, whose file is gone; "+
				"2 samples in segment 5 of channel 8, time range unknown (no stamps); "+
				"5 samples in segment 2 of channel 8, from %s to %s (no clock); "+
				"0 samples in segment 3 of channel 8, time range unknown (cut short); "+
				"the file `9/4.seg.unrecovered` (no record names it). "+keepCopy,
			tr.Start,
			tr.End,
		))
	})

	DescribeTable("Should ask for a copy only when a file left the database", func(
		ctx SpecContext,
		rep cesium.Report,
		advice types.GomegaMatcher,
	) {
		Expect(described(ctx, rep)).To(advice)
	},
		Entry("a file that is gone", cesium.Report{
			Removed: []cesium.RepairSegment{{Key: 7, Segment: 1}},
		}, ContainSubstring(keepCopy)),
		Entry("a file that the repair set aside", cesium.Report{
			Unrecovered: []cesium.RepairFile{{Key: 9, Segment: 4}},
		}, ContainSubstring(keepCopy)),
		Entry("samples in a file that stays", cesium.Report{
			Unplaced: []cesium.RepairExtent{{Key: 8, Segment: 2, Samples: 5}},
		}, Not(ContainSubstring("copy"))),
	)

	It("Should name at most 20 entries, and count the rest", func(ctx SpecContext) {
		removed := make([]cesium.RepairSegment, 23)
		for i := range removed {
			removed[i] = cesium.RepairSegment{Key: 7, Segment: uint64(i + 1)}
		}
		Expect(described(ctx, cesium.Report{Removed: removed})).To(And(
			ContainSubstring(
				"segment 20 of channel 7, whose file is gone; and 3 more, "+
					"which the log of the Core lists.",
			),
			Not(ContainSubstring("segment 21 ")),
		))
	})

	It("Should name once each channel whose delete was in the damage", func(
		ctx SpecContext,
	) {
		Expect(described(ctx, cesium.Report{Lost: []cesium.RepairRecord{
			{Kind: "Tombstone", Key: 9},
			{Kind: "Commit", Key: 5},
			{Kind: "Tombstone", Key: 7},
			{Kind: "Tombstone", Key: 9},
		}})).To(ContainSubstring("samples that a user deleted can be back in channels " +
			"7, 9."))
	})

	It("Should name the channels whose segments the repair loads from older parts",
		func(ctx SpecContext) {
			Expect(described(ctx, cesium.Report{
				Revived: []cesium.Revived{{Key: 9, Segments: 2}, {Key: 4, Segments: 1}},
				Lost:    []cesium.RepairRecord{{Kind: "Tombstone", Key: 9}},
			})).To(ContainSubstring("samples that a user deleted can be back in " +
				"channels 4, 9."))
		})

	It("Should stay at later starts, and keep the list of an earlier repair", func(
		ctx SpecContext,
	) {
		for g := range uint64(2) {
			start(storage.RepairedError{
				Report: cesium.Report{Repaired: true, Generation: g + 2},
			})
			Eventually(raised).
				WithArguments(ctx, fmt.Sprintf("storage_fault/repaired/%d", g+2)).
				Should(HaveField("Variant", status.VariantWarning))
		}
		start(cleanFailed())
		Eventually(raised).WithArguments(ctx, "storage_fault/clean").
			Should(HaveField("Variant", status.VariantError))
		MustSucceed(raised(ctx, "storage_fault/repaired/2"))
		MustSucceed(raised(ctx, "storage_fault/repaired/3"))
	})
})
