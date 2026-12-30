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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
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
					// Each label delete touches the range of its key.
					Entries: func(
						_ context.Context,
						_ gorp.Snapshot,
						removed []resource.ID,
						_ gorp.DeleteEffects,
					) ([]impact.Entry, error) {
						if entriesErr != nil {
							return nil, entriesErr
						}
						entries := make([]impact.Entry, len(removed))
						for i, id := range removed {
							entries[i] = impact.Entry{
								Record: rangeOf(id.Key),
								Effect: impact.EffectDelete,
								Path:   new("folder." + id.Key),
							}
						}
						return entries, nil
					},
				},
			},
			RecordOf: func(t gorp.Target) resource.ID {
				return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
			},
			Names: noNames,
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

	It("Should fail the plan with the error of Entries", func(ctx SpecContext) {
		entriesErr = errors.New("entries failed")
		Expect(svc.Plan(
			ctx,
			db,
			[]resource.ID{labelOf("1")},
			impact.PlanOptions{},
		)).Error().To(MatchError(entriesErr))
	})

	It("Should apply with no token and no picks without calling Entries", func(
		ctx SpecContext,
	) {
		entriesErr = errors.New("entries failed")
		records := []resource.ID{labelOf("1")}
		var applied impact.Plan
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			applied, err = svc.Apply(ctx, tx, records, impact.ApplyOptions{})
			return err
		})).To(Succeed())
		Expect(applied).To(Equal(impact.Plan{Records: records}))
	})

	It("Should list the records to stop with no token without calling Entries",
		func(ctx SpecContext) {
			entriesErr = errors.New("entries failed")
			Expect(svc.Stopping(
				ctx,
				db,
				[]resource.ID{labelOf("1")},
				impact.ApplyOptions{},
			)).To(BeEmpty())
		},
	)

	DescribeTable("Should fail an apply that returns or checks its entries with the "+
		"error of Entries",
		func(ctx SpecContext, opts impact.ApplyOptions) {
			entriesErr = errors.New("entries failed")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Apply(ctx, tx, []resource.ID{labelOf("1")}, opts)
				return err
			})).To(MatchError(entriesErr))
		},
		Entry("with a token", impact.ApplyOptions{Token: "stale"}),
		Entry("with picks", impact.ApplyOptions{
			Picks: map[resource.ID]impact.Effect{labelOf("2"): impact.EffectDelete},
		}),
	)

	It("Should offer only cancel on a holder of a type with no Deleter", func(
		ctx SpecContext,
	) {
		records := []resource.ID{labelOf("1")}
		noDeleter := MustSucceed(impact.OpenService(impact.ServiceConfig{
			Deleters: map[resource.Type]impact.Deleter{label: {
				Plan: func(
					_ context.Context,
					_ gorp.Snapshot,
					ids []resource.ID,
				) ([]resource.ID, gorp.DeleteEffects, error) {
					return ids, gorp.DeleteEffects{Restricts: []gorp.DeleteEffect{{
						Target: gorp.Target{Table: "label", Key: "1"},
						Holder: gorp.Target{Table: "range", Key: "r"},
					}}}, nil
				},
				Delete: func(
					context.Context,
					gorp.Tx,
					[]resource.ID,
					gorp.DeleteEffects,
				) error {
					return nil
				},
			}},
			RecordOf: func(t gorp.Target) resource.ID {
				return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
			},
			Names: noNames,
		}))
		p := MustSucceed(noDeleter.Plan(ctx, db, records, impact.PlanOptions{}))
		Expect(p.Entries).To(Equal([]impact.Entry{{
			Record:  rangeOf("r"),
			Effect:  impact.EffectRestrict,
			Choices: []impact.Effect{impact.EffectCancel},
			Default: new(impact.EffectCancel),
		}}))
		apply := func(picks map[resource.ID]impact.Effect) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := noDeleter.Apply(
					ctx, tx, records, impact.ApplyOptions{Picks: picks},
				)
				return err
			})
		}
		Expect(apply(nil)).To(BeAssignableToTypeOf(gorp.RestrictError{}))
		Expect(apply(map[resource.ID]impact.Effect{
			rangeOf("r"): impact.EffectDelete,
		})).To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot take delete")),
		))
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
						) ([]impact.Entry, error) {
							return []impact.Entry{note}, nil
						},
					},
					rng: {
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
					},
				},
				RecordOf: func(t gorp.Target) resource.ID {
					return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
				},
				Names: noNames,
			}))
		})
		plan := func(ctx SpecContext) impact.Plan {
			GinkgoHelper()
			return MustSucceed(noteSvc.Plan(
				ctx,
				db,
				[]resource.ID{labelOf("1")},
				impact.PlanOptions{},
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
				entries := plan(ctx).Entries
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

		It("Should leave the note off the entry of a record that the delete cascades "+
			"to", func(ctx SpecContext) {
			kind = func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Cascades: []gorp.DeleteEffect{e}}
			}
			Expect(plan(ctx).Entries).To(Equal([]impact.Entry{
				{Record: rangeOf("r"), Effect: impact.EffectCascade},
			}))
		})

		It("Should list a record that keeps a weak link once, as the noted entry", func(
			ctx SpecContext,
		) {
			kind = func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Weak: []gorp.DeleteEffect{e}}
			}
			p := plan(ctx)
			Expect(p.Entries).To(Equal([]impact.Entry{note}))
			Expect(p.Kept).To(BeZero())
		})

		It("Should not take a hidden weak holder off Kept when a note lists it", func(
			ctx SpecContext,
		) {
			kind = func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Weak: []gorp.DeleteEffect{e}}
			}
			p := MustSucceed(noteSvc.Plan(
				ctx,
				db,
				[]resource.ID{labelOf("1")},
				impact.PlanOptions{
					Allowed: func(resource.ID) (bool, error) { return false, nil },
				},
			))
			Expect(p.Entries).To(Equal([]impact.Entry{note}))
			Expect(p.Kept).To(BeZero())
		})

		It("Should leave the notes off the entry of a record that a pick deletes", func(
			ctx SpecContext,
		) {
			kind = func(e gorp.DeleteEffect) gorp.DeleteEffects {
				return gorp.DeleteEffects{Restricts: []gorp.DeleteEffect{e}}
			}
			records := []resource.ID{labelOf("1")}
			picks := map[resource.ID]impact.Effect{rangeOf("r"): impact.EffectDelete}
			deleted := []impact.Entry{{
				Record:  rangeOf("r"),
				Effect:  impact.EffectRestrict,
				Choices: []impact.Effect{impact.EffectCancel, impact.EffectDelete},
				Default: new(impact.EffectCancel),
			}}
			planned := MustSucceed(noteSvc.Plan(
				ctx,
				db,
				records,
				impact.PlanOptions{Picks: picks},
			))
			Expect(planned.Entries).To(Equal(deleted))
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = noteSvc.Apply(ctx, tx, records, impact.ApplyOptions{
					Token: planned.Token,
					Picks: picks,
				})
				return err
			})).To(Succeed())
			Expect(applied.Entries).To(Equal(deleted))
		})
	})

	Describe("A noted record that the delete removes", func() {
		var noted resource.ID
		BeforeEach(func() {
			plain := impact.Deleter{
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
			}
			noting := plain
			noting.Entries = func(
				context.Context,
				gorp.Snapshot,
				[]resource.ID,
				gorp.DeleteEffects,
			) ([]impact.Entry, error) {
				return []impact.Entry{{
					Record: noted,
					Effect: impact.EffectKeep,
					Notes:  []impact.Note{impact.NoteBareRebind},
				}}, nil
			}
			svc = MustSucceed(impact.OpenService(impact.ServiceConfig{
				Deleters: map[resource.Type]impact.Deleter{label: noting, rng: plain},
				RecordOf: func(t gorp.Target) resource.ID {
					return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
				},
				Names: noNames,
			}))
		})

		DescribeTable(
			"Should leave the record out of the entries",
			func(ctx SpecContext, record resource.ID) {
				noted = record
				Expect(MustSucceed(svc.Plan(
					ctx,
					db,
					[]resource.ID{labelOf("1"), rangeOf("1")},
					impact.PlanOptions{},
				)).Entries).To(BeEmpty())
			},
			Entry("of the batch that notes it", labelOf("1")),
			Entry("of another batch", rangeOf("1")),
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

		It("Should give records in any order and with repeats one token", func() {
			Expect(
				impact.Token(
					"delete",
					[]resource.ID{labelOf("2"), labelOf("1")},
					impact.Plan{},
				),
			).
				To(Equal(impact.Token(
					"delete",
					[]resource.ID{labelOf("1"), labelOf("2"), labelOf("1")},
					impact.Plan{},
				)))
		})
	})

	Describe("SortedRecords", func() {
		DescribeTable(
			"Should sort records by type, then key, with no repeats",
			func(records, sorted []resource.ID) {
				given := slices.Clone(records)
				Expect(impact.SortedRecords(records)).To(Equal(sorted))
				Expect(records).To(Equal(given))
			},
			Entry("no records", []resource.ID{}, []resource.ID{}),
			Entry(
				"sorted records",
				[]resource.ID{labelOf("1"), labelOf("2")},
				[]resource.ID{labelOf("1"), labelOf("2")},
			),
			Entry(
				"keys out of order",
				[]resource.ID{labelOf("2"), labelOf("1")},
				[]resource.ID{labelOf("1"), labelOf("2")},
			),
			Entry(
				"types out of order",
				[]resource.ID{rangeOf("1"), labelOf("2")},
				[]resource.ID{labelOf("2"), rangeOf("1")},
			),
			Entry(
				"a repeat",
				[]resource.ID{labelOf("1"), labelOf("2"), labelOf("1")},
				[]resource.ID{labelOf("1"), labelOf("2")},
			),
		)
	})
})
