// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the names in a calculation with time.of", func() {
	// free renames the channel named time, if any, since a folder cannot share its
	// name.
	free := func(ctx SpecContext) {
		GinkgoHelper()
		var found []channel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames("time")).
			Entries(&found).
			Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			for _, ch := range found {
				if err := channelSvc.NewWriter(tx).
					Rename(ctx, ch.Key(), UniqueChannelName(), false); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	}
	BeforeEach(free)

	// create creates a stored channel in the folder, or in none for an empty folder.
	create := func(ctx SpecContext, folder, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, DataType: telem.Float32T}
		if folder != "" {
			g := MustSucceed(groups.CreateOrRetrieve(ctx, folder, resource.TypeChannel))
			ch.Group = &g.Key
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groups.NewWriter(tx).Rename(ctx, g.Key, UniqueChannelName())
				})).To(Succeed())
			})
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// createTime creates a channel named time, which another spec does not find.
	createTime := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: "time", DataType: telem.Float32T, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		DeferCleanup(free)
		return ch
	}
	compile := func(ctx SpecContext, name, expression string) compiler.Module {
		GinkgoHelper()
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       name,
			Expression: expression,
		}))
		return MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        out,
			Calculation:    MustSucceed(creator.CalculationOf(ctx, out.Key())),
		}))
	}
	count := func(mod compiler.Module, typ string) int {
		return lo.CountBy(mod.Nodes, func(n ir.Node) bool { return n.Type == typ })
	}

	// Each expression names the channel once or more, as %[1]s. want is the body, with
	// the key of the channel as %[1]d.
	DescribeTable("Should give the stamps to each call, and the samples to each read",
		func(ctx SpecContext, name, expression string, reads int, want string) {
			ch := create(ctx, "", name)
			mod := compile(ctx, name+" out", fmt.Sprintf(expression, name))
			Expect(count(mod, "time.of")).To(Equal(1))
			Expect(count(mod, "on")).To(Equal(reads))
			body := MustBeOk(mod.Functions.Find("calculation")).Body.Raw
			Expect(body).To(ContainSubstring(fmt.Sprintf(want, ch.Key())))
		},
		Entry("beside a local of the same name", "tnc_a",
			"%[1]s := 2.0\nif %[1]s > 1.0 {\n\treturn time.of('%[1]s')\n}\n"+
				"return time.of('%[1]s')",
			0, "return time_of_%[1]d"),
		Entry("into a local of the same name", "tnc_b",
			"%[1]s := time.of('%[1]s')\nreturn %[1]s",
			0, ":= time_of_%[1]d"),
		Entry("beside a local of the same name that takes a sample", "tnc_c",
			"%[1]s := '%[1]s' * 2.0\nif %[1]s > 1.0 {\n\treturn time.of('%[1]s')\n}\n"+
				"return time.of('%[1]s')",
			1, "return time_of_%[1]d"),
		Entry("in quotes and bare", "tnc_d",
			"t := time.of(%[1]s)\nt = time.of('%[1]s')\nreturn t",
			0, "t = time_of_%[1]d"),
		Entry("two times in one format string", "tnc_e",
			`return f"{time.of('%[1]s')} {%[1]s} {time.of(%[1]s)}"`,
			1, "} {time_of_%[1]d}"),
		Entry("in a format string beside a local of the same name", "tnc_f",
			"%[1]s := 2.0\nreturn f\"{%[1]s} {time.of('%[1]s')}\"",
			0, "{time_of_%[1]d}"),
		Entry("after text outside the ASCII range", "tnc_g",
			`return f"°µ→ {time.of('%[1]s')}"`,
			0, "°µ→ {time_of_%[1]d}"),
		Entry("with spaces and a newline inside the call", "tnc_h",
			"return time . of( '%[1]s'\n)",
			0, "return time_of_%[1]d"),
		Entry("beside the text of a call in a comment and in a string", "tnc_i",
			"x := \"time.of(%[1]s)\" // time.of(%[1]s)\nif len(x) > 1 {\n"+
				"\treturn str(time.of(%[1]s))\n}\nreturn x",
			0, "str(time_of_%[1]d)"),
	)

	It("Should give the stamps of a channel named time", func(ctx SpecContext) {
		ch := createTime(ctx)
		mod := compile(ctx, "tnc_time_out", "return time.of(time)")
		Expect(count(mod, "time.of")).To(Equal(1))
		Expect(mod.Dependencies.Reads.Contains(ch.Key())).To(BeTrue())
	})

	It("Should give the stamps of another channel beside a channel named time", func(
		ctx SpecContext,
	) {
		clock := createTime(ctx)
		ch := create(ctx, "", "tnc_other")
		mod := compile(
			ctx,
			"tnc_other_out",
			"if time > 1.0 {\n\treturn time.of(tnc_other)\n}\nreturn time.of(tnc_other)",
		)
		Expect(mod.Dependencies.Reads.Contains(ch.Key())).To(BeTrue())
		Expect(mod.Dependencies.Reads.Contains(clock.Key())).To(BeTrue())
	})

	// A stored calculation of a stable release can hold each of these.
	DescribeTable(
		"Should compile an expression that uses the word time and no call",
		func(ctx SpecContext, name, folder, expression string) {
			ch := create(ctx, folder, name)
			mod := compile(ctx, name+" out", expression)
			Expect(count(mod, "time.of")).To(BeZero())
			Expect(mod.Dependencies.Reads.Contains(ch.Key())).To(BeTrue())
		},
		Entry("for a local", "tnc_j", "", "time := tnc_j * 2.0\nreturn time"),
		Entry("for a local that changes", "tnc_k", "",
			"time $= f32(0.0)\ntime = time + tnc_k\nreturn time"),
		Entry(
			"for the folder of a channel",
			"tnc_l",
			"time",
			"return time.tnc_l * 2.0",
		),
		Entry("for the folder of a channel in quotes", "tnc_m", "time",
			"return 'time.tnc_m' * 2.0"),
		Entry("for the folder of a channel named of", "of", "time",
			"return 'time.of' * 2.0"),
	)
})
