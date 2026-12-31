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
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/x/crdt"
	. "github.com/synnaxlabs/x/testutil"
)

type moduleReadMarker struct{}

var _ = Describe("Check: a module read during a compile", func() {
	It("Should compile an importer again when the module it imports changes "+
		"during the compile", func(ctx SpecContext) {
		textSource := func(raw string) arc.Source {
			return arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}}
		}
		module := createDeleted(ctx, newArc(
			arc.TypeModule,
			arc.Base{Name: "mrc_m", Source: textSource("")},
		)).Base().Key
		importer := createDeleted(ctx, newArc(arc.TypeAutomation, arc.Base{
			Name:   "mrc_importer",
			Source: textSource("import mrc_m\n\nfunc g() i64 { return mrc_m.f() }"),
		})).Base().Key
		var compiles atomic.Int32
		racing := openService(
			ctx,
			compileThen(func(cctx context.Context, a arc.AutomationArc) {
				if cctx.Value(moduleReadMarker{}) == nil || a.Key != importer ||
					compiles.Add(1) > 1 {
					return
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
			}),
		)
		MustSucceed(racing.CompileProgram(
			context.WithValue(ctx, moduleReadMarker{}, true),
			importer,
		))
		Expect(compiles.Load()).To(BeEquivalentTo(2))
	})
})
