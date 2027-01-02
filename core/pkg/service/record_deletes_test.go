// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Planned deletes of records", Ordered, func() {
	var (
		db      *gorp.DB
		l       *service.Layer
		records map[resource.Type][]resource.ID
		held    policy.Policy
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n := testutil.NewNode(ctx)
		db = n.DB
		// The first open marks the upgrades as done, so the next one reads the records
		// as they are.
		Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		stand := project.Project{Key: uuid.New(), Name: "Stand 3"}
		operator := role.Role{Key: uuid.New(), Name: "Operator"}
		held = policy.Policy{
			Key: uuid.New(), Name: "Read channels", Role: operator.Key,
			Objects: []resource.ID{{Type: resource.TypeChannel, Key: "1"}},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &stand)).
			To(Succeed())
		Expect(gorp.WrapWriter[role.Key, *role.Role](db).Set(ctx, &operator)).
			To(Succeed())
		Expect(gorp.WrapWriter[policy.Key, *policy.Policy](db).Set(ctx, &held)).
			To(Succeed())
		records = make(map[resource.Type][]resource.ID)
		add := func(ids []resource.ID) { records[ids[0].Type] = ids }
		add(
			storePair(
				ctx,
				db,
				func(k certificate.Key, name string) *certificate.Certificate {
					return &certificate.Certificate{
						Variant: certificate.FileCertificate{
							Base: certificate.Base{
								Key:  k,
								Name: name,
							},
							Path: "/etc/plant/cert.pem",
						},
					}
				},
			),
		)
		add(storePair(ctx, db, func(k color.Key, name string) *color.Named {
			return &color.Named{Key: k, Name: name, Light: xcolor.Color{A: 255}}
		}))
		add(
			storePair(
				ctx,
				db,
				func(k enumeration.Key, name string) *enumeration.Enumeration {
					return &enumeration.Enumeration{Key: k, Name: name}
				},
			),
		)
		add(storePair(ctx, db, func(k icd.Key, name string) *icd.ICD {
			return &icd.ICD{Key: k, Name: name}
		}))
		add(storePair(ctx, db, func(k label.Key, name string) *label.Label {
			return &label.Label{
				Key: k, Name: name,
				Color: color.Ref{Variant: color.FixedRef{Value: xcolor.Color{A: 255}}},
			}
		}))
		add(storePair(ctx, db, func(k lineplot.Key, name string) *lineplot.LinePlot {
			return new(defaults.Fill(lineplot.LinePlot{
				Key: k, Name: name, Project: &stand.Key,
			}))
		}))
		add(storePair(ctx, db, func(k log.Key, name string) *log.Log {
			return new(defaults.Fill(log.Log{Key: k, Name: name, Project: &stand.Key}))
		}))
		add(storePair(ctx, db, func(k panel.Key, name string) *panel.Panel {
			return new(defaults.Fill(panel.Panel{
				Key: k, Name: name, Project: &stand.Key,
			}))
		}))
		add(storePair(ctx, db, func(k policy.Key, name string) *policy.Policy {
			p := held
			p.Key, p.Name = k, name
			return &p
		}))
		add(storePair(ctx, db, func(k role.Key, name string) *role.Role {
			return &role.Role{Key: k, Name: name}
		}))
		add(storePair(ctx, db, func(k scale.Key, name string) *scale.Scale {
			return &scale.Scale{
				Key: k, Name: name,
				Curve: curve.Curve{Variant: curve.LinearCurve{Slope: 2}},
			}
		}))
		add(storePair(ctx, db, func(k schematic.Key, name string) *schematic.Schematic {
			return &schematic.Schematic{Key: k, Name: name, Project: &stand.Key}
		}))
		add(storePair(ctx, db, func(k symbol.Key, name string) *symbol.Symbol {
			return new(defaults.Fill(symbol.Symbol{
				Key: k, Name: name,
				Data: symbol.Spec{Drawing: symbol.Drawing{
					Variant: symbol.SVGDrawing{Markup: "<svg/>"},
				}},
			}))
		}))
		add(storePair(ctx, db, func(k secret.Key, name string) *secret.Secret {
			return &secret.Secret{Variant: secret.FileSecret{
				Base: secret.Base{Key: k, Name: name}, Filename: "password",
			}}
		}))
		add(storePair(ctx, db, func(k table.Key, name string) *table.Table {
			return new(defaults.Fill(table.Table{
				Key: k, Name: name, Project: &stand.Key,
			}))
		}))
		add(storePair(ctx, db, func(k text.Key, name string) *text.Style {
			return &text.Style{Key: k, Name: name, Size: 24, Weight: 700}
		}))
		add(storePair(ctx, db, func(k video.Key, name string) *video.Video {
			return &video.Video{Key: k, Name: name, Project: &stand.Key}
		}))
		l = MustOpenContext(layer.Open(ctx, n))
	})
	apply := func(ctx SpecContext, token string, ids ...resource.ID) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Impact.Apply(ctx, tx, ids, impact.ApplyOptions{Token: token})
			return err
		})
	}

	DescribeTable("Should delete the record that the plan names, and no other",
		func(ctx SpecContext, t resource.Type) {
			ids := records[t]
			Expect(ids).To(HaveLen(2))
			plan := MustSucceed(l.Impact.Plan(
				ctx, db, ids[:1], impact.PlanOptions{},
			))
			Expect(plan.Entries).To(BeEmpty())
			Expect(
				l.Resource.Names(ctx, db, ids),
			).To(Equal([]string{"First", "Second"}))
			Expect(apply(ctx, plan.Token, ids[0])).To(Succeed())
			Expect(l.Resource.Names(ctx, db, ids)).To(Equal([]string{"", "Second"}))
		},
		func(t resource.Type) string { return string(t) },
		Entry(nil, resource.TypeCertificate),
		Entry(nil, resource.TypeColor),
		Entry(nil, resource.TypeEnumeration),
		Entry(nil, resource.TypeICD),
		Entry(nil, resource.TypeLabel),
		Entry(nil, resource.TypeLineplot),
		Entry(nil, resource.TypeLog),
		Entry(nil, resource.TypePanel),
		Entry(nil, resource.TypePolicy),
		Entry(nil, resource.TypeRole),
		Entry(nil, resource.TypeScale),
		Entry(nil, resource.TypeSchematic),
		Entry(nil, resource.TypeSchematicSymbol),
		Entry(nil, resource.TypeSecret),
		Entry(nil, resource.TypeTable),
		Entry(nil, resource.TypeTextStyle),
		Entry(nil, resource.TypeVideo),
	)

	It("Should list the records that go with the deleted one", func(ctx SpecContext) {
		owner := role.ResourceID(held.Role)
		plan := MustSucceed(l.Impact.Plan(
			ctx, db, []resource.ID{owner}, impact.PlanOptions{},
		))
		Expect(plan.Entries).To(ContainElement(SatisfyAll(
			HaveField("Record", policy.ResourceID(held.Key)),
			HaveField("Effect", impact.EffectCascade),
		)))
		Expect(apply(ctx, plan.Token, owner)).To(Succeed())
		Expect(l.Resource.Names(
			ctx, db, []resource.ID{owner, policy.ResourceID(held.Key)},
		)).To(Equal([]string{"", ""}))
	})

	It("Should list the secret that goes with a deleted certificate", func(
		ctx SpecContext,
	) {
		pem, key := certtestutil.NewPair()
		plant := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: "Plant"}, Pem: pem,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Certificate.NewWriter(tx).Create(ctx, &plant, []byte(key))
		})).To(Succeed())
		owned := MustSucceed(l.Certificate.OwnedSecrets(ctx, db, plant.Base().Key))
		Expect(owned).To(HaveLen(1))
		ids := []resource.ID{plant.ResourceID(), secret.ResourceID(owned[0])}
		plan := MustSucceed(l.Impact.Plan(ctx, db, ids[:1], impact.PlanOptions{}))
		Expect(plan.Entries).To(ContainElement(SatisfyAll(
			HaveField("Record", ids[1]),
			HaveField("Effect", impact.EffectCascade),
		)))
		Expect(apply(ctx, plan.Token, ids[0])).To(Succeed())
		Expect(l.Resource.Names(ctx, db, ids)).To(Equal([]string{"", ""}))
	})

	It("Should refuse a key that is not a UUID", func(ctx SpecContext) {
		Expect(l.Impact.Plan(
			ctx,
			db,
			[]resource.ID{{Type: resource.TypeColor, Key: "red"}},
			impact.PlanOptions{},
		)).Error().To(MatchError(validate.ErrValidation))
	})
})

// storePair stores two records that build returns, named First and Second, past every
// check, and returns their IDs.
func storePair[E interface {
	gorp.Entry[uuid.UUID]
	ResourceID() resource.ID
}](
	ctx context.Context,
	db *gorp.DB,
	build func(k uuid.UUID, name string) E,
) []resource.ID {
	GinkgoHelper()
	first, second := build(uuid.New(), "First"), build(uuid.New(), "Second")
	Expect(gorp.WrapWriter[uuid.UUID, E](db).Set(ctx, first, second)).To(Succeed())
	return []resource.ID{first.ResourceID(), second.ResourceID()}
}
