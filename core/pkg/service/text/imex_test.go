// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/synnax/pkg/service/text/versions"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		db   *gorp.DB
		svc  *text.Service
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
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: "Fridge"}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
	})
	retrieve := func(ctx SpecContext, id resource.ID) text.Style {
		GinkgoHelper()
		var s text.Style
		Expect(svc.NewRetrieve().
			Where(text.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	read := func(content string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(content), &env)).To(Succeed())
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
	const banner = `{"version":0,"type":"text_style","name":"Banner","size":24,
		"weight":700}`

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeTextStyle))
		Expect(svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		format := svc.Format("")
		Expect(format.Type).To(Equal(resource.TypeTextStyle))
		Expect(format.Version).To(Equal(versions.Latest))
		Expect(format.Builtins).To(HaveLen(len(text.Builtins())))
		for _, s := range text.Builtins() {
			Expect(format.Builtins).To(HaveKeyWithValue(s.Name, s.Key.String()))
		}
	})

	It("Should import the text style of an export", func(ctx SpecContext) {
		first := MustSucceed(importOne(ctx, read(banner), imex.ImportOptions{}))
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, first)))
		id := MustSucceed(importOne(ctx, env, imex.ImportOptions{RenameIfTaken: true}))
		Expect(id).ToNot(Equal(first))
		Expect(retrieve(ctx, id)).To(SatisfyAll(
			HaveField("Name", "Banner (1)"),
			HaveField("Size", BeEquivalentTo(24)),
			HaveField("Weight", BeEquivalentTo(700)),
		))
	})

	It("Should return not found for the export of a text style that is gone", func(
		ctx SpecContext,
	) {
		Expect(svc.Export(ctx, tx, text.ResourceID(uuid.New()))).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should lift a file to what an export writes", func(ctx SpecContext) {
		id := MustSucceed(importOne(ctx, read(banner), imex.ImportOptions{}))
		Expect(MustSucceed(svc.Lift(ctx, read(banner))).Name).To(Equal("Banner"))
		lifted := MustSucceed(
			svc.Lift(ctx, WireRoundTrip(MustSucceed(svc.Export(ctx, tx, id)))),
		)
		Expect(WireRoundTrip(lifted)).
			To(Equal(WireRoundTrip(MustSucceed(svc.Export(ctx, tx, id)))))
	})

	DescribeTable("Should place the text style of a file",
		func(ctx SpecContext, tree bool, want func() *project.Key) {
			id := MustSucceed(importOne(ctx, read(banner), imex.ImportOptions{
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
		id := MustSucceed(importOne(ctx, read(banner), imex.ImportOptions{}))
		made := retrieve(ctx, id).Handle
		Expect(made).ToNot(BeEmpty())
		Expect(importOne(ctx, read(
			`{"version":0,"type":"text_style","name":"Caption","size":10,"weight":400}`,
		), imex.ImportOptions{Record: &id})).To(Equal(id))
		Expect(retrieve(ctx, id)).To(SatisfyAll(
			HaveField("Name", "Caption"),
			HaveField("Size", BeEquivalentTo(10)),
			HaveField("Handle", made),
		))
	})

	It("Should return not found for an update of a text style that is gone", func(
		ctx SpecContext,
	) {
		gone := text.ResourceID(uuid.New())
		Expect(importOne(ctx, read(banner), imex.ImportOptions{Record: &gone})).
			Error().To(MatchError(query.ErrNotFound))
	})

	It("Should drop a named color that the Core does not hold", func(ctx SpecContext) {
		id := MustSucceed(importOne(ctx, read(
			`{"version":0,"type":"text_style","name":"Banner","size":24,"weight":700,
				"color":{"type":"named","key":"`+uuid.New().String()+`"}}`,
		), imex.ImportOptions{}))
		Expect(retrieve(ctx, id).Color).To(BeNil())
	})

	It("Should refuse to move a built-in text style into a project", func(
		ctx SpecContext,
	) {
		id := text.BuiltinIDs()[0]
		Expect(importOne(ctx, read(banner), imex.ImportOptions{
			Record: &id, Parent: proj.ResourceID(), Tree: true,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot move built-in text style")),
		))
	})

	It("Should refuse an update that gives a text style no size", func(
		ctx SpecContext,
	) {
		id := MustSucceed(importOne(ctx, read(banner), imex.ImportOptions{}))
		Expect(importOne(ctx, read(
			`{"version":0,"type":"text_style","name":"Banner","size":0,"weight":700}`,
		), imex.ImportOptions{Record: &id})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("size")),
		))
	})
})
