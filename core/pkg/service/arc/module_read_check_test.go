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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	arclang "github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

type moduleReadMarker struct{}

var _ = Describe("Check: a module read during a compile", func() {
	It("Should compile an importer again when the module it imports changes "+
		"during the compile", func(ctx SpecContext) {
		textSource := func(raw string) arc.Source {
			return arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}}
		}
		create := func(a *arc.Arc) arc.Key {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, a)
			})).To(Succeed())
			key := a.Base().Key
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			})
			return key
		}
		module := create(new(newArc(
			arc.TypeModule,
			arc.Base{Name: "mrc_m", Source: textSource("")},
		)))
		importer := create(new(newArc(arc.TypeAutomation, arc.Base{
			Name:   "mrc_importer",
			Source: textSource("import mrc_m\n\nfunc g() i64 { return mrc_m.f() }"),
		})))
		var compiles atomic.Int32
		racing := MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
			DB:               db,
			Table:            arcTable,
			Channel:          channelSvc,
			Group:            groupSvc,
			Task:             taskSvc,
			MatchTasks:       arcTaskSvc.MatchArcs,
			Status:           statusSvc,
			ImEx:             imex.NewService(),
			Calculation:      calculationSvc,
			TaskSyncDebounce: 5 * telem.Millisecond,
			Compile: func(
				cctx context.Context,
				a arc.AutomationArc,
				root *symbol.Symbol,
				opts ...arclang.Option,
			) (arclang.Program, error) {
				var (
					prog arclang.Program
					err  error
				)
				switch src := a.Source.Variant.(type) {
				case arc.TextSource:
					prog, err = arclang.CompileText(
						cctx,
						src.Text.Materialize(),
						root,
						opts...,
					)
				case arc.GraphSource:
					prog, err = arclang.CompileGraph(cctx, src.Graph, root, opts...)
				}
				if cctx.Value(moduleReadMarker{}) == nil || a.Key != importer ||
					compiles.Add(1) > 1 {
					return prog, err
				}
				inserts := crdt.New(2).Insert(0, "export func f() i64 { return 1 }")
				acts := make([]arc.Action, len(inserts))
				for i, in := range inserts {
					acts[i] = arc.NewInsertCharAction(arc.InsertCharPayload{
						ID:     in.ID,
						Origin: in.Origin,
						Side:   in.Side,
						Char:   in.Char,
					})
				}
				Expect(dispatch(cctx, module, "mrc", acts)).To(Succeed())
				return prog, err
			},
		}))
		StartRun(racing.Run)
		MustSucceed(racing.CompileProgram(
			context.WithValue(ctx, moduleReadMarker{}, true),
			importer,
		))
		Expect(compiles.Load()).To(BeEquivalentTo(2))
	})
})
