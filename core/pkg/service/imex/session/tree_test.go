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
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	servicetext "github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Tree files", func() {
	var (
		l       *service.Layer
		db      *gorp.DB
		proj    project.Project
		feed    group.Group
		palette group.Group
		ch      channel.Channel
		trip    color.Named
	)
	write := func(ctx SpecContext, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, f)).To(Succeed())
	}
	createGroup := func(ctx SpecContext, g group.Group) group.Group {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			return l.Group.NewWriter(tx).Create(ctx, &g)
		})
		return g
	}
	createNamed := func(ctx SpecContext, name string, in *group.Key) color.Named {
		GinkgoHelper()
		c := color.Named{
			Name:  name,
			Light: MustSucceed(xcolor.Parse("#ff0000")),
			Group: in,
		}
		write(ctx, func(tx gorp.Tx) error {
			return l.Color.NewWriter(tx).Create(ctx, &c)
		})
		return c
	}
	createColor := func(ctx SpecContext, in *group.Key) color.Named {
		GinkgoHelper()
		return createNamed(ctx, "Trip", in)
	}
	// createTwin creates a color in no group with the path of trip as its name, so the
	// path names two colors.
	createTwin := func(ctx SpecContext) {
		GinkgoHelper()
		createNamed(ctx, "Alarms.Trip", nil)
	}
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		l = MustOpenContext(layer.Open(ctx, node))
		proj = project.Project{Name: "Stand"}
		ch = channel.Channel{
			Handle: UniqueChannelName(), DataType: telem.Float32T, Virtual: true,
		}
		write(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			return l.Channel.NewWriter(tx).Create(ctx, &ch)
		})
		feed = createGroup(ctx, group.Group{
			Name:   "Feed",
			Scope:  resource.TypeProject,
			Parent: new(proj.ResourceID()),
		})
		palette = createGroup(ctx, group.Group{
			Name: "Alarms", Scope: resource.TypeColor,
		})
		trip = createColor(ctx, &palette.Key)
	})

	// createLog creates a log in the group in, with one entry in the color of trip.
	createLog := func(ctx SpecContext, in *group.Key) log.Log {
		GinkgoHelper()
		lg := defaults.Fill(log.Log{
			Name: "Pressures", Project: &proj.Key, Group: in,
			Channels: []log.ChannelEntry{defaults.Fill(log.ChannelEntry{
				Channel:  ch.Key(),
				Notation: notation.NotationStandard,
				Color:    &color.Ref{Variant: color.NamedRef{Key: trip.Key}},
			})},
		})
		write(ctx, func(tx gorp.Tx) error {
			return l.Log.NewWriter(tx).Create(ctx, &lg)
		})
		return lg
	}
	logs := func(ctx SpecContext) []log.Log {
		GinkgoHelper()
		var all []log.Log
		Expect(l.Log.NewRetrieve().Entries(&all).Exec(ctx, db)).To(Succeed())
		return all
	}

	// treeText returns the file of the record id as a tree holds it. It holds no key of
	// the record, and the path of trip and of each built-in text style in place of its
	// key. change edits the body.
	treeText := func(
		ctx SpecContext,
		id resource.ID,
		change func(body map[string]any),
	) string {
		GinkgoHelper()
		exp := session.NewExport(ctx, l.ImEx, l.Channel, db, nil)
		b := MustSucceed(json.Marshal(MustSucceed(exp.Export(id))))
		var body map[string]any
		Expect(json.Unmarshal(b, &body)).To(Succeed())
		delete(body, "key")
		if change != nil {
			change(body)
		}
		b = MustSucceed(json.Marshal(body, json.Deterministic(true)))
		text := strings.ReplaceAll(string(b), trip.Key.String(), "Alarms.Trip")
		for _, s := range servicetext.Builtins() {
			text = strings.ReplaceAll(text, s.Key.String(), s.Name)
		}
		return text
	}
	fileIn := func(in *group.Key, text string) session.File {
		return session.File{
			Text: text,
			Tree: true,
			Options: imex.ImportOptions{
				Filename: "Pressures.json",
				Parent:   proj.ResourceID(),
				Group:    in,
			},
		}
	}
	plan := func(ctx SpecContext, f session.File) (impact.Plan, error) {
		return session.PlanImport(
			ctx, l.ImEx, l.Channel, l.Resource, db, f, impact.PlanOptions{},
		)
	}
	apply := func(
		ctx SpecContext,
		f session.File,
		token string,
	) (p impact.Plan, err error) {
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			p, err = session.ApplyImport(
				ctx, l.ImEx, l.Channel, l.Resource, tx, f,
				impact.ApplyOptions{Token: token},
			)
			return err
		})
		return p, err
	}
	precise := func(body map[string]any) { body["timestamp_precision"] = 7 }

	Describe("Matching", func() {
		It("Should update the record that the folder and the name of the file match",
			func(ctx SpecContext) {
				stored := createLog(ctx, &feed.Key)
				text := treeText(ctx, stored.ResourceID(), precise)
				Expect(text).ToNot(ContainSubstring(stored.Key.String()))
				Expect(text).To(ContainSubstring(`"key":"Alarms.Trip"`))
				f := fileIn(&feed.Key, text)

				p := MustSucceed(plan(ctx, f))
				Expect(p.Records).To(Equal([]resource.ID{stored.ResourceID()}))
				Expect(logs(ctx)).To(Equal([]log.Log{stored}))

				applied := MustSucceed(apply(ctx, f, p.Token))
				Expect(applied.Records).To(Equal(p.Records))
				want := stored
				want.TimestampPrecision = 7
				Expect(logs(ctx)).To(Equal([]log.Log{want}))
			},
		)

		It("Should make a new record in a folder that holds none with the name", func(
			ctx SpecContext,
		) {
			stored := createLog(ctx, &feed.Key)
			f := fileIn(nil, treeText(ctx, stored.ResourceID(), precise))
			Expect(MustSucceed(plan(ctx, f)).Records).To(BeEmpty())
			made := MustSucceed(apply(ctx, f, "")).Records
			Expect(made).To(HaveLen(1))
			Expect(made).ToNot(ContainElement(stored.ResourceID()))
			all := logs(ctx)
			Expect(all).To(HaveLen(2))
			Expect(all).To(ContainElement(stored))
			Expect(all).To(ContainElement(SatisfyAll(
				HaveField("Group", BeNil()),
				HaveField("TimestampPrecision", BeEquivalentTo(7)),
				HaveField("Channels", Equal(stored.Channels)),
			)))
		})

		It("Should not match a record with the name in another project", func(
			ctx SpecContext,
		) {
			stored := createLog(ctx, nil)
			other := project.Project{Name: "Tank farm"}
			write(ctx, func(tx gorp.Tx) error {
				return l.Project.NewWriter(tx).Create(ctx, &other)
			})
			f := fileIn(nil, treeText(ctx, stored.ResourceID(), nil))
			f.Options.Parent = other.ResourceID()
			Expect(MustSucceed(plan(ctx, f)).Records).To(BeEmpty())
		})

		It("Should refuse a plan made before the record existed", func(
			ctx SpecContext,
		) {
			stored := createLog(ctx, &feed.Key)
			f := fileIn(nil, treeText(ctx, stored.ResourceID(), nil))
			token := MustSucceed(plan(ctx, f)).Token
			clash := createLog(ctx, nil)
			Expect(apply(ctx, f, token)).Error().To(SatisfyAll(
				BeAssignableToTypeOf(impact.PlanChangedError{}),
				HaveField("Plan.Records", Equal([]resource.ID{clash.ResourceID()})),
			))
		})

		It("Should make a copy when the file is not one of a tree", func(
			ctx SpecContext,
		) {
			stored := createLog(ctx, &feed.Key)
			exp := session.NewExport(ctx, l.ImEx, l.Channel, db, nil)
			b := MustSucceed(json.Marshal(MustSucceed(
				exp.Export(stored.ResourceID()),
			)))
			f := fileIn(&feed.Key, string(b))
			f.Tree = false
			f.Options.RenameIfTaken = true
			Expect(MustSucceed(plan(ctx, f)).Records).To(BeEmpty())
			made := MustSucceed(apply(ctx, f, "")).Records
			Expect(made).To(HaveLen(1))
			Expect(made).ToNot(ContainElement(stored.ResourceID()))
			Expect(logs(ctx)).To(SatisfyAll(HaveLen(2), ContainElement(stored)))
		})

		It("Should refuse the plan of the same text outside a tree", func(
			ctx SpecContext,
		) {
			stored := createLog(ctx, &feed.Key)
			f := fileIn(nil, treeText(ctx, stored.ResourceID(), func(b map[string]any) {
				b["channels"] = []any{}
				delete(b, "text_style")
			}))
			p := MustSucceed(plan(ctx, f))
			Expect(p.Records).To(BeEmpty())
			f.Tree = false
			Expect(apply(ctx, f, p.Token)).Error().
				To(BeAssignableToTypeOf(impact.PlanChangedError{}))
		})

		DescribeTable(
			"Should name the matched record when the subject cannot retrieve",
			func(
				ctx SpecContext, refused func(stored log.Log) resource.ID,
			) {
				stored := createLog(ctx, &feed.Key)
				f := fileIn(&feed.Key, treeText(ctx, stored.ResourceID(), nil))
				f.Options.Retrievable = func(id resource.ID) bool {
					return id != refused(stored)
				}
				Expect(MustSucceed(plan(ctx, f)).Records).
					To(Equal([]resource.ID{stored.ResourceID()}))
			},
			Entry("the record", func(stored log.Log) resource.ID {
				return stored.ResourceID()
			}),
			Entry("its group", func(log.Log) resource.ID { return feed.ResourceID() }),
		)

		DescribeTable("Should keep the handle, which no file holds",
			func(
				ctx SpecContext,
				create func(SpecContext, gorp.Tx) (resource.ID, error),
				handleOf func(SpecContext, uuid.UUID) handle.Handle,
			) {
				var id resource.ID
				write(ctx, func(tx gorp.Tx) (err error) {
					id, err = create(ctx, tx)
					return err
				})
				f := fileIn(nil, treeText(ctx, id, nil))
				Expect(f.Text).ToNot(ContainSubstring("main_pump"))
				Expect(MustSucceed(apply(ctx, f, "")).Records).
					To(Equal([]resource.ID{id}))
				Expect(handleOf(ctx, MustSucceed(resource.ParseUUIDKey(id)))).
					To(Equal(handle.Handle("main_pump")))
			},
			Entry("an ICD",
				func(ctx SpecContext, tx gorp.Tx) (resource.ID, error) {
					r := defaults.Fill(icd.ICD{
						Name: "Pump", Handle: "main_pump", Project: &proj.Key,
					})
					err := l.ICD.NewWriter(tx).Create(ctx, &r)
					return r.ResourceID(), err
				},
				func(ctx SpecContext, key uuid.UUID) handle.Handle {
					r := gorp.WrapReader[uuid.UUID, *icd.ICD](db)
					return MustSucceed(r.Get(ctx, key)).Handle
				},
			),
			Entry("a line plot",
				func(ctx SpecContext, tx gorp.Tx) (resource.ID, error) {
					r := defaults.Fill(lineplot.LinePlot{
						Name: "Pump", Handle: "main_pump", Project: &proj.Key,
					})
					err := l.LinePlot.NewWriter(tx).Create(ctx, &r)
					return r.ResourceID(), err
				},
				func(ctx SpecContext, key uuid.UUID) handle.Handle {
					r := gorp.WrapReader[uuid.UUID, *lineplot.LinePlot](db)
					return MustSucceed(r.Get(ctx, key)).Handle
				},
			),
			Entry("a log",
				func(ctx SpecContext, tx gorp.Tx) (resource.ID, error) {
					r := defaults.Fill(log.Log{
						Name: "Pump", Handle: "main_pump", Project: &proj.Key,
					})
					err := l.Log.NewWriter(tx).Create(ctx, &r)
					return r.ResourceID(), err
				},
				func(ctx SpecContext, key uuid.UUID) handle.Handle {
					r := gorp.WrapReader[uuid.UUID, *log.Log](db)
					return MustSucceed(r.Get(ctx, key)).Handle
				},
			),
			Entry("a schematic",
				func(ctx SpecContext, tx gorp.Tx) (resource.ID, error) {
					r := defaults.Fill(schematic.Schematic{
						Name: "Pump", Handle: "main_pump", Project: &proj.Key,
					})
					err := l.Schematic.NewWriter(tx).Create(ctx, &r)
					return r.ResourceID(), err
				},
				func(ctx SpecContext, key uuid.UUID) handle.Handle {
					r := gorp.WrapReader[uuid.UUID, *schematic.Schematic](db)
					return MustSucceed(r.Get(ctx, key)).Handle
				},
			),
			Entry("a symbol",
				func(ctx SpecContext, tx gorp.Tx) (resource.ID, error) {
					r := defaults.Fill(symbol.Symbol{
						Name: "Pump", Handle: "main_pump", Project: &proj.Key,
						Data: symbol.Spec{Drawing: symbol.Drawing{
							Variant: symbol.SVGDrawing{Markup: "<svg/>"},
						}},
					})
					err := l.Schematic.Symbol.NewWriter(tx).Create(ctx, &r)
					return r.ResourceID(), err
				},
				func(ctx SpecContext, key uuid.UUID) handle.Handle {
					r := gorp.WrapReader[uuid.UUID, *symbol.Symbol](db)
					return MustSucceed(r.Get(ctx, key)).Handle
				},
			),
			Entry("a table",
				func(ctx SpecContext, tx gorp.Tx) (resource.ID, error) {
					r := defaults.Fill(table.Table{
						Name: "Pump", Handle: "main_pump", Project: &proj.Key,
					})
					err := l.Table.NewWriter(tx).Create(ctx, &r)
					return r.ResourceID(), err
				},
				func(ctx SpecContext, key uuid.UUID) handle.Handle {
					r := gorp.WrapReader[uuid.UUID, *table.Table](db)
					return MustSucceed(r.Get(ctx, key)).Handle
				},
			),
			Entry("a video view",
				func(ctx SpecContext, tx gorp.Tx) (resource.ID, error) {
					r := defaults.Fill(video.Video{
						Name: "Pump", Handle: "main_pump", Project: &proj.Key,
					})
					err := l.Video.NewWriter(tx).Create(ctx, &r)
					return r.ResourceID(), err
				},
				func(ctx SpecContext, key uuid.UUID) handle.Handle {
					r := gorp.WrapReader[uuid.UUID, *video.Video](db)
					return MustSucceed(r.Get(ctx, key)).Handle
				},
			),
		)

		It("Should update a task and keep the rack, which its file leaves out", func(
			ctx SpecContext,
		) {
			r := rack.Rack{Name: "Stand"}
			write(ctx, func(tx gorp.Tx) error {
				return l.Rack.NewWriter(tx).Create(ctx, &r)
			})
			write(ctx, func(tx gorp.Tx) error {
				return l.Status.NewWriter(tx).Set(ctx, &status.Status[any]{
					Key: "tank_status", Name: "Tank", Variant: status.VariantSuccess,
					Message: "Full", Time: telem.Now(),
				})
			})
			t := task.Task{
				Rack: new(r.Key),
				Name: "Alerts",
				Type: pagerduty.AlertTaskType,
				Config: msgpack.EncodedJSON{"alerts": []any{map[string]any{
					"key": "trip", "status": "tank_status", "component": "tank",
				}}},
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Task.NewWriter(tx).Create(ctx, &t)
			})
			f := fileIn(nil, strings.Replace(
				treeText(ctx, task.ResourceID(t.Key), nil),
				`"component":"tank"`, `"component":"feed line"`, 1,
			))
			Expect(f.Text).To(ContainSubstring("feed line"))
			Expect(f.Text).To(ContainSubstring(`"status":"tank_status"`))
			Expect(f.Text).ToNot(ContainSubstring("rack"))
			f.Options.Parent = resource.ID{}
			Expect(MustSucceed(apply(ctx, f, "")).Records).
				To(Equal([]resource.ID{task.ResourceID(t.Key)}))
			var got task.Task
			Expect(l.Task.NewRetrieve().Where(task.MatchKeys(t.Key)).Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Rack).To(Equal(t.Rack))
			Expect(got.Name).To(Equal(t.Name))
			Expect(got.Config["alerts"]).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("key", "trip"),
				HaveKeyWithValue("status", "tank_status"),
				HaveKeyWithValue("component", "feed line"),
			)))
			Expect(got.ConfigHash).ToNot(Equal(t.ConfigHash))
		})

		It("Should find a channel of the project that a task file names", func(
			ctx SpecContext,
		) {
			own := channel.Channel{
				Handle: UniqueChannelName(), DataType: telem.Float32T, Virtual: true,
				Project: &proj.Key,
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Create(ctx, &own)
			})
			t := task.Task{
				Name:    "Read valves",
				Type:    "modbus_read",
				Project: &proj.Key,
				Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
					"key": "valve", "type": "coil", "address": 1,
					"channel": own.Key(),
				}}},
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Task.NewWriter(tx).Create(ctx, &t)
			})
			text := treeText(ctx, task.ResourceID(t.Key), nil)
			Expect(text).To(ContainSubstring(`"channel":"` + own.Handle + `"`))
			f := fileIn(nil, strings.Replace(text, `"address":1`, `"address":2`, 1))
			Expect(MustSucceed(apply(ctx, f, "")).Records).
				To(Equal([]resource.ID{task.ResourceID(t.Key)}))
			var got task.Task
			Expect(l.Task.NewRetrieve().Where(task.MatchKeys(t.Key)).Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Project).To(Equal(&proj.Key))
			Expect(got.Config["channels"]).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("address", BeNumerically("==", 2)),
				HaveKeyWithValue("channel", BeNumerically("==", own.Key())),
			)))
		})

		It("Should make a new task in the project of its folder", func(
			ctx SpecContext,
		) {
			format := MustSucceed(l.ImEx.Format(imex.Envelope{Type: "modbus_read"}))
			file := func(name string) session.File {
				return fileIn(nil, fmt.Sprintf(
					`{"version":%d,"type":"modbus_read","name":%q}`,
					format.Version, name,
				))
			}
			// A project and Global cannot hold tasks with one name.
			inProject, global := file("Read valves"), file("Read pumps")
			global.Options.Parent = resource.ID{}
			projectOf := func(f session.File) *project.Key {
				GinkgoHelper()
				id := MustSucceed(apply(ctx, f, "")).Records[0]
				// The second apply finds the task that the first one made.
				Expect(MustSucceed(apply(ctx, f, "")).Records).
					To(Equal([]resource.ID{id}))
				var got task.Task
				Expect(l.Task.NewRetrieve().
					Where(task.MatchKeys(MustSucceed(resource.ParseUUIDKey(id)))).
					Entry(&got).
					Exec(ctx, db)).To(Succeed())
				return got.Project
			}
			Expect(projectOf(inProject)).To(Equal(&proj.Key))
			Expect(projectOf(global)).To(BeNil())
		})

		It("Should find the secret that a task file names", func(ctx SpecContext) {
			sec := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: "PagerDuty key"},
			}}
			write(ctx, func(tx gorp.Tx) error {
				return l.Secret.NewWriter(tx).
					Create(ctx, &sec, []byte("placeholder"))
			})
			t := task.Task{
				Name: "Alerts",
				Type: pagerduty.AlertTaskType,
				Config: msgpack.EncodedJSON{
					"routing_key": sec.Base().Key.String(), "alerts": []any{},
				},
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Task.NewWriter(tx).Create(ctx, &t)
			})
			f := fileIn(
				nil,
				treeText(ctx, task.ResourceID(t.Key), func(b map[string]any) {
					b["routing_key"], b["auto_start"] = "PagerDuty key", true
				}),
			)
			f.Options.Parent = resource.ID{}
			Expect(MustSucceed(apply(ctx, f, "")).Records).
				To(Equal([]resource.ID{task.ResourceID(t.Key)}))
			var got task.Task
			Expect(l.Task.NewRetrieve().Where(task.MatchKeys(t.Key)).Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Config).To(SatisfyAll(
				HaveKeyWithValue("routing_key", sec.Base().Key.String()),
				HaveKeyWithValue("auto_start", true),
			))
		})
	})

	Describe("Links", func() {
		It("Should name each link that no record is at", func(ctx SpecContext) {
			stored := createLog(ctx, &feed.Key)
			f := fileIn(&feed.Key, strings.ReplaceAll(
				treeText(ctx, stored.ResourceID(), nil), "Alarms.Trip", "Alarms.Gone",
			))
			Expect(plan(ctx, f)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channels.0.color.key")),
				MatchError(ContainSubstring(`no color is at "Alarms.Gone"`)),
			))
		})

		It("Should find a record in a folder of a folder", func(ctx SpecContext) {
			stored := createLog(ctx, &feed.Key)
			inner := createGroup(ctx, group.Group{
				Name:   "Critical",
				Scope:  resource.TypeColor,
				Parent: new(palette.ResourceID()),
			})
			nested := createColor(ctx, &inner.Key)
			f := fileIn(&feed.Key, strings.ReplaceAll(
				treeText(ctx, stored.ResourceID(), nil),
				"Alarms.Trip", "Alarms.Critical.Trip",
			))
			MustSucceed(apply(ctx, f, ""))
			all := logs(ctx)
			Expect(all).To(HaveLen(1))
			Expect(all[0].Channels[0].Color).To(HaveValue(Equal(
				color.Ref{Variant: color.NamedRef{Key: nested.Key}},
			)))
		})

		It("Should end the path of a record in a stored cycle of groups", func(
			ctx SpecContext,
		) {
			stored := createLog(ctx, &feed.Key)
			inner := createGroup(ctx, group.Group{
				Name:   "Critical",
				Scope:  resource.TypeColor,
				Parent: new(palette.ResourceID()),
			})
			// The writer refuses a cycle, so the spec stores one below it.
			palette.Parent = new(inner.ResourceID())
			Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &palette)).
				To(Succeed())
			f := fileIn(&feed.Key, strings.ReplaceAll(
				treeText(ctx, stored.ResourceID(), nil),
				"Alarms.Trip", "Critical.Alarms.Trip",
			))
			done := make(chan error, 1)
			go func() {
				_, err := plan(ctx, f)
				done <- err
			}()
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(Succeed()))
		})

		It("Should refuse a path that two records are at", func(ctx SpecContext) {
			stored := createLog(ctx, &feed.Key)
			createTwin(ctx)
			f := fileIn(&feed.Key, treeText(ctx, stored.ResourceID(), nil))
			Expect(plan(ctx, f)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`"Alarms.Trip" names more than one color`)),
				MatchError(ContainSubstring("0 in the project and 2 outside")),
			))
		})

		It("Should not find a record in a folder that the subject cannot retrieve",
			func(ctx SpecContext) {
				stored := createLog(ctx, &feed.Key)
				f := fileIn(&feed.Key, treeText(ctx, stored.ResourceID(), nil))
				f.Options.Retrievable = func(id resource.ID) bool {
					return id != palette.ResourceID()
				}
				Expect(plan(ctx, f)).Error().To(
					MatchError(ContainSubstring(`no color is at "Alarms.Trip"`)),
				)
			},
		)

		It("Should find the enumeration and the channels that a button names", func(
			ctx SpecContext,
		) {
			modes := []enumeration.Enumeration{{Name: "Modes", Project: &proj.Key}}
			write(ctx, func(tx gorp.Tx) error {
				return l.Enumeration.NewWriter(tx).CreateMany(ctx, modes)
			})
			sch := schematic.Schematic{
				Name:    "Pressures",
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key: "start",
					Config: defaults.Fill(schematic.NodeConfig{
						Variant: schematic.ButtonNodeConfig{
							CommandChannel: ch.Key(),
							StateChannel:   ch.Key(),
							Enumeration:    &modes[0].Key,
						},
					}),
				}},
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Schematic.NewWriter(tx).Create(ctx, &sch)
			})
			f := fileIn(nil, strings.ReplaceAll(
				treeText(ctx, sch.ResourceID(), nil), modes[0].Key.String(), "Modes",
			))
			Expect(f.Text).To(SatisfyAll(
				ContainSubstring(`"enumeration":"Modes"`),
				ContainSubstring(`"command_channel":"`+ch.Handle+`"`),
				ContainSubstring(`"state_channel":"`+ch.Handle+`"`),
			))
			Expect(MustSucceed(apply(ctx, f, "")).Records).
				To(Equal([]resource.ID{sch.ResourceID()}))
			var got schematic.Schematic
			Expect(l.Schematic.NewRetrieve().Where(schematic.MatchKeys(sch.Key)).
				Entry(&got).Exec(ctx, db)).To(Succeed())
			Expect(got.Nodes).To(HaveLen(1))
			Expect(got.Nodes[0].Config.Variant).To(SatisfyAll(
				HaveField("CommandChannel", ch.Key()),
				HaveField("StateChannel", ch.Key()),
				HaveField("Enumeration", HaveValue(Equal(modes[0].Key))),
			))
		})

		It("Should keep a link of the record that no path can name", func(
			ctx SpecContext,
		) {
			sch := schematic.Schematic{
				Name:    "Pressures",
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key: "tank",
					Config: defaults.Fill(schematic.NodeConfig{
						Variant: schematic.BoxNodeConfig{FillColor: &color.Ref{
							Variant: color.NamedRef{Key: trip.Key},
						}},
					}),
				}},
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Schematic.NewWriter(tx).Create(ctx, &sch)
			})
			createTwin(ctx)
			f := fileIn(nil, strings.Replace(
				treeText(ctx, sch.ResourceID(), nil), `"key":"Alarms.Trip",`, "", 1,
			))
			Expect(f.Text).ToNot(ContainSubstring("Alarms.Trip"))
			Expect(MustSucceed(apply(ctx, f, "")).Records).
				To(Equal([]resource.ID{sch.ResourceID()}))
			var got schematic.Schematic
			Expect(l.Schematic.NewRetrieve().Where(schematic.MatchKeys(sch.Key)).
				Entry(&got).Exec(ctx, db)).To(Succeed())
			Expect(got.Nodes).To(HaveLen(1))
			Expect(got.Nodes[0].Config.Variant).To(HaveField(
				"FillColor",
				HaveValue(Equal(color.Ref{Variant: color.NamedRef{Key: trip.Key}})),
			))
		})

		It("Should keep the color of a log channel that no path can name", func(
			ctx SpecContext,
		) {
			stored := createLog(ctx, &feed.Key)
			createTwin(ctx)
			f := fileIn(&feed.Key, strings.NewReplacer(
				`"key":"Alarms.Trip",`, "", `"alias":""`, `"alias":"Tank"`,
			).Replace(treeText(ctx, stored.ResourceID(), nil)))
			Expect(f.Text).ToNot(ContainSubstring("Alarms.Trip"))
			MustSucceed(apply(ctx, f, ""))
			stored.Channels[0].Alias = "Tank"
			Expect(logs(ctx)).To(Equal([]log.Log{stored}))
		})
	})

	Describe("Marked fields", func() {
		var plot lineplot.LinePlot
		BeforeEach(func(ctx SpecContext) {
			plot = defaults.Fill(lineplot.LinePlot{
				Name: "Pressures", Project: &proj.Key,
				Ranges: []ranger.Ref{{Variant: ranger.WindowRef{
					Window: telem.Window{
						Variant: telem.DynamicWindow{TimeSpan: 30 * telem.Second},
					},
				}}},
			})
			write(ctx, func(tx gorp.Tx) error {
				return l.LinePlot.NewWriter(tx).Create(ctx, &plot)
			})
		})
		stored := func(ctx SpecContext) (lp lineplot.LinePlot) {
			GinkgoHelper()
			Expect(l.LinePlot.NewRetrieve().Where(lineplot.MatchKeys(plot.Key)).
				Entry(&lp).Exec(ctx, db)).To(Succeed())
			return lp
		}

		It("Should leave the field out of the file and keep it on apply", func(
			ctx SpecContext,
		) {
			before := stored(ctx)
			Expect(before.Ranges).To(HaveLen(1))
			text := treeText(
				ctx,
				lineplot.ResourceID(plot.Key),
				func(b map[string]any) {
					Expect(b).ToNot(HaveKey("ranges"))
					b["channels"] = map[string]any{"y1": []any{ch.Handle}}
				},
			)
			Expect(MustSucceed(apply(ctx, fileIn(nil, text), "")).Records).
				To(Equal([]resource.ID{lineplot.ResourceID(plot.Key)}))
			after := stored(ctx)
			Expect(after.Channels.Y1).To(Equal([]channel.Key{ch.Key()}))
			Expect(after.Ranges).To(Equal(before.Ranges))
		})

		It("Should take the value of the record over the value in the file", func(
			ctx SpecContext,
		) {
			before := stored(ctx)
			text := treeText(
				ctx,
				lineplot.ResourceID(plot.Key),
				func(b map[string]any) {
					b["ranges"] = []any{}
				},
			)
			MustSucceed(apply(ctx, fileIn(nil, text), ""))
			Expect(stored(ctx).Ranges).To(Equal(before.Ranges))
		})
	})

	DescribeTable("Should refuse a file that a tree cannot hold",
		func(ctx SpecContext, change func(body map[string]any), field, msg string) {
			lg := createLog(ctx, &feed.Key)
			f := fileIn(&feed.Key, treeText(ctx, lg.ResourceID(), change))
			Expect(plan(ctx, f)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("at an older version",
			func(b map[string]any) { b["version"] = 5 },
			"version", "the file is at version 5"),
		Entry("with no name",
			func(b map[string]any) { delete(b, "name") },
			"name", "required"),
		Entry("of a type that no importer reads",
			func(b map[string]any) { b["type"] = "gauge" },
			"type", "gauge"),
	)

	It("Should refuse a file of another task type than the task with its name", func(
		ctx SpecContext,
	) {
		t := task.Task{
			Name:   "Alerts",
			Type:   pagerduty.AlertTaskType,
			Config: msgpack.EncodedJSON{},
		}
		write(ctx, func(tx gorp.Tx) error {
			return l.Task.NewWriter(tx).Create(ctx, &t)
		})
		scan := task.Task{
			Name: "Scan", Type: opcua.ScanTaskType, Config: msgpack.EncodedJSON{},
		}
		write(ctx, func(tx gorp.Tx) error {
			return l.Task.NewWriter(tx).Create(ctx, &scan)
		})
		f := fileIn(
			nil,
			treeText(ctx, task.ResourceID(scan.Key), func(b map[string]any) {
				b["name"] = "Alerts"
			}),
		)
		f.Options.Parent = resource.ID{}
		Expect(plan(ctx, f)).Error().To(MatchError(ContainSubstring(
			`"Alerts" is a pagerduty_alert, and the file holds a opc_scan`,
		)))
	})

	It("Should refuse to update an Arc", func(ctx SpecContext) {
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "x := 1"},
			}},
		}}}
		write(ctx, func(tx gorp.Tx) error {
			return l.Arc.NewWriter(tx).Create(ctx, &a)
		})
		f := fileIn(nil, treeText(ctx, arc.ResourceID(a.Base().Key), nil))
		f.Options.Parent = resource.ID{}
		Expect(plan(ctx, f)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("no file can update a record of type arc")),
		))
	})

	It("Should not match an Arc in a folder with a file in no folder", func(
		ctx SpecContext,
	) {
		var root folder.Folder
		Expect(l.Arc.NewFolderRetrieve().
			Where(folder.MatchNested(false)).
			Entry(&root).
			Exec(ctx, db)).To(Succeed())
		valves := folder.Folder{Name: "Valves"}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "Interlock",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "x := 1"},
			}},
		}}}
		write(ctx, func(tx gorp.Tx) error {
			w := l.Arc.NewWriter(tx)
			if err := w.CreateFolder(ctx, &valves, root.Key); err != nil {
				return err
			}
			if err := w.Create(ctx, &a); err != nil {
				return err
			}
			return w.Apply(ctx, a.Base().Key, arc.NewSetFolderAction(
				arc.SetFolderPayload{Folder: valves.Key},
			))
		})
		f := fileIn(nil, treeText(ctx, arc.ResourceID(a.Base().Key), nil))
		f.Options.Parent = resource.ID{}
		Expect(MustSucceed(plan(ctx, f)).Records).To(BeEmpty())
	})
})
