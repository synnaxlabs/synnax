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
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/encoding/zip"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Tree", func() {
	const colors = "colors/colors.json"
	// stand returns the tree of a project with an Arc that has a task, and with a panel
	// that has a global color.
	stand := func(ctx SpecContext) zip.Files {
		GinkgoHelper()
		p := createProject(ctx, "Stand 3")
		red := color.Named{
			Name: "Alarm red", Light: MustSucceed(xcolor.Parse("#ff0000")),
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:    "interlock",
			Project: &p.Key,
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "x := 1\n"},
			}},
		}}}
		view := panel.Panel{Name: "Operations", Project: &p.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := colorSvc.NewWriter(tx).Create(ctx, &red); err != nil {
				return err
			}
			w := arcSvc.NewWriter(tx)
			if err := w.Create(ctx, &a); err != nil {
				return err
			}
			if _, err := w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack: &testRack.Key,
			}); err != nil {
				return err
			}
			view.Color = &color.Ref{Variant: color.NamedRef{Key: red.Key}}
			return panelSvc.NewWriter(tx).Create(ctx, &view)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := panelSvc.NewWriter(tx).Delete(ctx, view.Key); err != nil {
					return err
				}
				if err := arcSvc.NewWriter(tx).Delete(
					ctx, a.Base().Key,
				); err != nil {
					return err
				}
				return colorSvc.NewWriter(tx).Delete(ctx, red.Key)
			})).To(Succeed())
		})
		copier := MustSucceed(session.NewCopier(session.CopierConfig{
			ImEx:     imexSvc,
			Channel:  channelSvc,
			Resource: resourceSvc,
			Project:  projectSvc,
			Group:    groupSvc,
			Arc:      arcSvc,
		}))
		tree, _ := MustSucceed2(copier.Export(ctx, db, p.Key, nil))
		files := make(zip.Files, len(tree))
		for _, f := range tree {
			if f.Text != nil {
				files[f.Path] = []byte(*f.Text)
				continue
			}
			files[f.Path] = MustSucceed(json.Marshal(f.Envelope))
		}
		return files
	}
	everything := func(access.Action, resource.ID) bool { return true }
	// load imports files on the transaction of the spec, for a person who can retrieve
	// what readable allows.
	load := func(
		ctx SpecContext, files zip.Files, readable func(resource.ID) bool,
	) project.Project {
		GinkgoHelper()
		b := MustSucceed(svc.Decode(ctx, files, "Stand.zip", readable, everything))
		b.RenameIfTaken = true
		tx = DeferClose(db.OpenTx())
		return MustSucceed(svc.Import(ctx, tx, b))
	}
	// oneRack hides each rack but the test rack.
	oneRack := func(id resource.ID) bool {
		return id.Type != resource.TypeRack || id == testRack.ResourceID()
	}
	statusesOf := func(ctx SpecContext, name string) []status.Status[any] {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, tx)).To(Succeed())
		var out []status.Status[any]
		for _, st := range all {
			if st.Name == name {
				out = append(out, st)
			}
		}
		return out
	}

	It("Should make a new project, with the task of its Arc on the only rack", func(
		ctx SpecContext,
	) {
		proj := load(ctx, stand(ctx), oneRack)
		Expect(proj.Name).To(Equal("Stand 3 (1)"))
		Expect(statusesOf(ctx, proj.Name)).To(BeEmpty())
		var tasks []task.Task
		Expect(taskSvc.NewRetrieve().
			Where(task.MatchNames("interlock")).
			Entries(&tasks).
			Exec(ctx, tx)).To(Succeed())
		Expect(tasks).To(HaveLen(2))
		Expect(tasks).To(HaveEach(HaveField("Rack", HaveValue(Equal(testRack.Key)))))
	})

	It("Should tell the Arcs that got no task because there are several racks", func(
		ctx SpecContext,
	) {
		proj := load(ctx, stand(ctx), readAll)
		Expect(statusesOf(ctx, proj.Name)).To(ConsistOf(SatisfyAll(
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
		files := stand(ctx)
		changed := strings.Replace(string(files[colors]), "#ff0000", "#00ff00", 1)
		Expect(changed).ToNot(Equal(string(files[colors])))
		files[colors] = []byte(changed)
		proj := load(ctx, files, oneRack)
		Expect(statusesOf(ctx, proj.Name)).To(ConsistOf(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Imported with the shared items of this Core"),
			HaveField("Description", ContainSubstring("- `"+colors+"`")),
		)))
	})

	It("Should list the record that a link names and this Core lacks", func(
		ctx SpecContext,
	) {
		files := stand(ctx)
		const view = "projects/stand 3/panels/operations.json"
		var body map[string]any
		Expect(json.Unmarshal(files[view], &body)).To(Succeed())
		body["root"] = map[string]any{
			"variant": "leaf",
			"tabs": []any{map[string]any{
				"variant": "resource", "key": uuid.New(), "resource": map[string]any{
					"type": "log", "path": "Feed.Pressure",
				},
			}},
		}
		files[view] = MustSucceed(json.Marshal(body))
		proj := load(ctx, files, oneRack)
		Expect(statusesOf(ctx, proj.Name)).To(ConsistOf(HaveField(
			"Description",
			ContainSubstring("- log `Feed.Pressure`, in `"+view+"` at `root."),
		)))
	})

	It("Should refuse a tree of a newer format", func(ctx SpecContext) {
		files := stand(ctx)
		files["synnax.json"] = []byte(`{"format":99}`)
		Expect(svc.Decode(ctx, files, "Stand.zip", readAll, everything)).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("synnax.json")),
			))
	})
})
