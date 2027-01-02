// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ref_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/x/testutil"
)

// record returns a struct of the resource type name whose key has the type key.
func record(name, key string) resolution.Type {
	return resolution.Type{
		Name:          name,
		QualifiedName: name + ".Record",
		Form: resolution.StructForm{Fields: []resolution.Field{{
			Name:    "key",
			Type:    resolution.TypeRef{Name: key},
			Domains: map[string]resolution.Domain{"key": {Name: "key"}},
		}}},
		Domains: map[string]resolution.Domain{"resource": {
			Name: "resource",
			Expressions: []resolution.Expression{{
				Name: "type",
				Values: []resolution.ExpressionValue{{
					StringValue: name, Kind: resolution.ValueKindString,
				}},
			}},
		}},
	}
}

var _ = Describe("Targets", func() {
	var targets ref.Targets
	BeforeEach(func() {
		table := resolution.NewTable()
		for _, typ := range []resolution.Type{
			record("color", "color.Key"),
			record("label", "label.Key"),
			record("task", "shared.Key"),
			record("view", "shared.Key"),
		} {
			Expect(table.Add(typ)).To(Succeed())
		}
		targets = ref.NewTargets(table)
	})

	Describe("Of", func() {
		It("Should return the resource type of a key type", func() {
			f := field(expr("kind", "use"))
			Expect(targets.Of(f, resolution.TypeRef{Name: "color.Key"})).
				To(Equal([]string{"color"}))
		})

		It("Should return the types that a reference to IDs names", func() {
			f := field(expr("types", "color", "label"))
			Expect(targets.Of(f, resolution.TypeRef{Name: ref.IDType})).
				To(Equal([]string{"color", "label"}))
		})

		DescribeTable("Should say what is wrong with a reference",
			func(f resolution.Field, elem, msg string) {
				Expect(targets.Of(f, resolution.TypeRef{Name: elem})).Error().
					To(MatchError(msg))
			},
			Entry("to the key of no resource", field(expr("kind", "use")), "uuid",
				"needs the key type of a resource, not uuid"),
			Entry("to a key type of two resources", field(), "shared.Key",
				"has key type shared.Key, which identifies both task and view"),
			Entry("to IDs of no named type", field(), ref.IDType,
				"needs types to name the resource types it may reference"),
			Entry("to IDs of an unknown type", field(expr("types", "tank")), ref.IDType,
				"names unknown resource type tank"),
			Entry("that names types and holds a key", field(expr("types", "color")),
				"color.Key", "can name types only when it holds resource IDs"),
		)
	})

	Describe("Keyed", func() {
		It("Should return the resource type that a key type identifies", func() {
			Expect(MustBeOK(targets.Keyed("color.Key"))).To(Equal("color"))
		})

		It("Should return none for the key type of no resource", func() {
			_, ok := targets.Keyed("uuid")
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Record", func() {
		It("Should return the type of the entries of a resource type", func() {
			Expect(targets.Record("color").QualifiedName).To(Equal("color.Record"))
		})
	})
})
