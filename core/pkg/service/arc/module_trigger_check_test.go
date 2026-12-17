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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Module trigger", func() {
	base := func(name, raw string) arc.Base {
		return arc.Base{
			Name:   name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}
	}
	stored := func(ctx SpecContext, key arc.Key) func() []channel.Key {
		return func() []channel.Key {
			var a arc.Arc
			Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			return a.Base().Reads
		}
	}
	var editor uint32 = 900
	replace := func(ctx SpecContext, key arc.Key, raw string) {
		GinkgoHelper()
		var a arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(Succeed())
		doc := textOf(a.Base()).Doc
		editor++
		client := crdt.New(editor)
		client.Load(doc.Inserts, doc.Deletes)
		deletes := client.Delete(0, client.Len())
		inserts := client.Insert(0, raw)
		acts := make([]arc.Action, 0, len(deletes)+len(inserts))
		for _, op := range deletes {
			acts = append(
				acts,
				arc.NewDeleteCharAction(arc.DeleteCharPayload{ID: op.ID}),
			)
		}
		for _, op := range inserts {
			acts = append(acts, arc.NewInsertCharAction(arc.InsertCharPayload{
				ID: op.ID, Origin: op.Origin, Side: op.Side, Char: op.Char,
			}))
		}
		Expect(dispatch(ctx, key, "e6", acts)).To(Succeed())
	}
	// The module reads the channel of the kept name that is not in a folder, and the
	// text of the automation never writes that name.
	DescribeTable("Should build an automation whose flow calls a module that "+
		"reads a kept name",
		func(ctx SpecContext, tag, raw string) {
			name := func(s string) string { return "e6" + tag + "_" + s }
			top := newChannel(ctx, name("pt"))
			newChannel(ctx, name("out"))
			plant := MustSucceed(
				groupSvc.CreateOrRetrieve(ctx, name("plant"), resource.TypeChannel),
			)
			held := channel.Channel{
				Name:     name("pt"),
				Virtual:  true,
				DataType: telem.Float64T,
				Group:    &plant.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &held)
			})).To(Succeed())
			m := createDeleted(ctx, newArc(arc.TypeModule, base(
				name("pumps"),
				"export func f() f64 { return "+name("pt")+" }",
			)))
			Eventually(stored(ctx, m.Base().Key)).
				Should(Equal([]channel.Key{top.Key()}))
			a := createDeleted(ctx, newArc(arc.TypeAutomation, base(
				name("reader"),
				"func g() {t u8} f64 { return "+name("plant")+"."+name("pt")+" }",
			)))
			Eventually(stored(ctx, a.Base().Key)).
				Should(Equal([]channel.Key{held.Key()}))
			replace(ctx, a.Base().Key, strings.ReplaceAll(raw, "@", "e6"+tag+"_"))
			MustSucceed(svc.CompileProgram(ctx, a.Base().Key))
		},
		Entry("in a flow expression", "b", "import @pumps\n\n"+
			"@pumps.f() * 2.0 -> @out"),
		Entry("as a flow head", "c", "import @pumps\n\n"+
			"@pumps.f() -> @out"),
	)
})
