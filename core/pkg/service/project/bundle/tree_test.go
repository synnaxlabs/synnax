// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Tree", func() {
	const colors = "colors/colors.json"
	var (
		l    *service.Layer
		core *gorp.DB
		// stand is a project with an Arc that has a task, and with a panel that has a
		// global color.
		stand project.Key
		// files is the export of stand.
		files zip.Files
		// coreRack is the rack of the Core, which runs Arcs. The rack of the embedded
		// Driver runs them only after the Driver starts.
		coreRack rack.Rack
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		l, core = MustOpenContext(layer.Open(ctx, node)), node.DB
		Expect(l.Rack.NewRetrieve().
			Where(rack.MatchIntegration(rack.IntegrationArc)).
			Entry(&coreRack).
			Exec(ctx, core)).To(Succeed())
		red := color.Named{
			Name: "Alarm red", Light: MustSucceed(xcolor.Parse("#ff0000")),
		}
		p := project.Project{Name: "Stand 3"}
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &p); err != nil {
				return err
			}
			if err := l.Color.NewWriter(tx).Create(ctx, &red); err != nil {
				return err
			}
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    "interlock",
				Project: &p.Key,
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "x := 1\n"},
				}},
			}}}
			w := l.Arc.NewWriter(tx)
			if err := w.Create(ctx, &a); err != nil {
				return err
			}
			if _, err := w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack: &coreRack.Key,
			}); err != nil {
				return err
			}
			return l.Panel.NewWriter(tx).Create(ctx, &panel.Panel{
				Name:    "Operations",
				Project: &p.Key,
				Color:   &color.Ref{Variant: color.NamedRef{Key: red.Key}},
			})
		})).To(Succeed())
		stand = p.Key
		files = Contents(MustSucceed(l.Bundle.Export(ctx, core, stand, readAll)))
	})
	everything := func(access.Action, resource.ID) bool { return true }
	// load imports files for a person who can do every action to each record.
	load := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		b := MustSucceed(l.Bundle.Decode(ctx, files, "Stand.zip", readAll, everything))
		b.RenameIfTaken = true
		var p project.Project
		Expect(core.WithTx(ctx, func(tx gorp.Tx) (err error) {
			p, err = l.Bundle.Import(ctx, tx, b)
			return err
		})).To(Succeed())
		return p
	}
	statusesOf := func(ctx SpecContext, name string) []status.Status[any] {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, core)).To(Succeed())
		var out []status.Status[any]
		for _, st := range all {
			if st.Name == name {
				out = append(out, st)
			}
		}
		return out
	}

	Describe("Export", func() {
		It("Should write each file of the tree", func() {
			Expect(slices.Collect(maps.Keys(files))).To(ConsistOf(
				"synnax.json",
				colors,
				"projects/stand 3/project.json",
				"projects/stand 3/arc/interlock.json",
				"projects/stand 3/arc/interlock.arc",
				"projects/stand 3/panels/operations.json",
			))
			Expect(string(files["projects/stand 3/arc/interlock.arc"])).
				To(Equal("x := 1\n"))
			Expect(string(files["projects/stand 3/project.json"])).To(HaveSuffix(
				",\n  \"type\": \"project\",\n  \"name\": \"Stand 3\"\n}\n",
			))
		})

		It("Should give the same bytes each time", func(ctx SpecContext) {
			again := MustSucceed(l.Bundle.Export(ctx, core, stand, readAll))
			Expect(Contents(again)).To(Equal(files))
		})

		DescribeTable("Should refuse a record that the subject cannot read",
			func(ctx SpecContext, hidden resource.Type) {
				Expect(l.Bundle.Export(ctx, core, stand, func(
					id resource.ID,
				) bool {
					return id.Type != hidden
				})).Error().To(HaveField("Refused.Type", hidden))
			},
			Entry("the project", resource.TypeProject),
			Entry("a panel", resource.TypePanel),
			Entry("an Arc", resource.TypeArc),
		)

		It(
			"Should refuse a device that the subject cannot read",
			func(ctx SpecContext) {
				skid := rack.Rack{Name: "Skid"}
				plc := modbustestutil.NewServer(0)
				Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
					if err := l.Rack.NewWriter(tx).Create(ctx, &skid); err != nil {
						return err
					}
					plc.Rack, plc.Project = skid.Key, &stand
					return l.Modbus.Servers.NewWriter(tx).Create(ctx, &plc)
				})).To(Succeed())
				Expect(l.Bundle.Export(ctx, core, stand, func(id resource.ID) bool {
					return id != plc.ResourceID()
				})).Error().To(HaveField("Refused", plc.ResourceID()))
			},
		)

		It("Should refuse a calculation when the subject cannot read a channel of it",
			func(ctx SpecContext) {
				var (
					secret channel.Channel
					calc   calculation.Calculation
				)
				Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
					w := l.Channel.NewWriter(tx)
					secret = channel.Channel{
						Name: "secret", DataType: telem.Float32T, Virtual: true,
					}
					if err := w.Create(ctx, &secret); err != nil {
						return err
					}
					output := channel.Channel{
						Name:     "double",
						DataType: telem.Float32T,
						Virtual:  true,
						Project:  &stand,
					}
					if err := w.Create(ctx, &output); err != nil {
						return err
					}
					calc.Output = output.Key()
					calc.Expression = "return secret * 2"
					return l.Calculation.NewWriter(tx).Create(ctx, &calc)
				})).To(Succeed())
				Expect(l.Bundle.Export(ctx, core, stand, func(
					id resource.ID,
				) bool {
					return id != secret.ResourceID()
				})).Error().To(MatchError(resource.DeniedError{
					ID: calculation.ResourceID(calc.Key), Refused: secret.ResourceID(),
				}))
			})

		It("Should return not found for a project that does not exist", func(
			ctx SpecContext,
		) {
			Expect(l.Bundle.Export(ctx, core, uuid.New(), readAll)).
				Error().To(MatchError(query.ErrNotFound))
		})

		It("Should list a link that the files leave out", func(ctx SpecContext) {
			view := panel.Panel{Name: "Ranges", Project: &stand}
			fill := ranger.Range{Name: "Fill 1", TimeRange: telem.NewRangeSeconds(1, 2)}
			Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
				if err := l.Ranger.NewWriter(tx).Create(ctx, &fill); err != nil {
					return err
				}
				view.Root = panel.Node{Variant: panel.LeafNode{Tabs: []panel.Tab{{
					Variant: panel.ResourceTab{
						Key: uuid.New(), Resource: fill.ResourceID(),
					},
				}}}}
				return l.Panel.NewWriter(tx).Create(ctx, &view)
			})).To(Succeed())
			var links []session.Unnamed
			for _, f := range MustSucceed(l.Bundle.Export(ctx, core, stand, readAll)) {
				links = append(links, f.Unnamed...)
			}
			Expect(links).To(Equal([]session.Unnamed{{
				Record: view.ResourceID(),
				Path:   []string{"root", "tabs", "0", "resource"},
				Target: fill.ResourceID(),
				Name:   "Fill 1",
			}}))
		})
	})

	It("Should give an Arc no task, and tell a person to deploy it", func(
		ctx SpecContext,
	) {
		p := load(ctx)
		Expect(p.Name).To(Equal("Stand 3 (1)"))
		Expect(statusesOf(ctx, p.Name)).To(ConsistOf(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Imported Arcs that are not deployed"),
			HaveField("Description", HaveSuffix(
				"\n- `projects/stand 3/arc/interlock.json`",
			)),
		)))
		var tasks []task.Task
		Expect(l.Task.NewRetrieve().
			Where(task.MatchNames("interlock")).
			Entries(&tasks).
			Exec(ctx, core)).To(Succeed())
		Expect(tasks).To(HaveLen(1))
	})

	It("Should tell the global items that this Core has with other contents", func(
		ctx SpecContext,
	) {
		changed := strings.Replace(string(files[colors]), "#ff0000", "#00ff00", 1)
		Expect(changed).ToNot(Equal(string(files[colors])))
		files[colors] = []byte(changed)
		Expect(statusesOf(ctx, load(ctx).Name)).To(ContainElement(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Imported with the global items of this Core"),
			HaveField("Description", ContainSubstring(
				"- color `Alarm red`, in `"+colors+"`",
			)),
		)))
	})

	It("Should list the record that a link names and this Core lacks", func(
		ctx SpecContext,
	) {
		const view = "projects/stand 3/panels/operations.json"
		var body map[string]any
		Expect(json.Unmarshal(files[view], &body)).To(Succeed())
		body["root"] = map[string]any{
			"variant": "leaf",
			"tabs": []any{map[string]any{
				"variant": "resource", "key": uuid.New(), "resource": map[string]any{
					"type": "labjack_device", "key": "T7",
				},
			}},
		}
		files[view] = MustSucceed(json.Marshal(body))
		Expect(statusesOf(ctx, load(ctx).Name)).To(ContainElement(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Imported with empty links"),
			HaveField("Description", ContainSubstring(
				"- LabJack device `T7`, in `"+view+"` at `root.",
			)),
		)))
	})

	It("Should leave out and list a link that the files hold by key", func(
		ctx SpecContext,
	) {
		hidden := channel.Channel{
			Name: "pt_hidden", DataType: telem.Float32T, Virtual: true,
		}
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Channel.NewWriter(tx).Create(ctx, &hidden); err != nil {
				return err
			}
			pressures := defaults.Fill(log.Log{Name: "Pressures", Project: &stand})
			pressures.Channels = []log.ChannelEntry{
				defaults.Fill(log.ChannelEntry{Channel: hidden.Key()}),
			}
			return l.Log.NewWriter(tx).Create(ctx, &pressures)
		})).To(Succeed())
		files = Contents(MustSucceed(l.Bundle.Export(
			ctx, core, stand,
			func(id resource.ID) bool { return id != hidden.ResourceID() },
		)))
		const file = "projects/stand 3/logs/pressures.json"
		Expect(string(files[file])).To(ContainSubstring(hidden.Key().String()))
		p := load(ctx)
		Expect(statusesOf(ctx, p.Name)).To(ContainElement(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Imported with links by channel key"),
			HaveField("Description", HaveSuffix(
				"\n- `"+file+"`: key "+hidden.Key().String(),
			)),
		)))
		var logs []log.Log
		Expect(l.Log.NewRetrieve().
			Where(log.MatchProjects(p.Key)).
			Entries(&logs).
			Exec(ctx, core)).To(Succeed())
		Expect(logs).To(ConsistOf(HaveField("Channels", BeEmpty())))
	})

	It("Should list each retention rule that it leaves out", func(ctx SpecContext) {
		const header = "projects/stand 3/project.json"
		var body map[string]any
		Expect(json.Unmarshal(files[header], &body)).To(Succeed())
		body["retention_version"] = 0
		body["retention"] = map[string]any{
			"keep": "30d",
			"keep_longer": []any{
				map[string]any{"label": "Hot fire", "keep": "forever"},
			},
		}
		files[header] = MustSucceed(json.Marshal(body))
		Expect(statusesOf(ctx, load(ctx).Name)).To(ContainElement(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Imported without some retention rules"),
			HaveField("Description", HaveSuffix(
				"\n- `"+header+"` at `retention`: It names a label that this Core does not "+
					"have.",
			)),
		)))
	})

	Describe("Tasks with auto start", func() {
		const starting = "Imported tasks that start with the Driver"
		// create makes a task on the device dev that starts with the Driver.
		create := func(ctx SpecContext, name string, dev device.Key) {
			GinkgoHelper()
			Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Task.NewWriter(tx).Create(ctx, &task.Task{
					Name:    name,
					Type:    "labjack_read",
					Project: &stand,
					Config: msgpack.EncodedJSON{
						"device":      dev.String(),
						"sample_rate": 100,
						"stream_rate": 25,
						"auto_start":  true,
					},
				})
			})).To(Succeed())
		}
		createDevice := func(ctx SpecContext, name string, serial uint32) device.Key {
			GinkgoHelper()
			dev := device.Device{
				Rack:       coreRack.Key,
				Name:       name,
				Serial:     serial,
				Connection: device.ConnectionUSB,
				Model:      device.ModelT7,
			}
			Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
				return l.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
			})).To(Succeed())
			return dev.Key
		}
		export := func(ctx SpecContext) {
			GinkgoHelper()
			files = Contents(MustSucceed(l.Bundle.Export(ctx, core, stand, readAll)))
		}

		remove := func(ctx SpecContext, name string) {
			GinkgoHelper()
			var t task.Task
			Expect(l.Task.NewRetrieve().
				Where(task.MatchNames(name)).
				Entry(&t).
				Exec(ctx, core)).To(Succeed())
			Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Task.NewWriter(tx).Delete(ctx, t.Key, false)
			})).To(Succeed())
		}

		It("Should list each one that starts", func(ctx SpecContext) {
			create(ctx, "Read", createDevice(ctx, "T7", 470010001))
			export(ctx)
			remove(ctx, "Read")
			Expect(statusesOf(ctx, load(ctx).Name)).To(ContainElement(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", starting),
				HaveField("Description", SatisfyAll(
					HaveSuffix("\n- `projects/stand 3/tasks/read.json`"),
					Not(ContainSubstring("Auto start is off")),
				)),
			)))
		})

		It("Should list the tasks of both kinds in one status", func(ctx SpecContext) {
			create(ctx, "Read", createDevice(ctx, "T7", 470010001))
			create(ctx, "Spare", createDevice(ctx, "T8", 470010002))
			export(ctx)
			remove(ctx, "Spare")
			Expect(statusesOf(ctx, load(ctx).Name)).To(ContainElement(SatisfyAll(
				HaveField("Message", starting),
				HaveField("Description", SatisfyAll(
					ContainSubstring("\n- `projects/stand 3/tasks/spare.json`\n\n"+
						"Auto start is off on the tasks below"),
					HaveSuffix(
						"\n- `projects/stand 3/tasks/read.json`, on LabJack device `T7`",
					),
				)),
			)))
		})

		It("Should list each one that shares its device, with auto start off", func(
			ctx SpecContext,
		) {
			create(ctx, "Read", createDevice(ctx, "T7", 470010001))
			export(ctx)
			Expect(statusesOf(ctx, load(ctx).Name)).To(ContainElement(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Turned off auto start on imported tasks"),
				HaveField("Description", SatisfyAll(
					HavePrefix("Auto start is off on the tasks below"),
					HaveSuffix(
						"\n- `projects/stand 3/tasks/read.json`, on LabJack device `T7`",
					),
				)),
			)))
		})
	})

	It("Should refuse a tree of a newer format", func(ctx SpecContext) {
		files["synnax.json"] = []byte(`{"format":99}`)
		Expect(l.Bundle.Decode(ctx, files, "Stand.zip", readAll, everything)).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("synnax.json")),
			))
	})
})
