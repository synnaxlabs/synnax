// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	"encoding/json/jsontext"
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
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	xjson "github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/query"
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
		files, _ = MustSucceed2(l.Bundle.Export(ctx, core, stand, xjson.Codec, readAll))
	})
	everything := func(access.Action, resource.ID) bool { return true }
	loadAs := func(
		ctx SpecContext,
		allows func(access.Action, resource.ID) bool,
	) project.Project {
		GinkgoHelper()
		b := MustSucceed(l.Bundle.Decode(ctx, files, "Stand.zip", readAll, allows))
		b.RenameIfTaken = true
		var p project.Project
		Expect(core.WithTx(ctx, func(tx gorp.Tx) (err error) {
			p, err = l.Bundle.Import(ctx, tx, b)
			return err
		})).To(Succeed())
		return p
	}
	// load imports files for a person who can do every action to each record.
	load := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		return loadAs(ctx, everything)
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
		It("Should write each file of the tree with the encoder", func(
			ctx SpecContext,
		) {
			indented := xjson.NewCodec(jsontext.WithIndent("  "))
			files, shown := MustSucceed2(
				l.Bundle.Export(ctx, core, stand, indented, readAll),
			)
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
			Expect(shown).To(HaveLen(4))
			Expect(shown).To(ContainElement(project.ResourceID(stand)))
		})

		It("Should give the same bytes each time", func(ctx SpecContext) {
			again, _ := MustSucceed2(
				l.Bundle.Export(ctx, core, stand, xjson.Codec, readAll),
			)
			Expect(again).To(Equal(files))
		})

		It("Should return not found for a project that does not exist", func(
			ctx SpecContext,
		) {
			Expect(l.Bundle.Export(ctx, core, uuid.New(), xjson.Codec, readAll)).
				Error().To(MatchError(query.ErrNotFound))
		})
	})

	It("Should put the task of an Arc on the only rack that runs Arcs", func(
		ctx SpecContext,
	) {
		p := load(ctx)
		Expect(p.Name).To(Equal("Stand 3 (1)"))
		Expect(statusesOf(ctx, p.Name)).To(BeEmpty())
		var tasks []task.Task
		Expect(l.Task.NewRetrieve().
			Where(task.MatchNames("interlock")).
			Entries(&tasks).
			Exec(ctx, core)).To(Succeed())
		Expect(tasks).To(HaveLen(2))
		Expect(tasks).To(HaveEach(HaveField("Rack", HaveValue(Equal(coreRack.Key)))))
	})

	It("Should tell the Arcs that got no task because several racks run Arcs", func(
		ctx SpecContext,
	) {
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Rack.NewWriter(tx).Apply(ctx, l.Rack.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []rack.Integration{rack.IntegrationArc},
				}),
			)
		})).To(Succeed())
		Expect(statusesOf(ctx, load(ctx).Name)).To(ConsistOf(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Imported with empty links"),
			HaveField("Description", ContainSubstring(
				"- the rack of the Arc in `projects/stand 3/arc/interlock.json`",
			)),
		)))
	})

	It("Should give an Arc no task for an importer who cannot change the rack", func(
		ctx SpecContext,
	) {
		p := loadAs(ctx, func(action access.Action, id resource.ID) bool {
			return action != access.ActionUpdate || id != coreRack.ResourceID()
		})
		Expect(statusesOf(ctx, p.Name)).To(ConsistOf(HaveField(
			"Description",
			ContainSubstring(
				"- the rack of the Arc in `projects/stand 3/arc/interlock.json`",
			),
		)))
	})

	It("Should tell the global items that this Core has with other contents", func(
		ctx SpecContext,
	) {
		changed := strings.Replace(string(files[colors]), "#ff0000", "#00ff00", 1)
		Expect(changed).ToNot(Equal(string(files[colors])))
		files[colors] = []byte(changed)
		Expect(statusesOf(ctx, load(ctx).Name)).To(ConsistOf(SatisfyAll(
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
					"type": "log", "key": "Feed.Pressure",
				},
			}},
		}
		files[view] = MustSucceed(json.Marshal(body))
		Expect(statusesOf(ctx, load(ctx).Name)).To(ConsistOf(HaveField(
			"Description",
			ContainSubstring("- log `Feed.Pressure`, in `"+view+"` at `root."),
		)))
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
