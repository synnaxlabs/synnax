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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	folderv0 "github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions/v0"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Struct name upgrade", func() {
	open := func(ctx context.Context, n testutil.Node) *service.Layer {
		GinkgoHelper()
		return MustOpenContext(layer.Open(ctx, n))
	}
	arcOf := func(ctx context.Context, n testutil.Node, key arc.Key) arc.Arc {
		GinkgoHelper()
		var a arc.Arc
		Expect(gorp.BindValue(gorp.NewRetrieve[arc.Key, *arc.Arc]().
			Where(gorp.MatchKeys[arc.Key, *arc.Arc](key)), &a).
			Exec(ctx, n.DB)).To(Succeed())
		return a
	}
	noEdit := func([]channelv1.Channel) {}

	DescribeTable("Should compile an upgraded Arc that used the name",
		func(ctx SpecContext, src, expected string) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"in", "out"}, noEdit)
			key := storeArcV062(ctx, n, src)
			l := open(ctx, n)
			Expect(sourceOf(ctx, n, key)).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, key))
		},
		Entry(
			"for a function with a space before its paren",
			"func struct () {x f32} f32 {\n    return x * 2\n}\nin -> struct() -> out",
			"func struct_1() {x f32} f32 {\n    return x * 2\n}\n"+
				"in -> struct_1() -> out",
		),
		Entry("for an input that a call names",
			"func f(struct f32) {x f32} f32 {\n    return x * struct\n}\n"+
				"in -> f(struct=2.0) -> out",
			"func f(struct_1 f32) {x f32} f32 {\n    return x * struct_1\n}\n"+
				"in -> f(struct_1=2.0) -> out"),
		Entry("for a stage",
			"stage struct {\n    1.0 -> out\n}\nin > 1 => struct",
			"struct_1 := stage {\n    1.0 -> out\n}\nin > 1 => struct_1"),
		Entry("for a variable that a comment names",
			"struct := f32(2) // struct\nin * struct -> out",
			"struct_1 := f32(2) // struct\nin * struct_1 -> out"),
	)

	It("Should put the channel in quotes, and rename a local of the name", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"struct", "out", "doubled"},
			func(cs []channelv1.Channel) {
				cs[2].Expression = "return struct * 2"
			},
		)
		key := storeArcV062(
			ctx, n,
			"func f() {struct f32} f32 {\n    return struct\n}\nstruct -> f() -> out",
		)
		l := open(ctx, n)
		Expect(namesOf(ctx, n, stored)[stored[0].Key()]).To(Equal("struct"))
		Expect(expressionOf(ctx, n, stored[2].Key())).To(Equal("return 'struct' * 2"))
		Expect(sourceOf(ctx, n, key)).To(Equal(
			"func f() {struct_1 f32} f32 {\n    return struct_1\n}\n" +
				"'struct' -> f() -> out",
		))
		program := MustSucceed(l.Arc.CompileProgram(ctx, key))
		var reads []channel.Key
		for _, node := range program.Program.Nodes {
			for k := range node.Channels.Read {
				reads = append(reads, channel.Key(k))
			}
		}
		Expect(reads).To(ConsistOf(stored[0].Key()))
	})

	It("Should warn about a use of the channel that a later variable takes", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"struct"}, noEdit)
		key := storeArcV062(
			ctx, n, "func f() {\n    x := struct + 1\n    struct := f32(5)\n}",
		)
		l := open(ctx, n)
		Expect(sourceOf(ctx, n, key)).To(Equal(
			"func f() {\n    x := struct_1 + 1\n    struct_1 := f32(5)\n}",
		))
		Expect(statusDescriptions(
			ctx, n, "Kept a channel name without quotes in text",
		)).To(ConsistOf(
			`The text of Arc "text" uses channel "struct" without quotes at line 2, ` +
				`column 10. The upgrade did not add them, because a symbol that the ` +
				`text declares later also holds that name. To use the channel, write ` +
				`'struct' there, or its path when the channel is in a folder.`,
		))
		// The program read the variable above its declaration, which Arc now refuses.
		Expect(l.Arc.CompileProgram(ctx, key)).Error().
			To(MatchError(ContainSubstring("struct_1")))
	})

	It("Should rename a local of a calculation", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"in", "doubled"},
			func(cs []channelv1.Channel) {
				cs[1].Expression = "struct := in * 2\nreturn struct"
			},
		)
		open(ctx, n)
		Expect(expressionOf(ctx, n, stored[1].Key())).
			To(Equal("struct_1 := in * 2\nreturn struct_1"))
	})

	It("Should rename a module, its folder, an export, and each use of them", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"in", "out"}, noEdit)
		automation := storeArcV062(
			ctx, n, "import struct.struct\nin -> struct.struct() -> out",
		)
		negation := storeArcV062(ctx, n, "import struct.struct\n"+
			"func f() i64 { return i64(-struct.count()) }")
		root := folderv0.Directory{Key: uuid.New(), Name: "root"}
		folder := folderv0.Directory{
			Key: uuid.New(), Name: "struct", Parent: &root.Key,
		}
		inner := folderv0.Directory{
			Key: uuid.New(), Name: "inner", Parent: &folder.Key,
		}
		lone := folderv0.Directory{
			Key: uuid.New(), Name: "struct", Parent: &inner.Key,
		}
		storeFoldersV062(ctx, n, root, folder, inner, lone)
		module := uuid.New()
		Expect(gorp.WrapWriter[arcv4.Key, *arcv4.Arc](n.DB).Set(ctx, &arcv4.Arc{
			Variant: arcv4.ModuleArc{Base: arcv4.Base{
				Key:       module,
				Name:      "struct",
				Directory: &folder.Key,
				Source: arcv4.Source{Variant: arcv4.TextSource{
					Text: text.Text{Doc: text.Create(
						"export func struct() {x f32} f32 {\n    return x * 2\n}\n" +
							"export func count() u8 { return 5 }",
					)},
				}},
			}},
		})).To(Succeed())
		l := open(ctx, n)
		Expect(arcOf(ctx, n, module).Base().Name).To(Equal("struct_1"))
		Expect(sourceOf(ctx, n, module)).
			To(Equal("export func struct_1() {x f32} f32 {\n    return x * 2\n}\n" +
				"export func count() u8 { return 5 }"))
		Expect(sourceOf(ctx, n, automation)).To(Equal(
			"import struct_1.struct_1\nin -> struct_1.struct_1() -> out",
		))
		Expect(sourceOf(ctx, n, negation)).To(Equal("import struct_1.struct_1\n" +
			"func f() i64 { return i64((0 - struct_1.count())) }"))
		MustSucceed(l.Arc.CompileProgram(ctx, negation))
		var after []arcfolder.Folder
		Expect(l.Arc.NewFolderRetrieve().Entries(&after).Exec(ctx, n.DB)).
			To(Succeed())
		names := make(map[arcfolder.Key]string)
		for _, d := range after {
			names[d.Key] = d.Name
		}
		Expect(names).To(HaveKeyWithValue(folder.Key, "struct_1"))
		Expect(names).To(HaveKeyWithValue(lone.Key, "struct"))
		MustSucceed(l.Arc.CompileProgram(ctx, automation))
	})

	It("Should keep the name of an automation", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		key := storeNamedArcV062(ctx, n, "struct", arcv4.Source{
			Variant: arcv4.TextSource{Text: text.Text{Doc: text.Create("x := 1")}},
		})
		open(ctx, n)
		Expect(arcOf(ctx, n, key).Base().Name).To(Equal("struct"))
	})

	DescribeTable("Should rename a name of a graph, which then becomes text",
		func(ctx SpecContext, f ir.Function, expected ...string) {
			n := testutil.NewNode(ctx)
			key := storeNamedArcV062(ctx, n, "drawing", arcv4.Source{
				Variant: arcv4.GraphSource{Graph: graph.Graph{
					Functions: ir.Functions{f},
				}},
			})
			open(ctx, n)
			raw := sourceOf(ctx, n, key)
			for _, part := range expected {
				Expect(raw).To(ContainSubstring(part))
			}
		},
		Entry("an input", ir.Function{
			Key:    "f",
			Body:   ir.Body{Raw: "{ x := struct }"},
			Inputs: types.Params{{Name: "struct", Type: types.F32()}},
		}, "func f(struct_1 f32)", "x := struct_1"),
		Entry("a function", ir.Function{
			Key: "struct", Body: ir.Body{Raw: "{ x := 1 }"},
		}, "func struct_1()"),
	)

	// importV062 imports a v0.62 file named name that holds raw.
	importV062 := func(
		ctx context.Context,
		n testutil.Node,
		l *service.Layer,
		fileType, name, raw string,
	) arc.Key {
		GinkgoHelper()
		env := imex.Envelope{Version: 4, Type: fileType, Name: name}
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
		return MustSucceed(uuid.Parse(id.Key))
	}

	It("Should warn about a use in an imported file that a later variable takes", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"struct"}, noEdit)
		l := open(ctx, n)
		key := importV062(
			ctx,
			n,
			l,
			"arc",
			"file",
			"func f() {\n    x := struct + 1\n    struct := f32(5)\n}",
		)
		Expect(sourceOf(ctx, n, key)).To(Equal(
			"func f() {\n    x := struct_1 + 1\n    struct_1 := f32(5)\n}",
		))
		Expect(statusDescriptions(
			ctx, n, "Kept a channel name without quotes in text",
		)).To(ConsistOf(ContainSubstring(
			`The text of Arc "file" uses channel "struct" without quotes at line 2`,
		)))
	})

	// The Core holds struct_1, so its upgrade chose struct_2.
	DescribeTable("Should upgrade the names of an imported v0.62 file as in the Core",
		func(ctx SpecContext, fileType, name, raw, expectedName, expected string) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"struct", "out"}, noEdit)
			storeArcV062(ctx, n, "struct_1 := 1")
			l := open(ctx, n)
			key := importV062(ctx, n, l, fileType, name, raw)
			Expect(sourceOf(ctx, n, key)).To(Equal(expected))
			Expect(arcOf(ctx, n, key).Base().Name).To(Equal(expectedName))
		},
		Entry("with a use of the channel", "arc", "reader",
			"struct * 2 -> out", "reader", "'struct' * 2 -> out"),
		Entry("with a member of a module", "arc", "caller",
			"import lib\nx := lib.struct()",
			"caller", "import lib\nx := lib.struct_2()"),
		Entry("of a module with the name", "arc-module", "struct",
			"export func struct() f64 {\n    return 1.0\n}",
			"struct_2", "export func struct_2() f64 {\n    return 1.0\n}"),
	)
})
