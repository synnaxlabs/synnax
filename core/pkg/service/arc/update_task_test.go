// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// insertCharActions returns an insert action for each of inserts.
func insertCharActions(inserts []crdt.Insert) []arc.Action {
	out := make([]arc.Action, len(inserts))
	for i, op := range inserts {
		out[i] = arc.NewInsertCharAction(arc.InsertCharPayload{
			ID:     op.ID,
			Origin: op.Origin,
			Side:   op.Side,
			Char:   op.Char,
		})
	}
	return out
}

var _ = Describe("UpdateTask", func() {
	var (
		a  arc.Arc
		tx gorp.Tx
	)
	BeforeEach(func() { tx = DeferClose(db.OpenTx()) })

	createArc := func(ctx SpecContext, raw string) {
		GinkgoHelper()
		a = newAutomation(
			arc.Base{
				Name:   "deployable",
				Source: arc.Source{Variant: arc.TextSource{Text: newText(raw)}},
			},
		)
		Expect(svc.NewWriter(tx).Create(ctx, &a)).To(Succeed())
	}

	retrieveTask := func(ctx SpecContext, key task.Key) task.Task {
		GinkgoHelper()
		var tsk task.Task
		Expect(taskSvc.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&tsk).
			Exec(ctx, tx)).To(Succeed())
		return tsk
	}

	It("Should reject a rack on a module", func(ctx SpecContext) {
		m := newModule(
			arc.Base{Name: "mod", Source: arc.Source{Variant: arc.TextSource{}}},
		)
		Expect(svc.NewWriter(tx).Create(ctx, &m)).To(Succeed())
		Expect(svc.NewWriter(tx).
			UpdateTask(ctx, m.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)})).
			Error().To(MatchError(ContainSubstring("module")))
	})

	It(
		"Should create a task on the rack stamped with the arc's hash",
		func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			tsk := MustSucceed(
				svc.NewWriter(tx).
					UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)}),
			)
			Expect(tsk).ToNot(BeNil())
			Expect(tsk.Rack).To(HaveValue(Equal(testRack.Key)))
			Expect(tsk.Type).To(Equal(arc.TaskType))
			Expect(tsk.Name).To(Equal(a.Base().Name))
			Expect(tsk.Config).To(HaveKeyWithValue("arc_key", a.Base().Key.String()))
			Expect(tsk.Config).To(HaveKey("hash"))
			stored := retrieveTask(ctx, tsk.Key)
			Expect(stored.ConfigHash).ToNot(BeEmpty())
		},
	)

	It("Should reuse the task when the rack is set again", func(ctx SpecContext) {
		createArc(ctx, "a -> b")
		w := svc.NewWriter(tx)
		first := MustSucceed(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)}),
		)
		second := MustSucceed(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)}),
		)
		Expect(second.Key).To(Equal(first.Key))
		stored := retrieveTask(ctx, first.Key)
		Expect(stored.ConfigHash).To(Equal(retrieveTask(ctx, second.Key).ConfigHash))
	})

	It("Should keep the task's identity on a rack move", func(ctx SpecContext) {
		createArc(ctx, "a -> b")
		other := &rack.Rack{Name: "Other Rack"}
		Expect(rackSvc.NewWriter(tx).Create(ctx, other)).To(Succeed())
		w := svc.NewWriter(tx)
		first := MustSucceed(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)}),
		)
		moved := MustSucceed(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(other.Key)}),
		)
		Expect(moved.Key).To(Equal(first.Key))
		Expect(retrieveTask(ctx, first.Key).Rack).To(HaveValue(Equal(other.Key)))
	})

	It(
		"Should restamp the hash when the rack is set after a program change",
		func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			w := svc.NewWriter(tx)
			first := MustSucceed(
				w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(testRack.Key)},
				),
			)
			firstHash := retrieveTask(ctx, first.Key).ConfigHash
			Expect(w.Apply(
				ctx,
				a.Base().Key,
				insertCharActions(crdt.New(2).Insert(0, "x"))...,
			)).To(Succeed())
			second := MustSucceed(
				w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(testRack.Key)},
				),
			)
			Expect(retrieveTask(ctx, second.Key).ConfigHash).ToNot(Equal(firstHash))
		},
	)

	It("Should unbind the arc by deleting its task", func(ctx SpecContext) {
		createArc(ctx, "a -> b")
		w := svc.NewWriter(tx)
		tsk := MustSucceed(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)}),
		)
		Expect(
			MustSucceed(
				w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Unbind: true}),
			),
		).To(BeNil())
		Expect(taskSvc.NewRetrieve().Where(task.MatchKeys(tsk.Key)).Exec(ctx, tx)).
			To(MatchError(query.ErrNotFound))
	})

	It(
		"Should be a no-op to unbind an arc with no task",
		func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			Expect(
				MustSucceed(
					svc.NewWriter(tx).
						UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Unbind: true}),
				),
			).To(BeNil())
		},
	)

	It("Should reject unbinding a running arc", func(ctx SpecContext) {
		createArc(ctx, "a -> b")
		w := svc.NewWriter(tx)
		tsk := MustSucceed(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)}),
		)
		stored := retrieveTask(ctx, tsk.Key)
		stat := task.Status{
			Owner:   new(stored.ResourceID()),
			Name:    stored.Name,
			Variant: status.VariantSuccess,
			Message: "running",
			Time:    telem.Now(),
			Details: task.NewStatusDetails(stored, true),
		}
		Expect(statusSvc.NewWriter(tx).Set(ctx, &stat)).To(Succeed())
		Expect(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Unbind: true}),
		).Error().
			To(MatchError(validate.ErrValidation))
		Expect(taskSvc.NewRetrieve().Where(task.MatchKeys(tsk.Key)).Exec(ctx, tx)).
			To(Succeed())
	})

	Describe("Performance", func() {
		performance := func(ctx SpecContext, key task.Key) any {
			GinkgoHelper()
			return retrieveTask(ctx, key).Config["performance"]
		}

		It("Should default a new task to auto", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			w := svc.NewWriter(tx)
			tsk := MustSucceed(
				w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(testRack.Key)},
				),
			)
			Expect(performance(ctx, tsk.Key)).To(Equal("auto"))
		})

		It("Should set the performance with the rack", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			tsk := MustSucceed(
				svc.NewWriter(tx).UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
					Rack:        new(testRack.Key),
					Performance: new(arctask.PerformanceHigh),
				}),
			)
			Expect(performance(ctx, tsk.Key)).To(Equal("high"))
		})

		It("Should set the performance of a bound arc", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			w := svc.NewWriter(tx)
			first := MustSucceed(
				w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(testRack.Key)},
				),
			)
			firstHash := retrieveTask(ctx, first.Key).ConfigHash
			second := MustSucceed(w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Performance: new(arctask.PerformanceLow),
			}))
			Expect(second.Key).To(Equal(first.Key))
			Expect(second.Rack).To(HaveValue(Equal(testRack.Key)))
			stored := retrieveTask(ctx, first.Key)
			Expect(stored.Config["performance"]).To(Equal("low"))
			Expect(stored.ConfigHash).ToNot(Equal(firstHash))
		})

		It("Should keep the performance on a rack move", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			other := &rack.Rack{Name: "Other Rack"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, other)).To(Succeed())
			w := svc.NewWriter(tx)
			tsk := MustSucceed(w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack:        new(testRack.Key),
				Performance: new(arctask.PerformanceMedium),
			}))
			MustSucceed(
				w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(other.Key)}),
			)
			Expect(performance(ctx, tsk.Key)).To(Equal("medium"))
		})

		It("Should reject an unknown performance", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			Expect(svc.NewWriter(tx).UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack:        new(testRack.Key),
				Performance: new(arctask.Performance("extreme")),
			})).Error().To(MatchError(ContainSubstring("invalid performance: extreme")))
		})
	})

	Describe("Auto start", func() {
		autoStart := func(ctx SpecContext, key task.Key) any {
			GinkgoHelper()
			return retrieveTask(ctx, key).Config["auto_start"]
		}

		It("Should default a new task to off", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			tsk := MustSucceed(
				svc.NewWriter(tx).UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(testRack.Key)},
				),
			)
			Expect(autoStart(ctx, tsk.Key)).To(BeFalse())
		})

		It("Should set auto start of a bound arc", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			w := svc.NewWriter(tx)
			first := MustSucceed(w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack:        new(testRack.Key),
				Performance: new(arctask.PerformanceHigh),
			}))
			second := MustSucceed(w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				AutoStart: new(true),
			}))
			Expect(second.Key).To(Equal(first.Key))
			stored := retrieveTask(ctx, first.Key)
			Expect(stored.Config["auto_start"]).To(BeTrue())
			Expect(stored.Config["performance"]).To(Equal("high"))
		})

		It("Should keep auto start on a rack move", func(ctx SpecContext) {
			createArc(ctx, "a -> b")
			other := &rack.Rack{Name: "Other Rack"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, other)).To(Succeed())
			w := svc.NewWriter(tx)
			tsk := MustSucceed(w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack:      new(testRack.Key),
				AutoStart: new(true),
			}))
			MustSucceed(
				w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(other.Key)}),
			)
			Expect(autoStart(ctx, tsk.Key)).To(BeTrue())
		})
	})

	DescribeTable(
		"Should reject a task setting of an arc with no rack",
		func(ctx SpecContext, update arc.TaskUpdate) {
			createArc(ctx, "a -> b")
			w := svc.NewWriter(tx)
			Expect(w.UpdateTask(ctx, a.Base().Key, update)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot set the task settings of an arc with no rack",
				)),
			))
		},
		Entry("performance", arc.TaskUpdate{Performance: new(arctask.PerformanceHigh)}),
		Entry("auto start", arc.TaskUpdate{AutoStart: new(true)}),
	)

	DescribeTable(
		"Should reject a task field on an unbind",
		func(ctx SpecContext, update arc.TaskUpdate, field string) {
			createArc(ctx, "a -> b")
			w := svc.NewWriter(tx)
			tsk := MustSucceed(
				w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(testRack.Key)},
				),
			)
			update.Unbind = true
			Expect(w.UpdateTask(ctx, a.Base().Key, update)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field+": must be empty when unbinding")),
			))
			Expect(taskSvc.NewRetrieve().Where(task.MatchKeys(tsk.Key)).Exec(ctx, tx)).
				To(Succeed())
		},
		Entry("rack", arc.TaskUpdate{Rack: new(rack.Key(1))}, "rack"),
		Entry(
			"performance",
			arc.TaskUpdate{Performance: new(arctask.PerformanceHigh)},
			"performance",
		),
		Entry("auto start", arc.TaskUpdate{AutoStart: new(true)}, "auto_start"),
	)

	It("Should reject a rack of 0", func(ctx SpecContext) {
		createArc(ctx, "a -> b")
		w := svc.NewWriter(tx)
		tsk := MustSucceed(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)}),
		)
		Expect(
			w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(rack.Key(0))}),
		).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("rack: must be a rack, not 0")),
		))
		Expect(taskSvc.NewRetrieve().Where(task.MatchKeys(tsk.Key)).Exec(ctx, tx)).
			To(Succeed())
	})

	It("Should return not found for a nonexistent arc", func(ctx SpecContext) {
		Expect(
			svc.NewWriter(tx).
				UpdateTask(ctx, uuid.New(), arc.TaskUpdate{Rack: new(testRack.Key)}),
		).Error().
			To(MatchError(query.ErrNotFound))
	})
})

var _ = DescribeTable(
	"TaskUpdate.Validate",
	func(update arc.TaskUpdate, msg string) {
		if msg == "" {
			Expect(update.Validate()).To(Succeed())
			return
		}
		Expect(update.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(msg)),
		))
	},
	Entry("an empty update", arc.TaskUpdate{}, ""),
	Entry("a rack", arc.TaskUpdate{Rack: new(rack.Key(1))}, ""),
	Entry("an unbind", arc.TaskUpdate{Unbind: true}, ""),
	Entry(
		"a rack of 0",
		arc.TaskUpdate{Rack: new(rack.Key(0))},
		"rack: must be a rack, not 0",
	),
	Entry(
		"an unbind with a rack",
		arc.TaskUpdate{Unbind: true, Rack: new(rack.Key(1))},
		"rack: must be empty when unbinding",
	),
	Entry(
		"an unbind with a performance",
		arc.TaskUpdate{Unbind: true, Performance: new(arctask.PerformanceHigh)},
		"performance: must be empty when unbinding",
	),
	Entry(
		"an unbind with auto start",
		arc.TaskUpdate{Unbind: true, AutoStart: new(false)},
		"auto_start: must be empty when unbinding",
	),
)

var _ = Describe("Task sync", func() {
	var a arc.Arc

	createArc := func(ctx SpecContext, mode arc.Mode) {
		GinkgoHelper()
		src := arc.Source{Variant: arc.TextSource{}}
		if mode == arc.ModeGraph {
			src.Variant = arc.GraphSource{}
		}
		a = newAutomation(arc.Base{Name: "syncable", Source: src})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		key := a.Base().Key
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
	}

	// taskConfigHash returns a poll function for Eventually/Consistently: the task
	// sync runs on a debouncer, so hash assertions after a dispatch must wait.
	taskConfigHash := func(ctx SpecContext, key task.Key) func() string {
		return func() string {
			var tsk task.Task
			if err := taskSvc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&tsk).
				Exec(ctx, db); err != nil {
				return ""
			}
			return tsk.ConfigHash
		}
	}

	toDeleteActions := func(deletes []crdt.Delete) []arc.Action {
		out := make([]arc.Action, len(deletes))
		for i, op := range deletes {
			out[i] = arc.NewDeleteCharAction(arc.DeleteCharPayload{ID: op.ID})
		}
		return out
	}

	setNode := func(x float64) []arc.Action {
		return []arc.Action{arc.NewSetNodeAction(arc.SetNodePayload{
			Node: graph.Node{Key: "n1", Position: spatial.XY{X: x}},
		})}
	}

	updateTask := func(ctx SpecContext) *task.Task {
		GinkgoHelper()
		var tsk *task.Task
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = svc.NewWriter(tx).
				UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(testRack.Key)})
			return err
		})).To(Succeed())
		return tsk
	}
	taskName := func(ctx SpecContext, key task.Key) func() string {
		return func() string {
			var tsk task.Task
			if err := taskSvc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&tsk).
				Exec(ctx, db); err != nil {
				return ""
			}
			return tsk.Name
		}
	}

	It("Should rename the task when a dispatch renames the Arc", func(ctx SpecContext) {
		createArc(ctx, arc.ModeText)
		tsk := updateTask(ctx)
		Expect(dispatch(ctx, a.Base().Key, "", []arc.Action{
			arc.NewSetAction(
				arc.SetPayload{Path: []string{"name"}, Value: "renamed_by_dispatch"},
			),
		})).To(Succeed())
		Eventually(taskName(ctx, tsk.Key)).Should(Equal("renamed_by_dispatch"))
	})

	It(
		"Should keep the pending task rename when a delete of the Arc rolls back",
		func(ctx SpecContext) {
			createArc(ctx, arc.ModeText)
			tsk := updateTask(ctx)
			Expect(dispatch(ctx, a.Base().Key, "", []arc.Action{
				arc.NewSetAction(arc.SetPayload{
					Path:  []string{"name"},
					Value: "renamed_before_rollback",
				}),
			})).To(Succeed())
			rollback := errors.New("rolled back")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Delete(ctx, a.Base().Key); err != nil {
					return err
				}
				return rollback
			})).To(MatchError(rollback))
			Eventually(taskName(ctx, tsk.Key)).Should(Equal("renamed_before_rollback"))
		},
	)

	It(
		"Should rewrite the task config when an edit changes the content",
		func(ctx SpecContext) {
			createArc(ctx, arc.ModeText)
			tsk := updateTask(ctx)
			before := retrieveTask(ctx, db, tsk.Key)
			client := crdt.New(2)
			Expect(
				dispatch(
					ctx,
					a.Base().Key,
					"dk",
					insertCharActions(client.Insert(0, "x")),
				),
			).
				To(Succeed())
			Eventually(taskConfigHash(ctx, tsk.Key)).
				ShouldNot(Equal(before.ConfigHash))
			after := retrieveTask(ctx, db, tsk.Key)
			Expect(after.Config["hash"]).ToNot(Equal(before.Config["hash"]))
		},
	)

	It("Should keep the performance when an edit changes the content", func(
		ctx SpecContext,
	) {
		createArc(ctx, arc.ModeText)
		var tsk *task.Task
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = svc.NewWriter(tx).UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack:        new(testRack.Key),
				Performance: new(arctask.PerformanceHigh),
			})
			return err
		})).To(Succeed())
		before := retrieveTask(ctx, db, tsk.Key)
		Expect(dispatch(
			ctx,
			a.Base().Key,
			"dk",
			insertCharActions(crdt.New(2).Insert(0, "x")),
		)).To(Succeed())
		Eventually(taskConfigHash(ctx, tsk.Key)).ShouldNot(Equal(before.ConfigHash))
		Expect(retrieveTask(ctx, db, tsk.Key).Config["performance"]).To(Equal("high"))
	})

	It("Should apply a rename of the Arc to its task", func(ctx SpecContext) {
		createArc(ctx, arc.ModeText)
		tsk := updateTask(ctx)
		rec := &Recorder[task.Key, task.Action]{}
		DeferCleanup(taskSvc.OnAction(rec.Record))
		Expect(dispatch(ctx, a.Base().Key, "", []arc.Action{
			arc.NewSetAction(arc.SetPayload{
				Path:  []string{"name"},
				Value: "renamed_by_sync",
			}),
		})).To(Succeed())
		Eventually(rec.Snapshot).Should(ContainElement(SatisfyAll(
			HaveField("Key", tsk.Key),
			HaveField("Actions", ContainElement(task.NewSetAction(task.SetPayload{
				Path:  []string{"name"},
				Value: "renamed_by_sync",
			}))),
		)))
		Expect(rec.Snapshot()).ToNot(ContainElement(HaveField(
			"Actions",
			ContainElement(HaveField("Type", task.ActionTypeCreate)),
		)))
	})

	It("Should apply a rack move to the task of the Arc", func(ctx SpecContext) {
		other := rack.Rack{Name: "Move Target"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskSvc.NewWriter(tx).DeleteRacks(ctx, other.Key)
			})).To(Succeed())
		})
		createArc(ctx, arc.ModeText)
		tsk := updateTask(ctx)
		rec := &Recorder[task.Key, task.Action]{}
		DeferCleanup(taskSvc.OnAction(rec.Record))
		var moved *task.Task
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			moved, err = svc.NewWriter(tx).
				UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: new(other.Key)})
			return err
		})).To(Succeed())
		Expect(moved.Key).To(Equal(tsk.Key))
		Expect(moved.Rack).To(HaveValue(Equal(other.Key)))
		frames := lo.Filter(rec.Snapshot(), func(
			f actions.Scoped[task.Key, task.Action],
			_ int,
		) bool {
			return f.Key == tsk.Key
		})
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Actions).To(ContainElements(
			task.NewSetAction(task.SetPayload{
				Path:  []string{"name"},
				Value: a.Base().Name,
			}),
			task.NewSetAction(task.SetPayload{
				Path:  []string{"rack"},
				Value: other.Key,
			}),
		))
		Expect(frames[0].Actions).ToNot(ContainElement(
			HaveField("Type", task.ActionTypeCreate),
		))
	})

	It("Should not create a task for an arc with no rack bound", func(ctx SpecContext) {
		unbound := newAutomation(
			arc.Base{Name: "unbound", Source: arc.Source{Variant: arc.TextSource{}}},
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &unbound)
		})).To(Succeed())
		client := crdt.New(2)
		Expect(
			dispatch(
				ctx,
				unbound.Base().Key,
				"dk",
				insertCharActions(client.Insert(0, "x")),
			),
		).To(Succeed())
		tasksByName := func(g Gomega) {
			GinkgoHelper()
			var tasks []task.Task
			g.Expect(taskSvc.NewRetrieve().
				Where(task.MatchNames(unbound.Base().Name)).
				Entries(&tasks).
				Exec(ctx, db)).To(Succeed())
			g.Expect(tasks).To(BeEmpty())
		}
		Consistently(
			tasksByName,
			time.Millisecond*100,
			time.Millisecond*10,
		).Should(Succeed())
	})

	It("Should leave the task config on a layout-only edit", func(ctx SpecContext) {
		createArc(ctx, arc.ModeGraph)
		Expect(dispatch(ctx, a.Base().Key, "dk", setNode(0))).To(Succeed())
		tsk := updateTask(ctx)
		before := retrieveTask(ctx, db, tsk.Key)
		Expect(dispatch(ctx, a.Base().Key, "dk", setNode(9))).To(Succeed())
		Consistently(
			taskConfigHash(ctx, tsk.Key),
			time.Millisecond*100,
			time.Millisecond*10,
		).
			Should(Equal(before.ConfigHash))
	})

	It(
		"Should restore the deployed config when an edit is undone",
		func(ctx SpecContext) {
			createArc(ctx, arc.ModeText)
			tsk := updateTask(ctx)
			before := retrieveTask(ctx, db, tsk.Key)
			client := crdt.New(2)
			Expect(
				dispatch(
					ctx,
					a.Base().Key,
					"dk",
					insertCharActions(client.Insert(0, "x")),
				),
			).
				To(Succeed())
			// An in-flight sync of the insert can commit after the delete, so wait for
			// it. Otherwise the edited hash lands during the Consistently below.
			Eventually(taskConfigHash(ctx, tsk.Key)).
				ShouldNot(Equal(before.ConfigHash))
			Expect(
				dispatch(
					ctx,
					a.Base().Key,
					"dk",
					toDeleteActions(client.Delete(0, 1)),
				),
			).
				To(Succeed())
			Eventually(taskConfigHash(ctx, tsk.Key)).Should(Equal(before.ConfigHash))
			Consistently(
				taskConfigHash(ctx, tsk.Key),
				time.Millisecond*100,
				time.Millisecond*10,
			).
				Should(Equal(before.ConfigHash))
		},
	)
})
