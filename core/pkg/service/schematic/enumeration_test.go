// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Enumeration references", func() {
	var (
		used, other enumeration.Enumeration
		diagram     schematic.Schematic
	)
	createEnumeration := func(ctx SpecContext, name string) enumeration.Enumeration {
		GinkgoHelper()
		created := []enumeration.Enumeration{{Name: name, Project: &proj.Key}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumSvc.NewWriter(tx).CreateMany(ctx, created)
		})).To(Succeed())
		return created[0]
	}
	node := func(key string, cfg schematic.NodeConfigVariant) schematic.Node {
		return schematic.Node{
			Key:    key,
			Config: defaults.Fill(schematic.NodeConfig{Variant: cfg}),
		}
	}
	enumerationsOf := func(s schematic.Schematic) []*enumeration.Key {
		GinkgoHelper()
		keys := make([]*enumeration.Key, 0, len(s.Nodes))
		for _, n := range s.Nodes {
			switch cfg := n.Config.Variant.(type) {
			case schematic.ButtonNodeConfig:
				keys = append(keys, cfg.Enumeration)
			case schematic.SelectNodeConfig:
				keys = append(keys, cfg.Enumeration)
			case schematic.ReadoutNodeConfig:
				keys = append(keys, cfg.Enumeration)
			}
		}
		return keys
	}
	BeforeEach(func(ctx SpecContext) {
		used = createEnumeration(ctx, "Breaker")
		other = createEnumeration(ctx, "Vent")
		diagram = schematic.Schematic{
			Name:    "enumerations",
			Project: &proj.Key,
			Nodes: []schematic.Node{
				node("select", schematic.SelectNodeConfig{Enumeration: &used.Key}),
				node("indicator", schematic.ReadoutNodeConfig{
					Enumeration: &used.Key,
				}),
				node("button", schematic.ButtonNodeConfig{Enumeration: &used.Key}),
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &diagram)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Delete(ctx, diagram.Key); err != nil {
					return err
				}
				return enumSvc.NewWriter(tx).Delete(ctx, used.Key, other.Key)
			})).To(Succeed())
		})
	})

	It("Should list a schematic whose nodes use the enumeration", func(
		ctx SpecContext,
	) {
		Expect(enumSvc.Uses(ctx, db, used.Key)).To(ConsistOf(
			schematic.ResourceID(diagram.Key),
		))
		Expect(enumSvc.Uses(ctx, db, other.Key)).To(BeEmpty())
	})

	It("Should list once a schematic whose select and valve both use the enumeration",
		func(ctx SpecContext) {
			s := schematic.Schematic{
				Name:    "select and valve",
				Project: &proj.Key,
				Nodes: []schematic.Node{
					node("select", schematic.SelectNodeConfig{Enumeration: &other.Key}),
					node("valve", schematic.SymbolNodeConfig{
						Spec: builtinRef("valve"),
						States: []schematic.StateBinding{
							{Key: "active", Enumeration: &other.Key},
						},
					}),
				},
			}
			createSchematic(ctx, &s)
			Expect(enumSvc.Uses(ctx, db, other.Key)).
				To(Equal([]resource.ID{schematic.ResourceID(s.Key)}))
		},
	)

	DescribeTable(
		"Should list and hold an enumeration that one node uses",
		func(ctx SpecContext, config func(*enumeration.Key) schematic.NodeConfigVariant) {
			s := schematic.Schematic{
				Name:    "one node",
				Project: &proj.Key,
				Nodes:   []schematic.Node{node("only", config(&other.Key))},
			}
			createSchematic(ctx, &s)
			Expect(enumSvc.Uses(ctx, db, other.Key)).
				To(Equal([]resource.ID{schematic.ResourceID(s.Key)}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return enumSvc.NewWriter(tx).Delete(ctx, other.Key)
			})).To(MatchError(gorp.RestrictError{
				Target:    gorp.NewTarget("enumeration", other.Key),
				Holder:    gorp.NewTarget("schematic", s.Key),
				Reference: "nodes.config.enumeration",
			}))
		},
		Entry("a button", func(k *enumeration.Key) schematic.NodeConfigVariant {
			return schematic.ButtonNodeConfig{Enumeration: k}
		}),
		Entry("a select", func(k *enumeration.Key) schematic.NodeConfigVariant {
			return schematic.SelectNodeConfig{Enumeration: k}
		}),
		Entry("an indicator", func(k *enumeration.Key) schematic.NodeConfigVariant {
			return schematic.ReadoutNodeConfig{Enumeration: k}
		}),
	)

	It("Should move each node to the replacing enumeration", func(
		ctx SpecContext,
	) {
		rec := &Recorder[schematic.Key, schematic.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumSvc.NewWriter(tx).Replace(ctx, used.Key, other.Key)
		})).To(Succeed())
		var res schematic.Schematic
		Expect(svc.NewRetrieve().
			Where(schematic.MatchKeys(diagram.Key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		want := []*enumeration.Key{&other.Key, &other.Key, &other.Key}
		Expect(enumerationsOf(res)).To(Equal(want))
		seen := rec.Snapshot()
		Expect(seen).To(HaveLen(1))
		Expect(seen[0].Key).To(Equal(diagram.Key))
		Expect(seen[0].Actions).To(HaveLen(1))
		Expect(seen[0].Actions[0].Create).ToNot(BeNil())
		Expect(seen[0].Actions[0].Create.Schematic).To(Equal(res))
	})

	Describe("Import", func() {
		exportNaming := func(ctx SpecContext, key enumeration.Key) imex.Envelope {
			GinkgoHelper()
			s := schematic.Schematic{
				Name:    "exported",
				Project: &proj.Key,
				Nodes: []schematic.Node{
					node("select", schematic.SelectNodeConfig{Enumeration: &key}),
					node(
						"indicator",
						schematic.ReadoutNodeConfig{Enumeration: &key},
					),
					node("button", schematic.ButtonNodeConfig{Enumeration: &key}),
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
			return WireRoundTrip(env)
		}
		It("Should clear an enumeration that the Core lacks", func(
			ctx SpecContext,
		) {
			gone := createEnumeration(ctx, "Gone")
			env := exportNaming(ctx, gone.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return enumSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			res := importSchematic(ctx, env)
			Expect(enumerationsOf(res)).To(Equal([]*enumeration.Key{nil, nil, nil}))
		})

		It("Should keep an enumeration that the Core has", func(ctx SpecContext) {
			res := importSchematic(ctx, exportNaming(ctx, other.Key))
			want := []*enumeration.Key{&other.Key, &other.Key, &other.Key}
			Expect(enumerationsOf(res)).To(Equal(want))
		})
	})
})

// importSchematic imports env into the project and deletes the schematic when the spec
// ends.
func importSchematic(
	ctx SpecContext,
	env imex.Envelope,
) schematic.Schematic {
	GinkgoHelper()
	var res schematic.Schematic
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		id, err := imexSvc.Import(
			ctx, tx, env, imex.ImportOptions{
				Parent:        proj.ResourceID(),
				RenameIfTaken: true,
			},
		)
		if err != nil {
			return err
		}
		key, err := uuid.Parse(id.Key)
		if err != nil {
			return err
		}
		return svc.NewRetrieve().
			Where(schematic.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, tx)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, res.Key)
		})).To(Succeed())
	})
	return res
}
