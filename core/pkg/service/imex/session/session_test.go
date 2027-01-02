// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"encoding/json/v2"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func readAll(resource.ID) bool { return true }

var _ = Describe("Session", func() {
	var (
		l    *service.Layer
		db   *gorp.DB
		proj project.Project
		ch   channel.Channel
		lg   log.Log
		// readNoChannel lets the subject retrieve every record but ch.
		readNoChannel func(resource.ID) bool
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		l = MustOpenContext(layer.Open(ctx, node))
		ch = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		proj = project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			if err := l.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			lg = defaults.Fill(log.Log{Name: "Pressures", Project: &proj.Key})
			lg.Channels = []log.ChannelEntry{defaults.Fill(log.ChannelEntry{
				Channel:  ch.Key(),
				Notation: notation.NotationStandard,
			})}
			return l.Log.NewWriter(tx).Create(ctx, &lg)
		})).To(Succeed())
		hidden := channel.ResourceID(ch.Key())
		readNoChannel = func(id resource.ID) bool { return id != hidden }
	})

	exportLog := func(ctx SpecContext, readable func(resource.ID) bool) []byte {
		GinkgoHelper()
		exp := session.NewExport(ctx, l.ImEx, l.Channel, db, readable)
		env := MustSucceed(exp.Export(log.ResourceID(lg.Key)))
		return MustSucceed(json.Marshal(env))
	}

	Describe("Export", func() {
		It("Should write a channel link as the channel's path", func(ctx SpecContext) {
			Expect(string(exportLog(ctx, readAll))).
				To(ContainSubstring(fmt.Sprintf(`"channel":%q`, ch.Name)))
		})

		It("Should write a channel the exporter cannot retrieve as its raw key", func(
			ctx SpecContext,
		) {
			file := string(exportLog(ctx, readNoChannel))
			Expect(file).To(ContainSubstring(fmt.Sprintf(`"channel":%d`, ch.Key())))
			Expect(file).ToNot(ContainSubstring(ch.Name))
		})

		It(
			"Should write the links when it exports, not when the file is marshaled",
			func(
				ctx SpecContext,
			) {
				exp := session.NewExport(ctx, l.ImEx, l.Channel, db, readAll)
				env := MustSucceed(exp.Export(log.ResourceID(lg.Key)))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return l.Channel.NewWriter(tx).
						Rename(ctx, ch.Key(), "renamed", false)
				})).To(Succeed())
				Expect(string(MustSucceed(json.Marshal(env)))).
					To(ContainSubstring(fmt.Sprintf(`"channel":%q`, ch.Name)))
			},
		)
	})

	Describe("ProjectOf", func() {
		stand := uuid.MustParse("5f0c3f5e-6a8b-4d5c-9a55-0c5c0d7f1e11")

		DescribeTable("Should return the project that the importer puts the record in",
			func(typ resource.Type, parent resource.ID, want uuid.UUID) {
				Expect(session.ProjectOf(
					l.ImEx,
					imex.Envelope{Type: string(typ)},
					imex.ImportOptions{Parent: parent},
				)).To(Equal(want))
			},
			Entry(
				"a log under a project",
				resource.TypeLog,
				project.ResourceID(stand),
				stand,
			),
			Entry(
				"an Arc, which is global under any parent",
				resource.TypeArc,
				project.ResourceID(stand),
				uuid.Nil(),
			),
			Entry("a log with no parent", resource.TypeLog, resource.ID{}, uuid.Nil()),
		)

		DescribeTable("Should return the project of the folder for a file of a tree",
			func(typ resource.Type, parent resource.ID, want uuid.UUID) {
				Expect(session.ProjectOf(
					l.ImEx,
					imex.Envelope{Type: string(typ)},
					imex.ImportOptions{Parent: parent, Tree: true},
				)).To(Equal(want))
			},
			Entry(
				"a calculation, which has no project of its own",
				resource.TypeCalculation,
				project.ResourceID(stand),
				stand,
			),
			Entry(
				"a channel", resource.TypeChannel, project.ResourceID(stand), stand,
			),
			Entry(
				"a global calculation",
				resource.TypeCalculation,
				resource.ID{},
				uuid.Nil(),
			),
		)

		It("Should fail for a file that no importer claims", func() {
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(`{"pressure": 1}`), &env)).To(Succeed())
			Expect(session.ProjectOf(l.ImEx, env, imex.ImportOptions{})).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Import", func() {
		It("Should link the channel of the project that it imports into", func(
			ctx SpecContext,
		) {
			// createStand creates a project that holds the channel pressure.pt_01.
			createStand := func(name string) (project.Key, channel.Key) {
				GinkgoHelper()
				p := project.Project{Name: name}
				pt := channel.Channel{
					Name: "pt_01", DataType: telem.Float32T, Virtual: true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := l.Project.NewWriter(tx).Create(ctx, &p); err != nil {
						return err
					}
					pressure := group.Group{
						Name:   "pressure",
						Scope:  resource.TypeChannel,
						Parent: new(p.ResourceID()),
					}
					if err := l.Group.NewWriter(tx).Create(ctx, &pressure); err != nil {
						return err
					}
					pt.Group = &pressure.Key
					return l.Channel.NewWriter(tx).Create(ctx, &pt)
				})).To(Succeed())
				return p.Key, pt.Key()
			}
			stand3, in3 := createStand("stand_3")
			stand4, in4 := createStand("stand_4")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				lg = defaults.Fill(log.Log{
					Name:     "Manifold",
					Project:  &stand3,
					Channels: []log.ChannelEntry{{Channel: in3}},
				})
				return l.Log.NewWriter(tx).Create(ctx, &lg)
			})).To(Succeed())
			file := string(exportLog(ctx, readAll))
			Expect(file).To(ContainSubstring(`"channel":"pressure.pt_01"`))
			for p, want := range map[project.Key]channel.Key{stand3: in3, stand4: in4} {
				var plan impact.Plan
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					plan, err = session.ApplyImport(
						ctx,
						l.ImEx,
						l.Channel,
						l.Resource,
						l.Status,
						alamos.Instrumentation{},
						tx,
						session.File{Text: file, Options: imex.ImportOptions{
							Filename:      "Manifold.json",
							Parent:        project.ResourceID(p),
							RenameIfTaken: true,
							Retrievable:   readAll,
						}},
						impact.ApplyOptions{},
					)
					return err
				})).To(Succeed())
				var imported log.Log
				Expect(l.Log.NewRetrieve().
					Where(log.MatchKeys(uuid.MustParse(plan.Records[0].Key))).
					Entry(&imported).
					Exec(ctx, db)).To(Succeed())
				Expect(imported.Channels).
					To(ConsistOf(HaveField("Channel", Equal(want))))
			}
		})

		decode := func(
			ctx SpecContext,
			readable func(resource.ID) bool,
		) (*session.Import, imex.Write) {
			GinkgoHelper()
			var env imex.Envelope
			Expect(json.Unmarshal(exportLog(ctx, readAll), &env)).To(Succeed())
			imp := session.NewImport(ctx, l.ImEx, l.Channel, db, uuid.Nil(), readable)
			return imp, MustSucceed(imp.Decode(env, "Pressures.json"))
		}

		It("Should resolve a channel path to the channel's key", func(ctx SpecContext) {
			imp, write := decode(ctx, readAll)
			Expect(imp.Err()).To(Succeed())
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = write(ctx, tx, imex.ImportOptions{
					Parent:        project.ResourceID(proj.Key),
					RenameIfTaken: true,
				})
				return err
			})).To(Succeed())
			var imported log.Log
			Expect(l.Log.NewRetrieve().
				Where(log.MatchKeys(uuid.MustParse(id.Key))).
				Entry(&imported).
				Exec(ctx, db)).To(Succeed())
			Expect(imported.Channels).To(HaveLen(1))
			Expect(imported.Channels[0].Channel).To(Equal(ch.Key()))
		})

		It("Should report a path to a channel the importer cannot retrieve", func(
			ctx SpecContext,
		) {
			imp, _ := decode(ctx, readNoChannel)
			Expect(imp.Err()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("no channel is at %q", ch.Name)),
			))
		})
	})
})
