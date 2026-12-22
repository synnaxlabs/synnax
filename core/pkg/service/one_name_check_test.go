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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

// v0.62 read a bare name as the channel of that name with the highest key, in a folder
// or not. An upgrade writes the path of that channel where the text can hold it.
var _ = Describe("Check: an upgraded Arc that reads one bare name in two functions",
	func() {
		const (
			writes = "{ return pt }"
			// The local west takes the first segment of the path west.pt.
			keeps = "{\n\twest := f32(2.0)\n\treturn pt + west\n}"
		)
		functionOf := func(key, body string) ir.Function {
			return ir.Function{
				Key:  key,
				Body: ir.Body{Raw: body},
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.F32()},
				},
			}
		}
		DescribeTable(
			"Should read the channel in the folder in both functions, or refuse to "+
				"compile",
			func(ctx SpecContext, source arc.Source) {
				n := testutil.NewNode(ctx)
				west := folder("west")
				stored := storeV062(
					ctx,
					n,
					[]string{"pt", "pt"},
					func(cs []channelv1.Channel) { cs[1].Group = &west.Key },
					west,
				)
				top, held := stored[0].Key(), stored[1].Key()
				Expect(held).To(BeNumerically(">", top))
				key := storeArcs(ctx, n, []string{""}, nil)[0]
				var a arc.Arc
				Expect(gorp.BindValue(gorp.NewRetrieve[arc.Key, *arc.Arc]().
					Where(gorp.MatchKeys[arc.Key, *arc.Arc](key)), &a).
					Exec(ctx, n.DB)).To(Succeed())
				b := a.Base()
				b.Source = source
				Expect(gorp.WrapWriter[arc.Key, *arc.Arc](n.DB).
					Set(ctx, &arc.Arc{Variant: arc.AutomationArc{Base: b}}),
				).To(Succeed())
				l := MustOpenContext(layer.Open(ctx, n))
				compiled, err := l.Arc.CompileProgram(ctx, key)
				if err != nil {
					Expect(err).To(MatchError(ContainSubstring(`"pt"`)))
					return
				}
				Expect(compiled.Program.Functions).ToNot(BeEmpty())
				for _, f := range compiled.Program.Functions {
					Expect(lo.Keys(f.Channels.Read)).To(
						Equal([]uint32{uint32(held)}),
						"function %s of %s",
						f.Key,
						sourceOf(ctx, n, key),
					)
				}
			},
			Entry("of a graph", arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
				Functions: ir.Functions{
					functionOf("f", writes),
					functionOf("g", keeps),
				},
			}}}),
			Entry("of a text", arc.Source{Variant: arc.TextSource{
				Text: text.Text{Doc: text.Create(
					"func f() f32 " + writes + "\nfunc g() f32 " + keeps,
				)},
			}}),
		)
	},
)
