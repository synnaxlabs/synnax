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
	var (
		seen   = resource.ID{Type: "panel", Key: "seen"}
		unseen = resource.ID{Type: "panel", Key: "unseen"}
	)
	visible := func(id resource.ID) bool { return id != unseen }
	healEntry := func(record resource.ID) impact.Entry {
		return impact.Entry{
			Record:  record,
			Effect:  impact.EffectRetarget,
			Choices: []impact.Effect{impact.EffectRetarget, impact.EffectKeep},
			Default: new(impact.EffectRetarget),
		}
	}

	Describe("NewPicks", func() {
		DescribeTable("Should refuse a pick that is not a choice",
			func(opts impact.PlanOptions, message string) {
				Expect(impact.NewPicks(opts)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("named", impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectRestrict},
			}, "restrict is not a choice"),
			Entry("hidden", impact.PlanOptions{
				Hidden: new(impact.EffectCascade),
			}, "cascade is not a choice"),
		)
	})

	Describe("Of", func() {
		of := func(opts impact.PlanOptions, e impact.Entry) impact.Effect {
			GinkgoHelper()
			return MustSucceed(impact.NewPicks(opts)).Of(e)
		}

		It("Should return the default of an entry with no pick", func() {
			Expect(of(impact.PlanOptions{}, healEntry(seen))).
				To(Equal(impact.EffectRetarget))
		})

		It("Should return the pick that names a visible entry", func() {
			Expect(of(impact.PlanOptions{
				Picks:   map[resource.ID]impact.Effect{seen: impact.EffectKeep},
				Visible: visible,
			}, healEntry(seen))).To(Equal(impact.EffectKeep))
		})

		It("Should give a hidden entry the hidden pick, not a named one", func() {
			Expect(of(impact.PlanOptions{
				Picks:   map[resource.ID]impact.Effect{unseen: impact.EffectKeep},
				Visible: visible,
			}, healEntry(unseen))).To(Equal(impact.EffectRetarget))
			Expect(of(impact.PlanOptions{
				Hidden:  new(impact.EffectKeep),
				Visible: visible,
			}, healEntry(unseen))).To(Equal(impact.EffectKeep))
		})

		It("Should leave a hidden entry that does not offer the hidden pick", func() {
			Expect(of(impact.PlanOptions{
				Hidden:  new(impact.EffectCancel),
				Visible: visible,
			}, healEntry(unseen))).To(Equal(impact.EffectRetarget))
		})

		It("Should return nothing for an entry that offers no pick", func() {
			Expect(of(
				impact.PlanOptions{},
				impact.Entry{Record: seen, Effect: impact.EffectRetarget},
			)).To(BeEmpty())
		})

		It(
			"Should return the default of an entry that does not offer the pick",
			func() {
				opts := impact.PlanOptions{
					Picks: map[resource.ID]impact.Effect{seen: impact.EffectDelete},
				}
				Expect(of(opts, healEntry(seen))).To(Equal(impact.EffectRetarget))
				Expect(of(
					opts,
					impact.Entry{Record: seen, Effect: impact.EffectUpdateText},
				)).To(BeEmpty())
			},
		)
	})

	Describe("Check", func() {
		var (
			other = resource.ID{Type: "panel", Key: "other"}
			text  = impact.Entry{Record: seen, Effect: impact.EffectUpdateText}
		)
		check := func(opts impact.PlanOptions, entries ...impact.Entry) error {
			GinkgoHelper()
			return MustSucceed(impact.NewPicks(opts)).Check(entries)
		}

		DescribeTable("Should accept a pick that has no entry to refuse it",
			func(opts impact.PlanOptions, entries ...impact.Entry) {
				Expect(check(opts, entries...)).To(Succeed())
			},
			Entry("no picks", impact.PlanOptions{}, text),
			Entry("an entry that offers the pick", impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectKeep},
			}, healEntry(seen)),
			Entry("one entry of the record that offers the pick", impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectKeep},
			}, text, healEntry(seen)),
			Entry("a record with no entry", impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{other: impact.EffectDelete},
			}, healEntry(seen)),
			Entry("a hidden record", impact.PlanOptions{
				Picks:   map[resource.ID]impact.Effect{unseen: impact.EffectDelete},
				Visible: visible,
			}, healEntry(unseen)),
		)

		DescribeTable("Should refuse a pick that no entry of its record offers",
			func(opts impact.PlanOptions, message string, entries ...impact.Entry) {
				Expect(check(opts, entries...)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("an entry with other choices", impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectDelete},
			}, "entry panel:seen cannot take delete", healEntry(seen)),
			Entry("an entry with no choice", impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{seen: impact.EffectKeep},
			}, "entry panel:seen cannot take keep", text),
			Entry("the smallest of two records", impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{
					seen:  impact.EffectDelete,
					other: impact.EffectDelete,
				},
			}, "entry panel:other cannot take delete", healEntry(seen), healEntry(other)),
		)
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
