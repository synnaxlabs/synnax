// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		db   *gorp.DB
		svc  *enumeration.Service
		tx   gorp.Tx
		proj project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		MustOpen(color.OpenService(ctx, color.ServiceConfig{
			DB: db, Group: channeltestutil.OpenGroups(ctx, db),
		}))
		svc = MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: "Fridge"}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
	})
	retrieve := func(ctx SpecContext, id resource.ID) enumeration.Enumeration {
		GinkgoHelper()
		var e enumeration.Enumeration
		Expect(svc.NewRetrieve().
			Where(enumeration.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&e).
			Exec(ctx, tx)).To(Succeed())
		return e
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
	const vent = `{"version":1,"type":"enumeration","name":"Vent","entries":[
		{"key":"open","value":1,"name":"Open"},
		{"key":"closed","value":0,"name":"Closed"}
	]}`

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeEnumeration))
		Expect(svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeEnumeration),
			HaveField("Version", versions.Latest),
			HaveField("Updates", true),
		))
	})

	It("Should import the enumeration of an export and keep its entry keys", func(
		ctx SpecContext,
	) {
		first := MustSucceed(importOne(ctx, read(vent), imex.ImportOptions{}))
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, first)))
		id := MustSucceed(importOne(ctx, env, imex.ImportOptions{RenameIfTaken: true}))
		Expect(id).ToNot(Equal(first))
		got := retrieve(ctx, id)
		Expect(got.Name).To(Equal("Vent (1)"))
		Expect(got.Entries).To(Equal(retrieve(ctx, first).Entries))
		Expect(got.Entries[0].Key).To(Equal("open"))
	})

	DescribeTable("Should place the enumeration of a file",
		func(ctx SpecContext, tree bool, want func() *project.Key) {
			id := MustSucceed(importOne(ctx, read(vent), imex.ImportOptions{
				Parent: proj.ResourceID(), Tree: tree,
			}))
			Expect(retrieve(ctx, id).Project).To(Equal(want()))
		},
		Entry("of a tree in the project of its folder", true,
			func() *project.Key { return &proj.Key }),
		Entry("of no tree as global", false,
			func() *project.Key { return nil }),
	)

	It("Should update the record of the options and keep its key and handle", func(
		ctx SpecContext,
	) {
		id := MustSucceed(importOne(ctx, read(vent), imex.ImportOptions{}))
		made := retrieve(ctx, id).Handle
		Expect(made).ToNot(BeEmpty())
		Expect(importOne(ctx, read(
			`{"version":1,"type":"enumeration","name":"Purge","entries":[
				{"key":"open","value":1,"name":"Open"}
			]}`,
		), imex.ImportOptions{Record: &id})).To(Equal(id))
		got := retrieve(ctx, id)
		Expect(got.Entries).To(HaveLen(1))
		Expect(got.Handle).To(Equal(made))
	})

	It("Should drop a named color that the Core does not hold", func(ctx SpecContext) {
		id := MustSucceed(importOne(ctx, read(
			`{"version":1,"type":"enumeration","name":"Vent","entries":[
				{"key":"open","value":1,"name":"Open","color":
					{"type":"named","key":"`+uuid.New().String()+`"}}
			]}`,
		), imex.ImportOptions{}))
		Expect(retrieve(ctx, id).Entries[0].Color).To(BeNil())
	})

	It("Should refuse to move a built-in enumeration into a project", func(
		ctx SpecContext,
	) {
		builtins := svc.Format("").Builtins
		Expect(builtins).ToNot(BeEmpty())
		var id resource.ID
		for _, key := range builtins {
			id = resource.ID{Type: resource.TypeEnumeration, Key: key}
			break
		}
		Expect(importOne(ctx, read(vent), imex.ImportOptions{
			Record: &id, Parent: proj.ResourceID(), Tree: true,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot move built-in enumeration")),
		))
	})

	DescribeTable("Should refuse a file",
		func(ctx SpecContext, text, message string) {
			Expect(importOne(ctx, read(text), imex.ImportOptions{})).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry("with no entries",
			`{"version":1,"type":"enumeration","name":"Vent"}`, "entries"),
		Entry("of a newer version",
			`{"version":99,"type":"enumeration","name":"Vent","entries":[]}`,
			"and the file has version 99"),
	)
})
