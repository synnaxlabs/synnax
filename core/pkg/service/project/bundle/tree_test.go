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
	"encoding/json/v2"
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
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/encoding/zip"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Tree", func() {
	const colors = "colors/colors.json"
	var (
		l    *service.Layer
		core *gorp.DB
		// files is the tree of a project with an Arc that has a task, and with a panel
		// that has a global color.
		files zip.Files
	)
	// runArc makes the rack with key one that runs Arc programs, as its Driver does.
	runArc := func(ctx SpecContext, key rack.Key) {
		GinkgoHelper()
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Rack.NewWriter(tx).Apply(ctx, key, rack.NewSetAction(
				rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []rack.Integration{rack.IntegrationArc},
				},
			))
		})).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		l, core = MustOpenContext(layer.Open(ctx, node)), node.DB
		runArc(ctx, l.Rack.EmbeddedKey)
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
				Rack: &l.Rack.EmbeddedKey,
			}); err != nil {
				return err
			}
			return l.Panel.NewWriter(tx).Create(ctx, &panel.Panel{
				Name:    "Operations",
				Project: &p.Key,
				Color:   &color.Ref{Variant: color.NamedRef{Key: red.Key}},
			})
		})).To(Succeed())
		copier := MustSucceed(session.NewCopier(session.CopierConfig{
			ImEx:     l.ImEx,
			Channel:  l.Channel,
			Resource: l.Resource,
			Project:  l.Project,
			Group:    l.Group,
			Arc:      l.Arc,
		}))
		tree, _ := MustSucceed2(copier.Export(ctx, core, p.Key, nil))
		files = make(zip.Files, len(tree))
		for _, f := range tree {
			if f.Text != nil {
				files[f.Path] = []byte(*f.Text)
				continue
			}
			files[f.Path] = MustSucceed(json.Marshal(f.Envelope))
		}
	})
	everything := func(access.Action, resource.ID) bool { return true }
	// load imports files for a person who can retrieve and create each record.
	load := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		b := MustSucceed(l.Bundle.Decode(
			ctx, files, "Stand.zip", readAll, everything,
		))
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

	// The Core has a rack of its own too, which runs no Arc.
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
		Expect(tasks).To(HaveEach(
			HaveField("Rack", HaveValue(Equal(l.Rack.EmbeddedKey))),
		))
	})

	It("Should tell the Arcs that got no task because several racks run Arcs", func(
		ctx SpecContext,
	) {
		other := rack.Rack{Name: "Stand 4 rack"}
		Expect(core.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Rack.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
		runArc(ctx, other.Key)
		Expect(statusesOf(ctx, load(ctx).Name)).To(ConsistOf(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Imported with empty links"),
			HaveField("Description", ContainSubstring(
				"- the rack of the Arc in `projects/stand 3/arc/interlock.json`",
			)),
		)))
	})

	It("Should tell the shared items that this Core has with other contents", func(
		ctx SpecContext,
	) {
		changed := strings.Replace(string(files[colors]), "#ff0000", "#00ff00", 1)
		Expect(changed).ToNot(Equal(string(files[colors])))
		files[colors] = []byte(changed)
		Expect(statusesOf(ctx, load(ctx).Name)).To(ConsistOf(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Imported with the shared items of this Core"),
			HaveField("Description", ContainSubstring("- `"+colors+"`")),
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
