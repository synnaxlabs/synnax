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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Entries", func() {
	var (
		db         *gorp.DB
		svc        *impact.Service
		entriesErr error
	)
	label, rng := resource.TypeLabel, resource.TypeRange
	labelOf := func(k string) resource.ID { return resource.ID{Type: label, Key: k} }
	rangeOf := func(k string) resource.ID { return resource.ID{Type: rng, Key: k} }
	folder := resource.ID{Type: resource.TypeGroup, Key: "folder"}
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		entriesErr = nil
		svc = MustSucceed(impact.OpenService(impact.ServiceConfig{
			Deleters: map[resource.Type]impact.Deleter{
				label: {
					Plan: func(
						_ context.Context,
						_ gorp.Snapshot,
						ids []resource.ID,
					) ([]resource.ID, gorp.DeleteEffects, error) {
						return ids, gorp.DeleteEffects{}, nil
					},
					Delete: func(
						context.Context,
						gorp.Tx,
						[]resource.ID,
						gorp.DeleteEffects,
					) error {
						return nil
					},
					// Each label delete touches the range of its key, in a folder that
					// visible can hide.
					Entries: func(
						_ context.Context,
						_ gorp.Snapshot,
						removed []resource.ID,
						_ gorp.DeleteEffects,
						visible func(resource.ID) bool,
					) (shown, hidden []impact.Entry, err error) {
						if entriesErr != nil {
							return nil, nil, entriesErr
						}
						for _, id := range removed {
							e := impact.Entry{
								Record: rangeOf(id.Key),
								Effect: impact.EffectDelete,
								Path:   new("folder." + id.Key),
							}
							if visible != nil && !visible(folder) {
								hidden = append(hidden, e)
							} else {
								shown = append(shown, e)
							}
						}
						return shown, hidden, nil
					},
				},
			},
			RecordOf: func(t gorp.Target) resource.ID {
				return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
			},
		}))
	})

	It("Should add the entries of a Deleter to the plan, sorted by record", func(
		ctx SpecContext,
	) {
		plan := MustSucceed(svc.Plan(
			ctx,
			db,
			[]resource.ID{labelOf("2"), labelOf("1")},
			impact.PlanOptions{},
		))
		Expect(plan.Entries).To(Equal([]impact.Entry{
			{Record: rangeOf("1"), Effect: impact.EffectDelete, Path: new("folder.1")},
			{Record: rangeOf("2"), Effect: impact.EffectDelete, Path: new("folder.2")},
		}))
	})

	It("Should count an added entry that the caller cannot see", func(
		ctx SpecContext,
	) {
		plan := MustSucceed(svc.Plan(
			ctx,
			db,
			[]resource.ID{labelOf("1"), labelOf("2")},
			impact.PlanOptions{
				Visible: func(id resource.ID) bool { return id != rangeOf("1") },
			},
		))
		Expect(plan.Entries).To(ConsistOf(HaveField("Record", rangeOf("2"))))
		Expect(plan.Hidden.Delete).To(BeEquivalentTo(1))
	})

	It("Should count an entry that its Deleter hides beyond its record", func(
		ctx SpecContext,
	) {
		plan := MustSucceed(svc.Plan(
			ctx,
			db,
			[]resource.ID{labelOf("1")},
			impact.PlanOptions{
				Visible: func(id resource.ID) bool { return id != folder },
			},
		))
		Expect(plan.Entries).To(BeEmpty())
		Expect(plan.Hidden.Delete).To(BeEquivalentTo(1))
	})

	It("Should fail the plan with the error of Entries", func(ctx SpecContext) {
		entriesErr = errors.New("entries failed")
		Expect(svc.Plan(
			ctx,
			db,
			[]resource.ID{labelOf("1")},
			impact.PlanOptions{},
		)).Error().To(MatchError(entriesErr))
	})

	Describe("A noted record that the delete holds", func() {
		var (
			noteSvc *impact.Service
			kind    func(e gorp.DeleteEffect) gorp.DeleteEffects
		)
		held := gorp.Target{Table: "range", Key: "r"}
		note := impact.Entry{
			Record: rangeOf("r"),
			Effect: impact.EffectKeep,
			Notes:  []impact.Note{impact.NoteBareRebind},
		}
		BeforeEach(func() {
			noteSvc = MustSucceed(impact.OpenService(impact.ServiceConfig{
				Deleters: map[resource.Type]impact.Deleter{
					label: {
						Plan: func(
							_ context.Context,
							_ gorp.Snapshot,
							ids []resource.ID,
						) ([]resource.ID, gorp.DeleteEffects, error) {
							e := gorp.DeleteEffect{
								Target: gorp.Target{Table: "label"},
								Holder: held,
							}
							return ids, kind(e), nil
						},
						Delete: func(
							context.Context,
							gorp.Tx,
							[]resource.ID,
							gorp.DeleteEffects,
						) error {
							return nil
						},
						// Each delete notes the range that holds the label.
						Entries: func(
							_ context.Context,
							_ gorp.Snapshot,
							_ []resource.ID,
							_ gorp.DeleteEffects,
							visible func(resource.ID) bool,
						) (shown, hidden []impact.Entry, err error) {
							if visible != nil && !visible(note.Record) {
								return nil, []impact.Entry{note}, nil
							}
							return []impact.Entry{note}, nil, nil
						},
					},
				},
				RecordOf: func(t gorp.Target) resource.ID {
					return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
				},
			}))
		})
		plan := func(ctx SpecContext, visible func(resource.ID) bool) impact.Plan {
			GinkgoHelper()
			return MustSucceed(noteSvc.Plan(
				ctx,
				db,
				[]resource.ID{labelOf("1")},
				impact.PlanOptions{Visible: visible},
			))
		}

		DescribeTable(
			"Should give the note to the entry of the record's effect",
			func(
				ctx SpecContext,
				k func(gorp.DeleteEffect) gorp.DeleteEffects,
				effect impact.Effect,
			) {
				kind = k
				entries := plan(ctx, nil).Entries
				Expect(entries).To(HaveLen(1))
				Expect(entries[0].Effect).To(Equal(effect))
				Expect(entries[0].Notes).To(Equal([]impact.Note{impact.NoteBareRebind}))
			},
			Entry("a restrict", func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Restricts: []gorp.DeleteEffect{e}}
			}, impact.EffectRestrict),
			Entry("a detach", func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Detaches: []gorp.DeleteEffect{e}}
			}, impact.EffectDetach),
		)

		It("Should list a record that keeps a weak link once, as the noted entry", func(
			ctx SpecContext,
		) {
			kind = func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Weak: []gorp.DeleteEffect{e}}
			}
			p := plan(ctx, nil)
			Expect(p.Entries).To(Equal([]impact.Entry{note}))
			Expect(p.Kept).To(BeZero())
		})

		DescribeTable(
			"Should count a hidden noted record once, under its effect",
			func(
				ctx SpecContext,
				k func(gorp.DeleteEffect) gorp.DeleteEffects,
				hidden impact.Hidden,
			) {
				kind = k
				p := plan(ctx, func(id resource.ID) bool { return id != note.Record })
				Expect(p.Entries).To(BeEmpty())
				Expect(p.Hidden).To(Equal(hidden))
				Expect(p.Kept).To(BeZero())
			},
			Entry("a restrict", func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Restricts: []gorp.DeleteEffect{e}}
			}, impact.Hidden{Restrict: 1}),
			Entry("a weak link", func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Weak: []gorp.DeleteEffect{e}}
			}, impact.Hidden{Keep: 1}),
		)
	})

	Describe("Token", func() {
		records := []resource.ID{labelOf("1")}
		withPath := func(path *string) impact.Plan {
			return impact.Plan{Entries: []impact.Entry{
				{Record: rangeOf("1"), Effect: impact.EffectDelete, Path: path},
			}}
		}

		It("Should change when the path of an entry changes", func() {
			Expect(impact.Token("delete", records, withPath(new("a.b")))).
				ToNot(Equal(impact.Token("delete", records, withPath(new("a.c")))))
		})

		It("Should tell an absent path from an empty one", func() {
			Expect(impact.Token("delete", records, withPath(nil))).
				ToNot(Equal(impact.Token("delete", records, withPath(new("")))))
		})

		DescribeTable(
			"Should change when only the notes of an entry change",
			func(a, b []impact.Note) {
				withNotes := func(notes []impact.Note) impact.Plan {
					return impact.Plan{Entries: []impact.Entry{{
						Record: rangeOf("1"),
						Effect: impact.EffectKeep,
						Notes:  notes,
					}}}
				}
				Expect(impact.Token("rename_group", records, withNotes(a))).
					ToNot(Equal(impact.Token("rename_group", records, withNotes(b))))
			},
			Entry("none and one", nil, []impact.Note{impact.NoteUnparsed}),
			Entry(
				"two kinds",
				[]impact.Note{impact.NoteUnparsed},
				[]impact.Note{impact.NoteBareRebind},
			),
		)

		It("Should give each kind of change its own token", func() {
			Expect(impact.Token("delete_groups", records, impact.Plan{})).
				ToNot(Equal(impact.Token("ungroup_groups", records, impact.Plan{})))
		})

		It("Should give one value of a change one token", func() {
			Expect(impact.Token("rename_group", records, impact.Plan{}, "a")).
				To(Equal(impact.Token("rename_group", records, impact.Plan{}, "a")))
		})

		DescribeTable(
			"Should give two values of a change two tokens",
			func(a, b []string) {
				Expect(impact.Token("rename_group", records, impact.Plan{}, a...)).
					ToNot(Equal(
						impact.Token("rename_group", records, impact.Plan{}, b...),
					))
			},
			Entry("two names", []string{"a"}, []string{"b"}),
			Entry("one text split two ways", []string{"ab", ""}, []string{"a", "b"}),
			Entry("two values in two orders", []string{"a", "b"}, []string{"b", "a"}),
		)
	})
})
