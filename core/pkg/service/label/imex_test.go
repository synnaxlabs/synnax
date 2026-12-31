// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package label_test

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
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/label/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		db  *gorp.DB
		svc *label.Service
		tx  gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(color.OpenService(ctx, color.ServiceConfig{
			DB: db, Group: channeltestutil.OpenGroups(ctx, db),
		}))
		svc = MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
	})
	create := func(ctx SpecContext, name string) label.Label {
		GinkgoHelper()
		l := label.Label{Name: name, Color: fixed("#ff0000")}
		Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
		return l
	}
	retrieve := func(ctx SpecContext, id resource.ID) label.Label {
		GinkgoHelper()
		var l label.Label
		Expect(svc.NewRetrieve().
			Where(label.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&l).
			Exec(ctx, tx)).To(Succeed())
		return l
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

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeLabel))
		Expect(svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeLabel),
			HaveField("Version", versions.Latest),
			HaveField("Updates", true),
		))
	})

	It("Should import the label of an export under a new key", func(
		ctx SpecContext,
	) {
		l := create(ctx, "Critical")
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, label.ResourceID(l.Key))))
		Expect(svc.NewWriter(tx).Delete(ctx, l.Key)).To(Succeed())
		id := MustSucceed(importOne(ctx, env, imex.ImportOptions{}))
		got := retrieve(ctx, id)
		Expect(got.Key).ToNot(Equal(l.Key))
		Expect(got.Name).To(Equal("Critical"))
		Expect(got.Color).To(Equal(l.Color))
	})

	It("Should update the record of the options and keep its key", func(
		ctx SpecContext,
	) {
		l := create(ctx, "Critical")
		env := MustSucceed(svc.Export(ctx, tx, label.ResourceID(l.Key)))
		env = WireRoundTrip(env)
		env.Name = "Minor"
		id := label.ResourceID(l.Key)
		Expect(importOne(ctx, env, imex.ImportOptions{Record: &id})).To(Equal(id))
		Expect(retrieve(ctx, id).Name).To(Equal("Minor"))
	})

	It("Should refuse an update that takes the name of another label", func(
		ctx SpecContext,
	) {
		create(ctx, "Critical")
		l := create(ctx, "Minor")
		id := label.ResourceID(l.Key)
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, id)))
		env.Name = "Critical"
		Expect(importOne(ctx, env, imex.ImportOptions{Record: &id})).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should return not found for a record that does not exist", func(
		ctx SpecContext,
	) {
		l := create(ctx, "Critical")
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, label.ResourceID(l.Key))))
		id := label.ResourceID(uuid.New())
		Expect(importOne(ctx, env, imex.ImportOptions{Record: &id})).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should give a free name to a copy when the options ask for one", func(
		ctx SpecContext,
	) {
		l := create(ctx, "Critical")
		env := WireRoundTrip(MustSucceed(svc.Export(ctx, tx, label.ResourceID(l.Key))))
		id := MustSucceed(importOne(ctx, env, imex.ImportOptions{RenameIfTaken: true}))
		Expect(retrieve(ctx, id).Name).To(Equal("Critical (1)"))
	})

	It("Should refuse a named color that the Core does not hold", func(
		ctx SpecContext,
	) {
		env := imex.Envelope{
			Version: versions.Latest, Type: "label", Name: "Critical",
		}
		Expect(env.Encode(label.Label{
			Name:  "Critical",
			Color: color.Ref{Variant: color.NamedRef{Key: uuid.New()}},
		})).To(Succeed())
		Expect(importOne(ctx, WireRoundTrip(env), imex.ImportOptions{})).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(MatchRegexp("color.key: color .+ does not exist")),
			))
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		var env imex.Envelope
		Expect(json.Unmarshal(
			[]byte(`{"version":99,"type":"label","name":"Critical"}`), &env,
		)).To(Succeed())
		Expect(svc.Decode(ctx, env)).Error().To(
			MatchError(ContainSubstring("and the file has version 99")),
		)
	})
})
