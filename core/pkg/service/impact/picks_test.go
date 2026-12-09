// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Picks", func() {
	seen := resource.ID{Type: "panel", Key: "seen"}
	healEntry := func(record resource.ID) impact.Entry {
		return impact.Entry{
			Record:  record,
			Effect:  impact.EffectRetarget,
			Choices: []impact.Effect{impact.EffectRetarget, impact.EffectKeep},
			Default: new(impact.EffectRetarget),
		}
	}

	Describe("NewPicks", func() {
		It("Should refuse a pick that is not a choice", func() {
			Expect(impact.NewPicks(impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectRestrict},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("restrict is not a choice")),
			))
		})
	})

	Describe("Of", func() {
		of := func(opts impact.PlanOptions, e impact.Entry) impact.Effect {
			GinkgoHelper()
			return MustSucceed(MustSucceed(impact.NewPicks(opts)).Of(e))
		}

		It("Should return the default of an entry with no pick", func() {
			Expect(of(impact.PlanOptions{}, healEntry(seen))).
				To(Equal(impact.EffectRetarget))
		})

		It("Should return the pick that names an entry", func() {
			Expect(of(impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectKeep},
			}, healEntry(seen))).To(Equal(impact.EffectKeep))
		})

		It("Should return nothing for an entry that offers no pick", func() {
			Expect(of(
				impact.PlanOptions{},
				impact.Entry{Record: seen, Effect: impact.EffectRetarget},
			)).To(BeEmpty())
		})

		It("Should refuse a pick that the entry does not offer", func() {
			chosen := MustSucceed(impact.NewPicks(impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectDelete},
			}))
			Expect(chosen.Of(healEntry(seen))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot take delete")),
			))
		})
	})
})

var _ = Describe("CompareEntries", func() {
	It("Should order entries by record type, then key", func() {
		entries := []impact.Entry{
			{Record: resource.ID{Type: "panel", Key: "a"}},
			{Record: resource.ID{Type: "channel", Key: "2"}},
			{Record: resource.ID{Type: "channel", Key: "1"}},
		}
		slices.SortFunc(entries, impact.CompareEntries)
		Expect(entries).To(Equal([]impact.Entry{
			{Record: resource.ID{Type: "channel", Key: "1"}},
			{Record: resource.ID{Type: "channel", Key: "2"}},
			{Record: resource.ID{Type: "panel", Key: "a"}},
		}))
	})
})
