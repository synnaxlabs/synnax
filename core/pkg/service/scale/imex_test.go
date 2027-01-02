// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/scale/versions"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		svc  *scale.Service
		tx   gorp.Tx
		proj project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: "Fridge"}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
	})
	retrieve := func(ctx SpecContext, id resource.ID) scale.Scale {
		GinkgoHelper()
		var s scale.Scale
		Expect(svc.NewRetrieve().
			Where(scale.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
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
	const pt104 = `{"version":0,"type":"scale","name":"PT-104","raw_unit":"V",
		"scaled_unit":"psi","curve":{"type":"map",
			"raw":{"lower":0.5,"upper":4.5},"scaled":{"lower":0,"upper":500}},
		"serial_number":"88213","calibrated":"2026-01-01","due":"2027-01-01"}`

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeScale))
		Expect(svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeScale),
			HaveField("Version", versions.Latest),
		))
	})

	It("Should write the file that it read, with no key and no project", func(
		ctx SpecContext,
	) {
		id := MustSucceed(importOne(ctx, read(pt104), imex.ImportOptions{
			Parent: proj.ResourceID(), Tree: true,
		}))
		Expect(retrieve(ctx, id)).To(SatisfyAll(
			HaveField("Project", HaveValue(Equal(proj.Key))),
			HaveField("Calibrated", HaveValue(Equal(telem.TimeStamp(20454*telem.Day)))),
			HaveField("Due", HaveValue(Equal(telem.TimeStamp(20819*telem.Day)))),
		))
		env := MustSucceed(svc.Export(ctx, tx, id))
		Expect(json.Marshal(env)).To(MatchJSON(pt104))
	})

	It("Should import the scale of an export as a new record", func(ctx SpecContext) {
		first := MustSucceed(importOne(ctx, read(pt104), imex.ImportOptions{}))
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, first)))
		id := MustSucceed(importOne(ctx, env, imex.ImportOptions{RenameIfTaken: true}))
		Expect(id).ToNot(Equal(first))
		expected := retrieve(ctx, first)
		expected.Key, expected.Name = MustSucceed(uuid.Parse(id.Key)), "PT-104 (1)"
		expected.Handle = "pt_104_2"
		Expect(retrieve(ctx, id)).To(Equal(expected))
	})

	It("Should leave out a date that the scale does not have", func(ctx SpecContext) {
		const text = `{"version":0,"type":"scale","name":"TC-12","raw_unit":"",
			"scaled_unit":"K","curve":{"type":"linear","slope":1,"offset":273.15},
			"serial_number":""}`
		id := MustSucceed(importOne(ctx, read(text), imex.ImportOptions{}))
		Expect(retrieve(ctx, id)).To(SatisfyAll(
			HaveField("Calibrated", BeNil()), HaveField("Due", BeNil()),
		))
		Expect(json.Marshal(MustSucceed(svc.Export(ctx, tx, id)))).To(MatchJSON(text))
	})

	It("Should lift a file to the form that an export writes", func(ctx SpecContext) {
		env := MustSucceed(svc.Lift(ctx, read(pt104)))
		Expect(json.Marshal(env)).To(MatchJSON(pt104))
	})

	It("Should refuse to export a scale that the Core does not hold", func(
		ctx SpecContext,
	) {
		Expect(svc.Export(ctx, tx, scale.ResourceID(uuid.New()))).Error().
			To(MatchError(query.ErrNotFound))
	})

	DescribeTable("Should place the scale of a file",
		func(ctx SpecContext, tree bool, want func() *project.Key) {
			id := MustSucceed(importOne(ctx, read(pt104), imex.ImportOptions{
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
		id := MustSucceed(importOne(ctx, read(pt104), imex.ImportOptions{}))
		made := retrieve(ctx, id).Handle
		Expect(made).ToNot(BeEmpty())
		Expect(importOne(ctx, read(
			`{"version":0,"type":"scale","name":"PT-105",
				"curve":{"type":"linear","slope":125,"offset":0}}`,
		), imex.ImportOptions{Record: &id})).To(Equal(id))
		Expect(retrieve(ctx, id)).To(Equal(scale.Scale{
			Key:    MustSucceed(uuid.Parse(id.Key)),
			Name:   "PT-105",
			Handle: made,
			Curve:  curve.Curve{Variant: curve.LinearCurve{Slope: 125}},
		}))
	})

	It("Should refuse an update of a scale that the Core does not hold", func(
		ctx SpecContext,
	) {
		id := scale.ResourceID(uuid.New())
		Expect(importOne(ctx, read(pt104), imex.ImportOptions{Record: &id})).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should refuse an update that takes the name of another scale", func(
		ctx SpecContext,
	) {
		MustSucceed(importOne(ctx, read(pt104), imex.ImportOptions{}))
		other := scale.Scale{Name: "TC-12", Curve: line}
		Expect(createOne(ctx, svc.NewWriter(tx), &other)).To(Succeed())
		id := scale.ResourceID(other.Key)
		Expect(importOne(ctx, read(pt104), imex.ImportOptions{Record: &id})).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("a scale named PT-104 already exists")),
			))
	})

	DescribeTable("Should refuse a file",
		func(ctx SpecContext, text, message string) {
			Expect(
				importOne(ctx, read(text), imex.ImportOptions{}),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
		},
		Entry("with no curve",
			`{"version":0,"type":"scale","name":"PT-104"}`, `no "curve" field`),
		Entry("of a newer version",
			`{"version":99,"type":"scale","name":"PT-104","curve":{"type":"linear"}}`,
			"and the file has version 99"),
		Entry("with a date that is not a day",
			`{"version":0,"type":"scale","name":"PT-104","due":"2026-02-30",
				"curve":{"type":"linear","slope":1}}`,
			"due: must be a day"),
	)
})
