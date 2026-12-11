// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// dpEntry is one entry of a dpTask, which writes Command and reads State.
type dpEntry struct {
	Command uint32
	State   uint32
}

// dpTask holds channels in a list of entries, in a key list, in a field with no Drop,
// and in a Detach list.
type dpTask struct {
	Key     string
	Entries []dpEntry
	Keys    []uint32
	Index   uint32
	Plotted []uint32
	Linked  []gorp.Target
}

func (t dpTask) GorpKey() string { return t.Key }

// dpEntryRef returns a Restrict reference to the channel that field reads from each
// entry of a dpTask, whose Drop calls drop.
func dpEntryRef(
	name string,
	field func(e dpEntry) uint32,
	drop func(t **dpTask, k uint32),
) gorp.Reference[string, *dpTask] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *dpTask, uint32]{
		Name:     name,
		Table:    "channel",
		OnDelete: gorp.Restrict,
		Kind:     gorp.Use,
		Targets: func(t **dpTask) []uint32 {
			var out []uint32
			for _, e := range (*t).Entries {
				if k := field(e); k != 0 {
					out = append(out, k)
				}
			}
			return out
		},
		Drop: drop,
	})
}

// dpDropEntries returns a Drop that removes each entry whose field reads k.
func dpDropEntries(field func(e dpEntry) uint32) func(t **dpTask, k uint32) {
	return func(t **dpTask, k uint32) {
		(*t).Entries = slices.DeleteFunc((*t).Entries, func(e dpEntry) bool {
			return field(e) == k
		})
	}
}

var _ = Describe("Drop", func() {
	var (
		db        *gorp.DB
		channels  *gorp.Table[uint32, *pdChannel]
		tasks     *gorp.Table[string, *dpTask]
		rewritten []*dpTask
		command   = func(e dpEntry) uint32 { return e.Command }
		state     = func(e dpEntry) uint32 { return e.State }
		// dropCommand and detachPlotted are the Drop of entries.command and the Detach
		// of plotted, which a spec can replace before open.
		dropCommand   func(t **dpTask, k uint32)
		detachPlotted func(t **dpTask, k uint32)
		open          = func(ctx SpecContext) {
			GinkgoHelper()
			db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
			channels = MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[uint32, *pdChannel]{
					DB:     db,
					Name:   "channel",
					Issued: func(uint32) bool { return true },
				}),
			)
			tasks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *dpTask]{
				DB:   db,
				Name: "task",
				References: []gorp.Reference[string, *dpTask]{
					dpEntryRef("entries.command", command, dropCommand),
					dpEntryRef("entries.state", state, dpDropEntries(state)),
					gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *dpTask, uint32]{
							Name:     "keys",
							Table:    "channel",
							OnDelete: gorp.Restrict,
							Kind:     gorp.Use,
							Targets:  func(t **dpTask) []uint32 { return slices.Clone((*t).Keys) },
							Drop: func(t **dpTask, k uint32) {
								(*t).Keys = slices.DeleteFunc(
									(*t).Keys,
									func(v uint32) bool {
										return v == k
									},
								)
							},
						},
					),
					gorp.NewTargetReference(gorp.TargetReferenceConfig[string, *dpTask]{
						Name:     "linked",
						Tables:   []string{"channel"},
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets: func(t **dpTask) []gorp.Target {
							return slices.Clone((*t).Linked)
						},
						Drop: func(t **dpTask, target gorp.Target) {
							(*t).Linked = slices.DeleteFunc(
								(*t).Linked,
								func(v gorp.Target) bool {
									return v == target
								},
							)
						},
					}),
					pdChannelRef("index", gorp.Restrict, func(t **dpTask) []uint32 {
						return []uint32{(*t).Index}
					}, 0),
					gorp.NewKeyReference(
						gorp.KeyReferenceConfig[string, *dpTask, uint32]{
							Name:     "plotted",
							Table:    "channel",
							OnDelete: gorp.Detach,
							Kind:     gorp.Use,
							Targets: func(t **dpTask) []uint32 {
								return slices.Clone((*t).Plotted)
							},
							Detach: detachPlotted,
						},
					),
				},
				OnRewrite: func(_ context.Context, _ gorp.Tx, t *dpTask) error {
					rewritten = append(rewritten, t)
					return nil
				},
			}))
			for k := uint32(1); k <= 4; k++ {
				Expect(
					channels.NewCreate().Entry(new(&pdChannel{Key: k})).Exec(ctx, db),
				).
					To(Succeed())
			}
		}
		create = func(ctx SpecContext, entries ...*dpTask) {
			GinkgoHelper()
			Expect(tasks.NewCreate().Entries(&entries).Exec(ctx, db)).To(Succeed())
		}
		retrieve = func(ctx SpecContext, k string) *dpTask {
			GinkgoHelper()
			var t *dpTask
			Expect(tasks.NewRetrieve().
				Where(gorp.MatchKeys[string, *dpTask](k)).
				Entry(&t).
				Exec(ctx, db)).To(Succeed())
			return t
		}
		exists = func(ctx SpecContext, k uint32) bool {
			GinkgoHelper()
			return MustSucceed(channels.NewRetrieve().
				Where(gorp.MatchKeys[uint32, *pdChannel](k)).
				Exists(ctx, db))
		}
		// deleteDropping deletes the channels with keys in one transaction, dropping
		// each Restrict holder that drop picks.
		deleteDropping = func(
			ctx SpecContext,
			keys []uint32,
			drop func(holder gorp.Target) bool,
		) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				effects, err := channels.PlanDelete(ctx, tx, keys)
				if err != nil {
					return err
				}
				if effects, err = effects.Drop(drop); err != nil {
					return err
				}
				return channels.NewDelete().
					Where(gorp.MatchKeys[uint32, *pdChannel](keys...)).
					Planned(effects).
					Exec(ctx, tx)
			})
		}
		task = func(k string) gorp.Target { return gorp.Target{Table: "task", Key: k} }
		pick = func(holder gorp.Target) func(gorp.Target) bool {
			return func(t gorp.Target) bool { return t == holder }
		}
		effect = func(task, reference string, target uint32) gorp.DeleteEffect {
			return gorp.DeleteEffect{
				Holder:    gorp.Target{Table: "task", Key: task},
				Reference: reference,
				Kind:      gorp.Use,
				Target:    gorp.NewTarget("channel", target),
			}
		}
	)
	BeforeEach(func() {
		rewritten = nil
		dropCommand = dpDropEntries(command)
		detachPlotted = func(t **dpTask, k uint32) {
			(*t).Plotted = slices.DeleteFunc((*t).Plotted, func(v uint32) bool {
				return v == k
			})
		}
	})

	Describe("DeleteEffects.Drop", func() {
		It("Should move a picked holder from Restricts to Drops, once for each link",
			func(ctx SpecContext) {
				open(ctx)
				create(
					ctx,
					&dpTask{
						Key:     "t",
						Entries: []dpEntry{{Command: 1, State: 2}, {Command: 3}},
						Keys:    []uint32{1},
					},
					&dpTask{Key: "u", Index: 1},
				)
				effects := MustSucceed(channels.PlanDelete(ctx, db, []uint32{1, 2}))
				Expect(effects.Restricts).To(HaveLen(2))
				dropped := MustSucceed(effects.Drop(pick(task("t"))))
				Expect(dropped.Restricts).To(Equal([]gorp.DeleteEffect{
					effect("u", "index", 1),
				}))
				Expect(dropped.Drops).To(Equal([]gorp.DeleteEffect{
					effect("t", "entries.command", 1),
					effect("t", "keys", 1),
					effect("t", "entries.state", 2),
				}))
				Expect(effects.Restricts).To(HaveLen(2))
				Expect(effects.Drops).To(BeEmpty())
			})

		It("Should return the effects unchanged when it picks no holder",
			func(ctx SpecContext) {
				open(ctx)
				create(ctx, &dpTask{Key: "t", Keys: []uint32{1}})
				effects := MustSucceed(channels.PlanDelete(ctx, db, []uint32{1}))
				Expect(MustSucceed(effects.Drop(pick(task("u"))))).To(Equal(effects))
			})

		It("Should fail with a validation error when a picked holder holds a target "+
			"through a reference with no Drop", func(ctx SpecContext) {
			open(ctx)
			create(ctx, &dpTask{
				Key:     "t",
				Entries: []dpEntry{{Command: 1}},
				Index:   1,
			})
			effects := MustSucceed(channels.PlanDelete(ctx, db, []uint32{1}))
			Expect(effects.Drop(pick(task("t")))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot drop channel 1 from task t because it references it "+
						"through index, which cannot drop",
				)),
			))
		})
	})

	Describe("Delete", func() {
		It("Should remove each list entry and key that holds a deleted channel",
			func(ctx SpecContext) {
				open(ctx)
				create(ctx, &dpTask{
					Key:     "t",
					Entries: []dpEntry{{Command: 1, State: 2}, {Command: 3, State: 4}},
					Keys:    []uint32{1, 3},
				})
				Expect(deleteDropping(ctx, []uint32{1}, pick(task("t")))).To(Succeed())
				Expect(exists(ctx, 1)).To(BeFalse())
				Expect(exists(ctx, 2)).To(BeTrue())
				t := retrieve(ctx, "t")
				Expect(t.Entries).To(Equal([]dpEntry{{Command: 3, State: 4}}))
				Expect(t.Keys).To(Equal([]uint32{3}))
			})

		It(
			"Should remove a target that a target reference holds",
			func(ctx SpecContext) {
				open(ctx)
				create(ctx, &dpTask{
					Key: "t",
					Linked: []gorp.Target{
						gorp.NewTarget("channel", uint32(1)),
						gorp.NewTarget("channel", uint32(3)),
					},
				})
				Expect(deleteDropping(ctx, []uint32{1}, pick(task("t")))).To(Succeed())
				Expect(exists(ctx, 1)).To(BeFalse())
				Expect(retrieve(ctx, "t").Linked).To(Equal([]gorp.Target{
					gorp.NewTarget("channel", uint32(3)),
				}))
			},
		)

		It("Should drop an entry once when both of its channels go",
			func(ctx SpecContext) {
				open(ctx)
				create(ctx, &dpTask{
					Key:     "t",
					Entries: []dpEntry{{Command: 1, State: 2}, {Command: 3, State: 4}},
				})
				Expect(deleteDropping(ctx, []uint32{1, 2}, pick(task("t")))).
					To(Succeed())
				Expect(retrieve(ctx, "t").Entries).
					To(Equal([]dpEntry{{Command: 3, State: 4}}))
			})

		It("Should run OnRewrite with the entry as written", func(ctx SpecContext) {
			open(ctx)
			create(ctx, &dpTask{
				Key:     "t",
				Entries: []dpEntry{{Command: 1}, {Command: 3}},
			})
			Expect(deleteDropping(ctx, []uint32{1}, pick(task("t")))).To(Succeed())
			Expect(rewritten).To(HaveLen(1))
			Expect(rewritten[0].Key).To(Equal("t"))
			Expect(rewritten[0].Entries).To(Equal([]dpEntry{{Command: 3}}))
		})

		It("Should refuse with a Restrict holder that Drop did not pick, and delete "+
			"nothing", func(ctx SpecContext) {
			open(ctx)
			create(
				ctx,
				&dpTask{Key: "t", Keys: []uint32{1}},
				&dpTask{Key: "u", Keys: []uint32{1}},
			)
			Expect(deleteDropping(ctx, []uint32{1}, pick(task("t")))).
				To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", uint32(1)),
					Holder:    task("u"),
					Reference: "keys",
				}))
			Expect(exists(ctx, 1)).To(BeTrue())
			Expect(retrieve(ctx, "t").Keys).To(Equal([]uint32{1}))
		})

		It("Should fail and delete nothing when a picked holder holds a target "+
			"through a reference with no Drop", func(ctx SpecContext) {
			open(ctx)
			create(ctx, &dpTask{
				Key:     "t",
				Entries: []dpEntry{{Command: 1}},
				Index:   1,
			})
			Expect(deleteDropping(ctx, []uint32{1}, pick(task("t")))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("through index, which cannot drop")),
			))
			Expect(exists(ctx, 1)).To(BeTrue())
			Expect(retrieve(ctx, "t").Entries).To(Equal([]dpEntry{{Command: 1}}))
			Expect(rewritten).To(BeEmpty())
		})

		It("Should fail and delete nothing when a Drop leaves the link",
			func(ctx SpecContext) {
				dropCommand = func(**dpTask, uint32) {}
				open(ctx)
				create(ctx, &dpTask{Key: "t", Entries: []dpEntry{{Command: 1}}})
				Expect(deleteDropping(ctx, []uint32{1}, pick(task("t")))).
					To(MatchError(ContainSubstring(
						"task t still holds channel 1 through entries.command after " +
							"its Drop",
					)))
				Expect(exists(ctx, 1)).To(BeTrue())
				Expect(rewritten).To(BeEmpty())
			})

		It("Should fail and delete nothing when a Detach leaves the link",
			func(ctx SpecContext) {
				detachPlotted = func(**dpTask, uint32) {}
				open(ctx)
				create(ctx, &dpTask{Key: "t", Plotted: []uint32{1}})
				Expect(channels.NewDelete().
					Where(gorp.MatchKeys[uint32, *pdChannel](1)).
					Exec(ctx, db)).To(MatchError(ContainSubstring(
					"task t still holds channel 1 through plotted after its Detach",
				)))
				Expect(exists(ctx, 1)).To(BeTrue())
				Expect(retrieve(ctx, "t").Plotted).To(Equal([]uint32{1}))
			})
	})
})
