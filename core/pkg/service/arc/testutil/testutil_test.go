// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gcustom"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	. "github.com/synnaxlabs/synnax/pkg/service/arc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AwaitLists", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		StartRun(layer.Arc.Run)
	})
	// createReader creates a channel and an Arc whose text reads it.
	createReader := func(ctx SpecContext) (channel.Channel, arc.Arc) {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: "func a() f32 {\n    return " + ch.Name + "\n}",
			}}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			return layer.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		return ch, a
	}

	It("Should return once the resync stores the lists of a created Arc", func(
		ctx SpecContext,
	) {
		ch, a := createReader(ctx)
		reads := HaveField("Reads", Equal([]channel.Key{ch.Key()}))
		AwaitLists(ctx, layer.Arc, db, a.Base().Key, reads)
		var stored arc.Arc
		Expect(layer.Arc.NewRetrieve().
			Where(arc.MatchKeys(a.Base().Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Base()).To(reads)
		AwaitLists(ctx, layer.Arc, db, a.Base().Key, reads)
	})

	It("Should read the Arc again after its commits and skip the commits of other "+
		"Arcs", func(ctx SpecContext) {
		_, a := createReader(ctx)
		_, other := createReader(ctx)
		edit := func(key arc.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Arc.NewWriter(tx).EditText(
					ctx,
					key,
					[]text.Edit{{Text: "// edit\n"}},
				)
			})).To(Succeed())
		}
		calls := 0
		// The first read commits an edit of another Arc, then two edits of a before
		// the wait reads its signal, and matches nothing.
		second := gcustom.MakeMatcher(func(arc.Base) (bool, error) {
			calls++
			if calls > 1 {
				return true, nil
			}
			edit(other.Base().Key)
			edit(a.Base().Key)
			edit(a.Base().Key)
			return false, nil
		})
		AwaitLists(ctx, layer.Arc, db, a.Base().Key, second)
		Expect(calls).To(Equal(2))
	})

	It("Should fail when its context ends before a commit matches", func(
		ctx SpecContext,
	) {
		_, a := createReader(ctx)
		awaitCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		never := gcustom.MakeMatcher(func(arc.Base) (bool, error) {
			cancel()
			return false, nil
		})
		Expect(InterceptGomegaFailure(func() {
			AwaitLists(awaitCtx, layer.Arc, db, a.Base().Key, never)
		})).To(MatchError(ContainSubstring("the wait ended before a commit matched")))
	})
})
