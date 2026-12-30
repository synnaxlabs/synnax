// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Rate cast upgrade", func() {
	const (
		raw       = "func f() f64 {\n    return f64(i64 ms(10hz))\n}"
		rewritten = "func f() f64 {\n    return f64(i64 ms(i64(10hz)))\n}"
		message   = "Kept the number of a rate in a cast to a time span"
		rest      = "The cast kept the number of the rate, so 10hz became 10 ms, not " +
			"100 ms. The upgrade wrote i64 ms(i64(10hz)), which gives the same value. " +
			"For the period of a rate x, use time.interval(x)."
	)

	It("Should rewrite Arcs, graphs, and calculations, warn, and compile them", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"sensor", "scaled"},
			func(cs []channelv1.Channel) {
				cs[1].Expression = "return sensor * f32(i64 ms(10hz))"
			},
		)
		arcs := storeArcs(ctx, n, []string{raw}, []string{"{ x := i64 ms(10hz) }"})
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(rewritten))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ x := i64 ms(i64(10hz)) }"))
		Expect(expressionOf(ctx, n, stored[1].Key())).
			To(Equal("return sensor * f32(i64 ms(i64(10hz)))"))
		Expect(statusDescriptions(ctx, n, message)).To(ConsistOf(
			`The text of Arc "text" holds i64 ms(10hz) at line 2, column 16. `+rest,
			`The text of function "f" of Arc "graph" holds i64 ms(10hz) at line 1, `+
				`column 8. `+rest,
			`The text of calculated channel "scaled" holds i64 ms(10hz) at line 1, `+
				`column 21. `+rest,
		))
		Expect(channelv1.StagedTextSites(n.DB)).To(BeEmpty())
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should rewrite an imported file and warn", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		l := MustOpenContext(layer.Open(ctx, n))
		env := imex.Envelope{Version: 4, Type: "arc", Name: "cast"}
		Expect(env.Encode(map[string]any{
			"source": map[string]any{"mode": "text", "text": text.Text{Raw: raw}},
		})).To(Succeed())
		var id resource.ID
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = l.ImEx.Import(ctx, tx, WireRoundTrip(env), imex.ImportOptions{
				Parent: resource.ID{Type: resource.TypeProject, Key: "parent"},
				Allows: func(access.Action, resource.ID) bool { return true },
			})
			return err
		})).To(Succeed())
		key := MustSucceed(uuid.Parse(id.Key))
		Expect(sourceOf(ctx, n, key)).To(Equal(rewritten))
		Expect(statusDescriptions(ctx, n, message)).To(ConsistOf(
			`The text of Arc "cast" holds i64 ms(10hz) at line 2, column 16. ` + rest,
		))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})
})
