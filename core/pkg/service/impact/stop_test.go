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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// linkedLabel is a label that a linkedRange holds.
type linkedLabel struct{ Key string }

func (l linkedLabel) GorpKey() string { return l.Key }

// linkedRange holds labels through Labels, whose links can drop, and through Parent,
// whose link cannot.
type linkedRange struct {
	Key    string
	Labels []string
	Parent string
}

func (r linkedRange) GorpKey() string { return r.Key }

var _ = Describe("Stop", func() {
	var (
		db      *gorp.DB
		stopped [][]resource.ID
		stopErr error
		svc     *impact.Service
	)
	label, rng := resource.TypeLabel, resource.TypeRange
	labelOf := func(k string) resource.ID { return resource.ID{Type: label, Key: k} }
	rangeOf := func(k string) resource.ID { return resource.ID{Type: rng, Key: k} }
	// deleter returns a Deleter whose records each restrict holds one of the same key
	// and type holder, or none for an empty holder.
	deleter := func(holder resource.Type) impact.Deleter {
		return impact.Deleter{
			Plan: func(
				_ context.Context,
				_ gorp.Snapshot,
				ids []resource.ID,
			) ([]resource.ID, gorp.DeleteEffects, error) {
				var effects gorp.DeleteEffects
				if holder != "" {
					for _, id := range ids {
						effects.Restricts = append(effects.Restricts, gorp.DeleteEffect{
							Holder: gorp.Target{Table: string(holder), Key: id.Key},
							Target: gorp.Target{Table: string(id.Type), Key: id.Key},
						})
					}
				}
				return ids, effects, nil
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
	}
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		stopped, stopErr = nil, nil
		ranges := deleter("")
		ranges.Stop = func(_ context.Context, removed []resource.ID) error {
			stopped = append(stopped, removed)
			return stopErr
		}
		svc = MustSucceed(impact.OpenService(impact.ServiceConfig{
			Deleters: map[resource.Type]impact.Deleter{
				label: deleter(rng),
				rng:   ranges,
			},
			RecordOf: func(t gorp.Target) resource.ID {
				return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
			},
			Names: noNames,
		}))
	})

	Describe("Stopping", func() {
		It("Should list the records that the delete removes of a type that stops", func(
			ctx SpecContext,
		) {
			Expect(
				svc.Stopping(
					ctx,
					db,
					[]resource.ID{rangeOf("1")},
					impact.ApplyOptions{},
				),
			).
				To(Equal([]resource.ID{rangeOf("1")}))
		})

		It("Should list a record that a delete pick adds to the delete", func(
			ctx SpecContext,
		) {
			Expect(
				svc.Stopping(ctx, db, []resource.ID{labelOf("1")}, impact.ApplyOptions{
					Picks: map[resource.ID]impact.Effect{
						rangeOf("1"): impact.EffectDelete,
					},
				}),
			).To(Equal([]resource.ID{rangeOf("1")}))
		})

		It(
			"Should list nothing when an entry cancels the delete",
			func(ctx SpecContext) {
				Expect(
					svc.Stopping(
						ctx,
						db,
						[]resource.ID{labelOf("1")},
						impact.ApplyOptions{},
					),
				).
					To(BeEmpty())
			},
		)

		It("Should list the records of a delete whose token is current", func(
			ctx SpecContext,
		) {
			ids := []resource.ID{rangeOf("1")}
			current := MustSucceed(svc.Plan(ctx, db, ids, impact.PlanOptions{}))
			Expect(svc.Stopping(ctx, db, ids, impact.ApplyOptions{
				Token: current.Token,
			})).To(Equal(ids))
		})

		It("Should list nothing for the token of another plan", func(ctx SpecContext) {
			Expect(
				svc.Stopping(ctx, db, []resource.ID{rangeOf("1")}, impact.ApplyOptions{
					Token: "0000000000000000",
				}),
			).To(BeEmpty())
		})

		It("Should list nothing of a type that does not stop", func(ctx SpecContext) {
			Expect(
				svc.Stopping(ctx, db, []resource.ID{labelOf("1")}, impact.ApplyOptions{
					Picks: map[resource.ID]impact.Effect{
						rangeOf("1"): impact.EffectCancel,
					},
				}),
			).To(BeEmpty())
		})

		It("Should refuse a pick that is not a choice", func(ctx SpecContext) {
			Expect(
				svc.Stopping(ctx, db, []resource.ID{labelOf("1")}, impact.ApplyOptions{
					Picks: map[resource.ID]impact.Effect{rangeOf("1"): "restrict"},
				}),
			).Error().
				To(MatchError(ContainSubstring("restrict is not a choice")))
			Expect(stopped).To(BeEmpty())
		})
	})

	Describe("Stop", func() {
		It("Should run the Stop of a type on its records", func(ctx SpecContext) {
			ids := []resource.ID{rangeOf("1"), rangeOf("2")}
			Expect(svc.Stop(ctx, ids)).To(Succeed())
			Expect(stopped).To(Equal([][]resource.ID{ids}))
		})

		It("Should return the error of a Stop", func(ctx SpecContext) {
			stopErr = errors.New("driver unreachable")
			Expect(svc.Stop(ctx, []resource.ID{rangeOf("1")})).
				To(MatchError("driver unreachable"))
		})
	})

	Describe("Drop", func() {
		var dropping *impact.Service
		BeforeEach(func() {
			ranges := deleter("")
			ranges.Stop = func(_ context.Context, removed []resource.ID) error {
				stopped = append(stopped, removed)
				return nil
			}
			dropping = MustSucceed(impact.OpenService(impact.ServiceConfig{
				Deleters: map[resource.Type]impact.Deleter{
					label: deleter(rng),
					rng:   ranges,
				},
				Drops: set.New(rng),
				RecordOf: func(t gorp.Target) resource.ID {
					return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
				},
				Names: noNames,
			}))
		})
		dropPick := impact.ApplyOptions{
			Picks: map[resource.ID]impact.Effect{rangeOf("1"): impact.EffectDrop},
		}

		It("Should offer drop on the entry of a type that Drops holds", func(
			ctx SpecContext,
		) {
			p := MustSucceed(dropping.Plan(
				ctx,
				db,
				[]resource.ID{labelOf("1")},
				impact.PlanOptions{},
			))
			Expect(p.Entries).To(HaveLen(1))
			Expect(p.Entries[0].Choices).To(Equal([]impact.Effect{
				impact.EffectCancel,
				impact.EffectDrop,
				impact.EffectDelete,
			}))
		})

		It("Should offer no drop on the entry of a type that Drops does not hold", func(
			ctx SpecContext,
		) {
			p := MustSucceed(svc.Plan(
				ctx,
				db,
				[]resource.ID{labelOf("1")},
				impact.PlanOptions{},
			))
			Expect(p.Entries[0].Choices).To(Equal([]impact.Effect{
				impact.EffectCancel,
				impact.EffectDelete,
			}))
		})

		It("Should list a record that a pick drops from in Stopping", func(
			ctx SpecContext,
		) {
			Expect(dropping.Stopping(
				ctx,
				db,
				[]resource.ID{labelOf("1")},
				dropPick,
			)).To(Equal([]resource.ID{rangeOf("1")}))
		})

		It("Should give a drop pick the token of no picks", func(ctx SpecContext) {
			ids := []resource.ID{labelOf("1")}
			picked := MustSucceed(dropping.Plan(ctx, db, ids, impact.PlanOptions{
				Picks: dropPick.Picks,
			}))
			plain := MustSucceed(dropping.Plan(ctx, db, ids, impact.PlanOptions{}))
			Expect(picked.Token).To(Equal(plain.Token))
		})

		Describe("Links", func() {
			var linked *impact.Service
			BeforeEach(func(ctx SpecContext) {
				db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
				StartRun(db.Run)
				labels := MustOpen(gorp.OpenTable(
					ctx,
					gorp.TableConfig[string, *linkedLabel]{DB: db, Name: string(label)},
				))
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *linkedRange]{
					DB:   db,
					Name: string(rng),
					References: []gorp.Reference[string, *linkedRange]{
						gorp.NewKeyReference(
							gorp.KeyReferenceConfig[string, *linkedRange, string]{
								Name:     "labels",
								Table:    string(label),
								OnDelete: gorp.Restrict,
								Kind:     gorp.Use,
								Targets: func(r *linkedRange) []string {
									return slices.Clone(r.Labels)
								},
								Drop: func(r *linkedRange, k string) {
									r.Labels = slices.DeleteFunc(
										r.Labels,
										func(l string) bool { return l == k },
									)
								},
							},
						),
						gorp.NewKeyReference(
							gorp.KeyReferenceConfig[string, *linkedRange, string]{
								Name:     "parent",
								Table:    string(label),
								OnDelete: gorp.Restrict,
								Kind:     gorp.Use,
								Targets: func(r *linkedRange) []string {
									if r.Parent == "" {
										return nil
									}
									return []string{r.Parent}
								},
							},
						),
					},
				}))
				labelDeleter := deleter("")
				labelDeleter.Plan = func(
					ctx context.Context,
					snap gorp.Snapshot,
					ids []resource.ID,
				) ([]resource.ID, gorp.DeleteEffects, error) {
					keys := lo.Map(ids, func(id resource.ID, _ int) string {
						return id.Key
					})
					effects, err := labels.PlanDelete(ctx, snap, keys)
					return ids, effects, err
				}
				linked = MustSucceed(impact.OpenService(impact.ServiceConfig{
					Deleters: map[resource.Type]impact.Deleter{
						label: labelDeleter,
						rng:   deleter(""),
					},
					Drops: set.New(rng),
					RecordOf: func(t gorp.Target) resource.ID {
						return resource.ID{Type: resource.Type(t.Table), Key: t.Key}
					},
					Names: noNames,
				}))
				Expect(gorp.NewCreate[string, *linkedLabel]().
					Entry(&linkedLabel{Key: "1"}).
					Exec(ctx, db)).To(Succeed())
			})

			DescribeTable(
				"Should offer drop only when each link of the holder can drop",
				func(ctx SpecContext, holder linkedRange, choices []impact.Effect) {
					Expect(gorp.NewCreate[string, *linkedRange]().
						Entry(&holder).
						Exec(ctx, db)).To(Succeed())
					p := MustSucceed(linked.Plan(
						ctx,
						db,
						[]resource.ID{labelOf("1")},
						impact.PlanOptions{},
					))
					Expect(p.Entries).To(HaveLen(1))
					Expect(p.Entries[0].Record).To(Equal(rangeOf("1")))
					Expect(p.Entries[0].Choices).To(Equal(choices))
				},
				Entry(
					"a range that holds the label only through links that can drop",
					linkedRange{Key: "1", Labels: []string{"1"}},
					[]impact.Effect{
						impact.EffectCancel,
						impact.EffectDrop,
						impact.EffectDelete,
					},
				),
				Entry(
					"a range that also holds the label through a link with no Drop",
					linkedRange{Key: "1", Labels: []string{"1"}, Parent: "1"},
					[]impact.Effect{impact.EffectCancel, impact.EffectDelete},
				),
			)
		})
	})
})
