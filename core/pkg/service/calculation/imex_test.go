// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
		svc      *calculation.Service
		// stand holds folder. other is a second project.
		stand, other project.Project
		folder       group.Group
		// supply is a stored channel. Each spec has a virtual channel, command, too.
		supply channel.Channel
	)
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		channels = openChannels(ctx, node)
		svc = openCalculations(ctx, node, channels)
		projects := createProjects(ctx, node.DB, "stand_3", "stand_4")
		stand, other = projects[0], projects[1]
		folder = createFolder(ctx, node.DB, stand, "pressure")
		supply = createChannel(ctx, channel.Channel{
			Name: "supply", DataType: telem.Float32T,
		})
		createChannel(ctx, channel.Channel{
			Name: "command", DataType: telem.Float32T, Virtual: true,
		})
	})
	output := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch.DataType, ch.Virtual = telem.Float32T, true
		return createChannel(ctx, ch)
	}
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}
	readAll := func(resource.ID) bool { return true }
	importOne := func(
		ctx SpecContext,
		env imex.Envelope,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		opts.Tree = true
		write, err := svc.Decode(ctx, env)
		if err != nil {
			return resource.ID{}, err
		}
		var id resource.ID
		err = node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			id, err = write(ctx, tx, opts)
			return err
		})
		return id, err
	}
	retrieve := func(ctx SpecContext, id resource.ID) calculation.Calculation {
		GinkgoHelper()
		var c calculation.Calculation
		Expect(svc.NewRetrieve().
			Where(calculation.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&c).
			Exec(ctx, node.DB)).To(Succeed())
		return c
	}
	pathOf := func(err error) []string {
		pathErr, _ := errors.AsType[validate.PathError](err)
		return pathErr.Path
	}
	refused := func(path ...string) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			WithTransform(pathOf, Equal(path)),
		)
	}
	const double = `{
		"version": 0,
		"type": "calculation",
		"name": "double",
		"data_type": "float32",
		"expression": "return supply * 2",
		"operations": []
	}`

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeCalculation))
		Expect(svc.Match(map[string]any{"expression": "return 1"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeCalculation),
			HaveField("Version", versions.Latest),
			HaveField("List", ""),
		))
	})

	Describe("Export", func() {
		It("Should write the name and the data type of the output, and no key, "+
			"output, or reads", func(ctx SpecContext) {
			output(ctx, channel.Channel{Name: "double"})
			id := MustSucceed(importOne(ctx, read(double), imex.ImportOptions{}))
			Expect(json.Marshal(MustSucceed(svc.Export(ctx, node.DB, id)))).
				To(MatchJSON(strings.TrimSuffix(double, "}") +
					`, "units": [{"channel": ` + supply.Key().String() + `, "unit": ""}]}`))
		})

		It("Should fail for a calculation that does not exist", func(ctx SpecContext) {
			Expect(svc.Export(
				ctx, node.DB, calculation.ResourceID(uuid.New()),
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should refuse an ID that is not of a calculation key", func(
			ctx SpecContext,
		) {
			Expect(svc.Export(ctx, node.DB, resource.ID{
				Type: resource.TypeCalculation, Key: "double",
			})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Lift", func() {
		It("Should return what an export of the calculation has", func(
			ctx SpecContext,
		) {
			Expect(json.Marshal(MustSucceed(svc.Lift(ctx, read(double))))).
				To(MatchJSON(double))
		})

		It("Should refuse a file with no expression", func(ctx SpecContext) {
			Expect(svc.Lift(ctx, read(`{
				"version": 0,
				"type": "calculation",
				"name": "double",
				"data_type": "float32"
			}`))).Error().To(refused("expression"))
		})
	})

	Describe("Create", func() {
		DescribeTable("Should put the calculation on the channel of its folder",
			func(ctx SpecContext, place func() (channel.Channel, imex.ImportOptions)) {
				output(ctx, channel.Channel{Name: "double", Project: &stand.Key})
				output(ctx, channel.Channel{Name: "double", Project: &other.Key})
				output(ctx, channel.Channel{Name: "double", Group: &folder.Key})
				at, opts := place()
				c := retrieve(ctx, MustSucceed(importOne(ctx, read(double), opts)))
				var got channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(c.Output)).
					Entry(&got).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(got.Group).To(Equal(at.Group))
				Expect(got.Project).To(Equal(at.Project))
			},
			Entry("at the top of a project", func() (
				channel.Channel, imex.ImportOptions,
			) {
				return channel.Channel{Project: &stand.Key},
					imex.ImportOptions{Parent: stand.ResourceID()}
			}),
			Entry("at the top of another project", func() (
				channel.Channel, imex.ImportOptions,
			) {
				return channel.Channel{Project: &other.Key},
					imex.ImportOptions{Parent: other.ResourceID()}
			}),
			Entry("in a folder", func() (channel.Channel, imex.ImportOptions) {
				return channel.Channel{Project: &stand.Key, Group: &folder.Key},
					imex.ImportOptions{
						Parent: stand.ResourceID(), Group: &folder.Key,
					}
			}),
		)

		It("Should put the calculation of no project on the global channel", func(
			ctx SpecContext,
		) {
			out := output(ctx, channel.Channel{Name: "double"})
			id := MustSucceed(importOne(ctx, read(double), imex.ImportOptions{}))
			Expect(retrieve(ctx, id).Output).To(Equal(out.Key()))
		})

		It("Should import an export on a channel of another project", func(
			ctx SpecContext,
		) {
			output(ctx, channel.Channel{Name: "double", Project: &stand.Key})
			first := MustSucceed(importOne(ctx, read(double), imex.ImportOptions{
				Parent: stand.ResourceID(),
			}))
			env := WireRoundTrip(MustSucceed(svc.Export(ctx, node.DB, first)))
			out := output(ctx, channel.Channel{Name: "double", Project: &other.Key})
			id := MustSucceed(importOne(ctx, env, imex.ImportOptions{
				Parent: other.ResourceID(),
			}))
			Expect(id).ToNot(Equal(first))
			got := retrieve(ctx, id)
			Expect(got.Output).To(Equal(out.Key()))
			Expect(got.Expression).To(Equal("return supply * 2"))
			Expect(got.Reads).To(Equal([]channel.Key{supply.Key()}))
		})

		It("Should fail when the folder has no channel of the name", func(
			ctx SpecContext,
		) {
			Expect(importOne(ctx, read(double), imex.ImportOptions{})).Error().
				To(refused("name"))
		})

		It("Should refuse a file outside a tree", func(ctx SpecContext) {
			output(ctx, channel.Channel{Name: "double"})
			write := MustSucceed(svc.Decode(ctx, read(double)))
			tx := DeferClose(node.DB.OpenTx())
			Expect(write(ctx, tx, imex.ImportOptions{})).Error().To(refused("type"))
		})

		It("Should refuse a parent that is not a project", func(ctx SpecContext) {
			output(ctx, channel.Channel{Name: "double"})
			Expect(importOne(ctx, read(double), imex.ImportOptions{
				Parent: resource.ID{Type: resource.TypeRack, Key: "1"},
			})).Error().To(refused("parent"))
		})

		It("Should name no output field when the channel stores its samples", func(
			ctx SpecContext,
		) {
			createChannel(ctx, channel.Channel{
				Name: "double", DataType: telem.Float32T,
			})
			Expect(importOne(ctx, read(double), imex.ImportOptions{})).Error().
				To(SatisfyAll(
					refused(),
					MatchError(ContainSubstring("double stores its samples")),
				))
		})

		It("Should refuse a data type that the expression does not give", func(
			ctx SpecContext,
		) {
			output(ctx, channel.Channel{Name: "double"})
			Expect(importOne(ctx, read(`{
				"version": 0,
				"type": "calculation",
				"name": "double",
				"data_type": "float64",
				"expression": "return supply * 2"
			}`), imex.ImportOptions{})).Error().To(SatisfyAll(
				refused("data_type"),
				MatchError(ContainSubstring("gives float32")),
				MatchError(ContainSubstring("says float64")),
			))
		})

		It("Should refuse an expression that does not compile", func(ctx SpecContext) {
			output(ctx, channel.Channel{Name: "double"})
			Expect(importOne(ctx, read(`{
				"version": 0,
				"type": "calculation",
				"name": "double",
				"data_type": "float32",
				"expression": "return missing * 2"
			}`), imex.ImportOptions{Retrievable: readAll})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("missing")),
				WithTransform(pathOf, Equal([]string{"expression"})),
			))
		})

		DescribeTable("Should suggest only a channel that the importer can retrieve",
			func(ctx SpecContext, allowed func(resource.ID) bool, hint OmegaMatcher) {
				output(ctx, channel.Channel{Name: "double"})
				Expect(importOne(ctx, read(`{
					"version": 0,
					"type": "calculation",
					"name": "double",
					"data_type": "float32",
					"expression": "return supple * 2"
				}`), imex.ImportOptions{Retrievable: allowed})).Error().
					To(MatchError(hint))
			},
			Entry("every channel", readAll, ContainSubstring("supply")),
			Entry("no channel", func(resource.ID) bool { return false },
				Not(ContainSubstring("supply"))),
			Entry("no rule", nil, Not(ContainSubstring("supply"))),
		)

		DescribeTable("Should refuse a file",
			func(ctx SpecContext, text, path string) {
				Expect(importOne(ctx, read(text), imex.ImportOptions{})).Error().
					To(refused(path))
			},
			Entry("with no data type", `{
				"version": 0, "type": "calculation", "name": "double",
				"expression": "return 1"
			}`, "data_type"),
			Entry("with no expression", `{
				"version": 0, "type": "calculation", "name": "double",
				"data_type": "float32"
			}`, "expression"),
		)
	})

	Describe("ImportOrder", func() {
		// order creates the output of each calculation of calcs, a name and an
		// expression, and returns the names in the order of their writes.
		order := func(ctx SpecContext, calcs ...[2]string) []string {
			GinkgoHelper()
			files := make([]calculation.ImportFile, len(calcs))
			for i, c := range calcs {
				output(ctx, channel.Channel{Name: c[0], Group: &folder.Key})
				files[i] = calculation.ImportFile{
					Envelope: read(fmt.Sprintf(
						`{"version":0,"type":"calculation","name":%q,`+
							`"data_type":"float32","expression":%q}`, c[0], c[1],
					)),
					Options: imex.ImportOptions{Tree: true, Group: &folder.Key},
				}
			}
			at := MustSucceed(svc.ImportOrder(ctx, node.DB, files))
			return lo.Map(at, func(i, _ int) string { return calcs[i][0] })
		}

		It("Should put each calculation after those that it reads", func(
			ctx SpecContext,
		) {
			Expect(order(
				ctx,
				[2]string{"a", "return pressure.b + pressure.c"},
				[2]string{"b", "return pressure.c * 2"},
				[2]string{"c", "return supply * 2"},
				[2]string{"d", "return supply * 3"},
			)).To(Equal([]string{"c", "b", "a", "d"}))
		})

		It("Should put a calculation after the one that resets it", func(
			ctx SpecContext,
		) {
			output(ctx, channel.Channel{Name: "a", Group: &folder.Key})
			reset := output(ctx, channel.Channel{Name: "b", Group: &folder.Key})
			opts := imex.ImportOptions{Tree: true, Group: &folder.Key}
			Expect(svc.ImportOrder(ctx, node.DB, []calculation.ImportFile{
				{Options: opts, Envelope: read(fmt.Sprintf(
					`{"version":0,"type":"calculation","name":"a",`+
						`"data_type":"float32","expression":"return supply",`+
						`"operations":[{"type":"max","reset":%d}]}`, reset.Key(),
				))},
				{Options: opts, Envelope: read(
					`{"version":0,"type":"calculation","name":"b",` +
						`"data_type":"float32","expression":"return supply"}`,
				)},
			})).To(Equal([]int{1, 0}))
		})

		It("Should return each calculation that cannot be written", func(
			ctx SpecContext,
		) {
			Expect(order(
				ctx,
				[2]string{"a", "return pressure.b"},
				[2]string{"b", "return pressure.a"},
				[2]string{"c", "return ("},
				[2]string{"d", "return pressure.none"},
			)).To(ConsistOf("a", "b", "c", "d"))
			Expect(svc.ImportOrder(ctx, node.DB, []calculation.ImportFile{
				{Envelope: read(double), Options: imex.ImportOptions{Tree: true}},
				{Envelope: read(
					`{"version":0,"type":"calculation","name":"double"}`,
				)},
				{Envelope: read(
					`{"version":0,"type":"calculation","name":"double","expression":5}`,
				)},
			})).To(ConsistOf(0, 1, 2))
		})
	})

	Describe("Update", func() {
		var id resource.ID
		BeforeEach(func(ctx SpecContext) {
			output(ctx, channel.Channel{Name: "double", Project: &stand.Key})
			id = MustSucceed(importOne(ctx, read(double), imex.ImportOptions{
				Parent: stand.ResourceID(),
			}))
		})
		update := func(ctx SpecContext, env imex.Envelope) (resource.ID, error) {
			return importOne(ctx, env, imex.ImportOptions{
				Record: &id, Parent: stand.ResourceID(),
			})
		}
		// both is a file of a calculation that reads supply and command.
		both := func(primary channel.Channel, expression string) imex.Envelope {
			GinkgoHelper()
			return read(`{
				"version": 0,
				"type": "calculation",
				"name": "double",
				"data_type": "float32",
				"expression": "` + expression + `",
				"primary": ` + primary.Key().String() + `
			}`)
		}

		It("Should write the changed fields and keep the key", func(ctx SpecContext) {
			Expect(update(ctx, read(`{
				"version": 0,
				"type": "calculation",
				"name": "double",
				"data_type": "float64",
				"expression": "return supply * 3",
				"operations": [{"type": "derivative"}]
			}`))).To(Equal(id))
			got := retrieve(ctx, id)
			Expect(got.Expression).To(Equal("return supply * 3"))
			Expect(got.Operations).To(HaveLen(1))
		})

		Describe("Units", func() {
			var gauge channel.Channel
			BeforeEach(func(ctx SpecContext) {
				gauge = createChannel(ctx, channel.Channel{
					Name:     "gauge",
					DataType: telem.Float32T,
					Unit:     1,
					Units:    map[channel.UnitKey]string{0: "psi", 1: "bar"},
				})
			})
			// content is a file of a calculation that reads gauge. units is its list of
			// units, or "" for a file with no list.
			content := func(expression, units string) string {
				if units != "" {
					units = `, "units": ` + units
				}
				return `{
					"version": 0,
					"type": "calculation",
					"name": "double",
					"data_type": "float32",
					"expression": "return ` + expression + `",
					"operations": []` + units + `
				}`
			}
			in := func(unit string) string {
				return `[{"channel": ` + gauge.Key().
					String() +
					`, "unit": "` + unit + `"}]`
			}
			exported := func(ctx SpecContext) []byte {
				GinkgoHelper()
				return MustSucceed(json.Marshal(
					MustSucceed(svc.Export(ctx, node.DB, id)),
				))
			}

			DescribeTable("Should take the unit of the file and export it again",
				func(ctx SpecContext, unit string, expected ...channel.UnitKey) {
					text := content("gauge + 50psi", in(unit))
					MustSucceed(update(ctx, read(text)))
					units := retrieve(ctx, id).Units
					found := make([]channel.UnitKey, 0, len(units))
					for _, u := range units {
						Expect(u.Channel).To(Equal(gauge.Key()))
						found = append(found, u.Unit)
					}
					Expect(found).To(HaveExactElements(expected))
					Expect(exported(ctx)).To(MatchJSON(text))
				},
				Entry("that the channel has now", "bar"),
				Entry("that the channel had", "psi", channel.UnitKey(0)),
				Entry("that the calculation is older than", "",
					channel.UnitKey(telem.UnknownUnit)),
			)

			It("Should keep the units when the file has no list", func(
				ctx SpecContext,
			) {
				MustSucceed(update(ctx, read(content("gauge * 2", in("psi")))))
				before := retrieve(ctx, id).Units
				Expect(before).To(HaveLen(1))
				MustSucceed(update(ctx, read(content("gauge * 3", ""))))
				Expect(retrieve(ctx, id)).To(SatisfyAll(
					HaveField("Expression", "return gauge * 3"),
					HaveField("Units", before),
				))
			})

			It("Should read a channel in the unit of now when a file names none", func(
				ctx SpecContext,
			) {
				MustSucceed(update(ctx, read(content("gauge * 2", ""))))
				Expect(retrieve(ctx, id).Units).To(BeEmpty())
			})

			It("Should give a new calculation the units of its file", func(
				ctx SpecContext,
			) {
				output(ctx, channel.Channel{Name: "triple", Project: &stand.Key})
				env := read(content("gauge * 3", in("psi")))
				env.Name = "triple"
				created := MustSucceed(importOne(
					ctx, env, imex.ImportOptions{Parent: stand.ResourceID()},
				))
				Expect(retrieve(ctx, created).Units).To(Equal([]channel.UnitUse{
					{Channel: gauge.Key(), Unit: 0},
				}))
			})

			It("Should not name the unit of the output that it follows", func(
				ctx SpecContext,
			) {
				out := retrieve(ctx, id).Output
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).
						AddUnits(ctx, map[channel.Key]string{out: "psi"})
				})).To(Succeed())
				Expect(versions.DecodeUnits(read(string(exported(ctx))))).
					To(ConsistOf(channelversions.FileUnit{Channel: supply.Key()}))
			})
		})

		It("Should keep the primary that the file names", func(ctx SpecContext) {
			MustSucceed(update(ctx, both(supply, "return supply + command")))
			MustSucceed(update(ctx, both(supply, "return supply - command")))
			Expect(retrieve(ctx, id).Primary).To(HaveValue(Equal(supply.Key())))
		})

		It("Should remove a primary that the file does not name", func(
			ctx SpecContext,
		) {
			MustSucceed(update(ctx, both(supply, "return supply + command")))
			MustSucceed(update(ctx, read(double)))
			Expect(retrieve(ctx, id).Primary).To(BeNil())
		})

		It("Should refuse a primary that a new expression does not read", func(
			ctx SpecContext,
		) {
			MustSucceed(update(ctx, both(supply, "return supply + command")))
			Expect(update(ctx, both(supply, "return command * 2"))).Error().
				To(refused("primary"))
			Expect(retrieve(ctx, id).Expression).
				To(Equal("return supply + command"))
		})

		It("Should refuse a data type that the expression does not give", func(
			ctx SpecContext,
		) {
			Expect(update(ctx, read(`{
				"version": 0,
				"type": "calculation",
				"name": "double",
				"data_type": "int64",
				"expression": "return supply * 2"
			}`))).Error().To(refused("data_type"))
		})

		It("Should refuse a data type that only the output channel has", func(
			ctx SpecContext,
		) {
			out := retrieve(ctx, id).Output
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).
					ChangeDataType(ctx, out, telem.Float64T)
			})).To(Succeed())
			Expect(update(ctx, read(`{
				"version": 0,
				"type": "calculation",
				"name": "double",
				"data_type": "float64",
				"expression": "return supply * 2"
			}`))).Error().To(refused("data_type"))
		})

		It("Should refuse to move the calculation to another channel", func(
			ctx SpecContext,
		) {
			output(ctx, channel.Channel{Name: "double", Project: &other.Key})
			Expect(importOne(ctx, read(double), imex.ImportOptions{
				Record: &id, Parent: other.ResourceID(),
			})).Error().To(SatisfyAll(
				refused("name"),
				MatchError(ContainSubstring("another channel")),
			))
		})

		It("Should fail for a calculation that does not exist", func(
			ctx SpecContext,
		) {
			Expect(importOne(ctx, read(double), imex.ImportOptions{
				Record: new(calculation.ResourceID(uuid.New())),
				Parent: stand.ResourceID(),
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})
})
