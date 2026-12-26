// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: Arc paths in the Core resolver",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			db     *gorp.DB
			svc    *channel.Service
			groups *group.Service
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			var cfg channel.ServiceConfig
			cfg, groups = serviceConfig(ctx, node, node.DB)
			svc = MustOpen(channel.OpenService(ctx, cfg))
		})
		folder := func(ctx SpecContext, name string) group.Group {
			GinkgoHelper()
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		create := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    g,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		analyze := func(ctx SpecContext, expression string) error {
			GinkgoHelper()
			_, err := compiler.NewAnalyzer(resolver.ByReader(svc, db), db).
				AnalyzeExpression(
					ctx,
					channel.Channel{Name: UniqueChannelName(), Virtual: true},
					expression,
					false,
				)
			return err
		}
		inNamedFolder := func(ctx SpecContext, folderName string) (
			channel.Channel,
			string,
		) {
			GinkgoHelper()
			g := folder(ctx, folderName)
			ch := create(ctx, UniqueChannelName(), &g.Key)
			path := folderName + "." + ch.Name
			Eventually(func(g Gomega) {
				g.Expect(resolver.New(svc, db, nil).Search(ctx, ch.Name)).
					To(ContainElement(HaveField("Name", path)))
			}).Should(Succeed())
			return ch, path
		}

		DescribeTable(
			"Should name no path that the expression does not spell for a missing name",
			func(ctx SpecContext, folderName string) {
				near, path := inNamedFolder(ctx, folderName)
				Expect(analyze(ctx, "return "+near.Name+"x * 2")).
					To(MatchError(SatisfyAll(
						ContainSubstring("undefined symbol: "+near.Name+"x"),
						Not(ContainSubstring(path)),
						Not(ContainSubstring("quote")),
					)))
			},
			Entry("a folder with a space", "Stand A"),
			Entry("a folder with a leading digit", "1st_stand"),
			Entry("a folder named a keyword", "if"),
			Entry("a folder named authority", "authority"),
			Entry("a folder with a letter outside ASCII", "café"),
			Entry("a folder with a dash while dashed names are off", "stand-b"),
		)

		DescribeTable(
			"Should offer the quoted form of a path that needs quotes",
			func(ctx SpecContext, folderName string) {
				_, path := inNamedFolder(ctx, folderName)
				Expect(analyze(ctx, "return "+path+" * 2")).To(MatchError(SatisfyAll(
					ContainSubstring("to name a channel, write '%s'", path),
					Not(ContainSubstring("did you mean: '")),
				)))
				Expect(analyze(ctx, "return '"+path+"' * 2")).To(Succeed())
			},
			Entry("a folder with a space", "Stand B"),
			Entry("a folder with a leading digit", "2nd_stand"),
			Entry("a folder named a keyword", "return"),
			Entry("a folder with a dash while dashed names are off", "stand-c"),
		)

		It("Should give the general hint, with no quoted form, for a path that "+
			"differs only in case from a path that needs quotes",
			func(ctx SpecContext) {
				ch, _ := inNamedFolder(ctx, "Stand Q")
				Expect(analyze(ctx, "return stand q."+ch.Name+" * 2")).
					To(MatchError(SatisfyAll(
						ContainSubstring(
							`no channel has the name "q.%s". open it in the editor `+
								"to see similar names",
							ch.Name,
						),
						Not(ContainSubstring("to name a channel, write")),
						Not(ContainSubstring("Stand Q")),
					)))
			},
		)

		It("Should quote no folder that the expression does not spell when a path "+
			"opens the expression", func(ctx SpecContext) {
			ch, _ := inNamedFolder(ctx, "{stand_d")
			Expect(analyze(ctx, "stand_d."+ch.Name+" * 2")).To(MatchError(SatisfyAll(
				ContainSubstring("stand_d."+ch.Name),
				Not(ContainSubstring("{stand_d")),
			)))
		})

		DescribeTable(
			"Should offer the quoted form of a path that opens a later line through a "+
				"folder that starts with a digit",
			func(ctx SpecContext, folderName, separator string) {
				_, path := inNamedFolder(ctx, folderName)
				Expect(analyze(ctx, "x := 1.0"+separator+path+" * x")).
					To(MatchError(ContainSubstring(
						"to name a channel, write '%s'",
						path,
					)))
			},
			Entry("a line feed", "3rd_g", "\n"),
			Entry("a carriage return and a line feed", "3rd_h", "\r\n"),
			Entry("a carriage return alone", "3rd_i", "\r"),
		)

		DescribeTable(
			"Should offer the quoted form of a path in a placeholder of a format string",
			func(ctx SpecContext, folderName, before string) {
				_, path := inNamedFolder(ctx, folderName)
				Expect(analyze(ctx, before+`return f"{`+path+`}"`)).
					To(MatchError(ContainSubstring(
						"to name a channel, write '%s'",
						path,
					)))
			},
			Entry("on the first line", "stand-p", ""),
			Entry("on a later line", "stand-s", "x := 1.0\n"),
			Entry("after a carriage return alone", "stand-t", "x := 1.0\r"),
		)

		It("Should name no channel for a misspelled name in a child scope",
			func(ctx SpecContext) {
				near, path := inNamedFolder(ctx, "stand_e")
				Expect(analyze(
					ctx,
					"if 1 > 0 {\n\treturn "+near.Name+"x * 2\n}\nreturn 0.0",
				)).To(MatchError(SatisfyAll(
					ContainSubstring("undefined symbol: "+near.Name+"x"),
					Not(ContainSubstring(path)),
					Not(ContainSubstring("did you mean")),
				)))
			},
		)

		It("Should resolve a bare name at the top level only, and a channel of the "+
			"same name in a folder by its path", func(ctx SpecContext) {
			g := folder(ctx, "repeat_a")
			name := UniqueChannelName()
			inFolder := create(ctx, name, &g.Key)
			r := resolver.New(svc, db, nil)
			Expect(r.Resolve(ctx, name)).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(`no channel at "`+name+`"`)),
			))
			top := create(ctx, name, nil)
			Expect(r.Resolve(ctx, name)).To(HaveField("ID", int(top.Key())))
			Expect(r.Resolve(ctx, "repeat_a."+name)).
				To(HaveField("ID", int(inFolder.Key())))
		})
	},
)
