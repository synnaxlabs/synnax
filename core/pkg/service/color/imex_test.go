// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package color_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/color/versions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		db       *gorp.DB
		groups   *group.Service
		projects *project.Service
		svc      *color.Service
		tx       gorp.Tx
		proj     project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups = channeltestutil.OpenGroups(ctx, db)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		svc = MustOpen(color.OpenService(ctx, color.ServiceConfig{
			DB: db, Group: groups,
		}))
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: "Fridge"}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
	})
	retrieve := func(ctx SpecContext, id resource.ID) color.Named {
		GinkgoHelper()
		var n color.Named
		Expect(svc.NewRetrieve().
			Where(color.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&n).
			Exec(ctx, tx)).To(Succeed())
		return n
	}
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}
	importOne := func(
		ctx SpecContext,
		env imex.Envelope,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		write, err := svc.Decode(ctx, env)
		if err != nil {
			return resource.ID{}, err
		}
		return write(ctx, tx, opts)
	}
	const trip = `{"version":1,"type":"color","name":"Trip","light":"#ff0000"}`

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeColor))
		Expect(svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeColor),
			HaveField("Version", versions.Latest),
			HaveField("Updates", true),
		))
	})

	It("Should name each built-in color in its form", func() {
		format := svc.Format("")
		Expect(format.List).To(Equal("colors"))
		Expect(format.Builtins).ToNot(BeEmpty())
		for _, key := range format.Builtins {
			MustSucceed(uuid.Parse(key))
		}
	})

	It("Should import the color of an export under a new key", func(ctx SpecContext) {
		n := color.Named{
			Name:  "Trip",
			Light: MustSucceed(xcolor.Parse("#ff0000")),
			Dark:  new(MustSucceed(xcolor.Parse("#aa0000"))),
		}
		Expect(svc.NewWriter(tx).Create(ctx, &n)).To(Succeed())
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, color.ResourceID(n.Key))))
		id := MustSucceed(importOne(ctx, env, imex.ImportOptions{RenameIfTaken: true}))
		got := retrieve(ctx, id)
		Expect(got.Key).ToNot(Equal(n.Key))
		Expect(got.Name).To(Equal("Trip (1)"))
		Expect(got.Light).To(Equal(n.Light))
		Expect(got.Dark).To(Equal(n.Dark))
	})

	DescribeTable("Should place the color of a file",
		func(ctx SpecContext, tree bool, want func() *project.Key) {
			id := MustSucceed(importOne(ctx, read(trip), imex.ImportOptions{
				Parent: proj.ResourceID(), Tree: tree,
			}))
			Expect(retrieve(ctx, id).Project).To(Equal(want()))
		},
		Entry("of a tree in the project of its folder", true,
			func() *project.Key { return &proj.Key }),
		Entry("of no tree as global", false,
			func() *project.Key { return nil }),
	)

	It("Should place the color of a file in the project of its group", func(
		ctx SpecContext,
	) {
		g := group.Group{
			Name:   "Alarms",
			Scope:  resource.TypeColor,
			Parent: new(proj.ResourceID()),
		}
		Expect(groups.NewWriter(tx).Create(ctx, &g)).To(Succeed())
		id := MustSucceed(importOne(ctx, read(trip), imex.ImportOptions{
			Group: &g.Key,
		}))
		got := retrieve(ctx, id)
		Expect(got.Group).To(Equal(&g.Key))
		Expect(got.Project).To(Equal(&proj.Key))
	})

	It("Should update the record of the options and keep its key and handle", func(
		ctx SpecContext,
	) {
		id := MustSucceed(importOne(ctx, read(trip), imex.ImportOptions{}))
		made := retrieve(ctx, id).Handle
		Expect(made).ToNot(BeEmpty())
		Expect(importOne(ctx, read(
			`{"version":1,"type":"color","name":"Abort","light":"#00ff00"}`,
		), imex.ImportOptions{Record: &id})).To(Equal(id))
		got := retrieve(ctx, id)
		Expect(got.Light).To(Equal(MustSucceed(xcolor.Parse("#00ff00"))))
		Expect(got.Handle).To(Equal(made))
	})

	It("Should refuse to move a built-in color into a project", func(
		ctx SpecContext,
	) {
		var id resource.ID
		for _, key := range svc.Format("").Builtins {
			id = resource.ID{Type: resource.TypeColor, Key: key}
			break
		}
		Expect(importOne(ctx, read(trip), imex.ImportOptions{
			Record: &id, Parent: proj.ResourceID(), Tree: true,
		})).Error().To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should refuse a file",
		func(ctx SpecContext, text, message string) {
			Expect(importOne(ctx, read(text), imex.ImportOptions{})).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry("with no light color",
			`{"version":1,"type":"color","name":"Trip"}`, "light"),
		Entry("of a newer version",
			`{"version":99,"type":"color","name":"Trip","light":"#ff0000"}`,
			"and the file has version 99"),
	)
})
