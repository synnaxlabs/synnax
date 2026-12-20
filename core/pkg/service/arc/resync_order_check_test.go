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
	"context"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	arclang "github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Resync order check", func() {
	DescribeTable("Should end with the program of the last edit when the resync that "+
		"a create queued compiles the text from before the edit", func(
		ctx SpecContext,
		releaseEarly bool,
	) {
		var (
			hold     atomic.Bool
			resyncs  atomic.Int32
			entered  = make(chan string, 1)
			release  = make(chan struct{})
		)
		compile := func(
			ctx context.Context,
			a arc.AutomationArc,
			root *symbol.Symbol,
			opts ...arclang.Option,
		) (arclang.Program, error) {
			src, ok := a.Source.Variant.(arc.TextSource)
			if !ok {
				return arclang.Program{}, errors.Newf("source is a %T", a.Source.Variant)
			}
			text := src.Text.Materialize()
			if ctx.Value(deployMarker{}) == nil {
				resyncs.Add(1)
				if hold.CompareAndSwap(true, false) {
					entered <- text.Raw
					select {
					case <-release:
					case <-ctx.Done():
						return arclang.Program{}, ctx.Err()
					}
				}
			}
			return arclang.CompileText(ctx, text, root, opts...)
		}
		// A long debounce keeps the resync of the edit from firing before the held
		// resync writes.
		s := MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
			DB:               db,
			Table:            arcTable,
			Channel:          channelSvc,
			Group:            groupSvc,
			Task:             taskSvc,
			MatchTasks:       arcTaskSvc.MatchArcs,
			Status:           statusSvc,
			Calculation:      calculationSvc,
			ImEx:             imex.NewService(),
			TaskSyncDebounce: 300 * telem.Millisecond,
			Compile:          compile,
		}))
		StartRun(s.Run)
		// The Create queues the resync that this spec holds. The deploy with a zero
		// Build compiles in its own transaction and queues none.
		hold.Store(true)
		a := newAutomation(arc.Base{
			Name:   "resync_order",
			Source: arc.Source{Variant: arc.TextSource{}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return s.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return s.NewWriter(tx).Delete(ctx, a.Base().Key)
			})).To(Succeed())
		})
		// stateOf returns the config hash and the program hash of the task with key.
		stateOf := func(key task.Key) [2]any {
			var tsk task.Task
			if err := taskSvc.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&tsk).
				Exec(ctx, db); err != nil {
				return [2]any{}
			}
			return [2]any{tsk.ConfigHash, tsk.Config["hash"]}
		}
		hashNow := func() string {
			compiled := MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
			return MustSucceed(arc.HashProgram(*compiled.Program))
		}
		var tsk *task.Task
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = s.NewWriter(tx).UpdateTask(
				context.WithValue(ctx, deployMarker{}, true),
				a.Base().Key,
				arc.TaskUpdate{Rack: new(testRack.Key), Build: arc.Build{}},
			)
			return err
		})).To(Succeed())
		oldHash := hashNow()
		deployed := stateOf(tsk.Key)
		var heldText string
		Eventually(entered).Should(Receive(&heldText))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return s.NewWriter(tx).Apply(
				ctx,
				a.Base().Key,
				insertCharActions(crdt.New(2).Insert(0, "func f() {}"))...,
			)
		})).To(Succeed())
		newHash := hashNow()
		// Without an early release, the fire of the edit's resync cancels the held one.
		unblock := sync.OnceFunc(func() { close(release) })
		DeferCleanup(unblock)
		if releaseEarly {
			unblock()
		}
		var seen [][2]any
		last := deployed
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			if v := stateOf(tsk.Key); v != last {
				seen = append(seen, v)
				last = v
			}
			time.Sleep(time.Millisecond)
		}
		GinkgoWriter.Printf(
			"RESULT releaseEarly=%t heldText=%q resyncs=%d deployed=%v oldHash=%s newHash=%s seen=%v "+
				"final=%v\n",
			releaseEarly, heldText, resyncs.Load(), deployed, oldHash, newHash, seen, last,
		)
		Expect(last[1]).To(Equal(newHash))
		Expect(seen).ToNot(BeEmpty())
		// The flaky spec reads the program once the config hash first changes.
		Expect(seen[0][1]).To(Equal(newHash))
	},
		Entry("when the held resync goes on before the edit's resync fires", true),
		Entry("when the fire of the edit's resync cancels the held resync", false),
	)
})
