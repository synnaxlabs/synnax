// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"reflect"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/types"
)

type customNamed struct{}

func (c customNamed) CustomTypeName() string { return "CustomName" }

// derefNamed reads its receiver in CustomTypeName, so a call on a nil *derefNamed
// panics.
type derefNamed struct{ name string }

func (d derefNamed) CustomTypeName() string { return "Deref" + d.name }

type (
	regularType struct{}
	yEndingType struct{}
)

type (
	box   struct{}
	class struct{}
	bus   struct{}
	catch struct{}
)

type namedType struct{}

var _ = Describe("Name", func() {
	Context("Name", func() {
		It("Should return the type name for a regular struct", func() {
			Expect(types.Name[regularType]()).To(Equal("regularType"))
		})

		It(
			"Should return the custom name for a type implementing CustomTypeName",
			func() {
				Expect(types.Name[customNamed]()).To(Equal("CustomName"))
			},
		)
		It("should work with slices", func() {
			Expect(types.Name[[]int]()).To(Equal("[]int"))
		})
		It("Should work with built-in types", func() {
			Expect(types.Name[string]()).To(Equal("string"))
			Expect(types.Name[int]()).To(Equal("int"))
		})
		DescribeTable(
			"Should return the name of the element type for a pointer",
			func(pointerName, valueName string) {
				Expect(pointerName).To(Equal(valueName))
			},
			Entry(
				"regular struct",
				types.Name[*regularType](),
				types.Name[regularType](),
			),
			Entry("custom name", types.Name[*customNamed](), types.Name[customNamed]()),
			Entry(
				"custom name with a dereferencing receiver",
				types.Name[*derefNamed](),
				types.Name[derefNamed](),
			),
			Entry("built-in type", types.Name[*int](), types.Name[int]()),
			Entry("unnamed type", types.Name[*[]int](), types.Name[[]int]()),
		)
	})

	Context("PluralName", func() {
		It("Should convert y endings to ies", func() {
			Expect(types.PluralName[yEndingType]()).To(Equal("yEndingTypes"))
		})

		It("Should add es to words ending in s, x, z", func() {
			Expect(types.PluralName[box]()).To(Equal("boxes"))
			Expect(types.PluralName[class]()).To(Equal("classes"))
			Expect(types.PluralName[bus]()).To(Equal("buses"))
		})

		It("Should add es to words ending in ch, sh", func() {
			Expect(types.PluralName[catch]()).To(Equal("catches"))
		})

		It("Should add s to regular words", func() {
			Expect(types.PluralName[regularType]()).To(Equal("regularTypes"))
		})

		It("Should work with custom named types", func() {
			Expect(types.PluralName[customNamed]()).To(Equal("CustomNames"))
		})

		It("Should work with built-in types", func() {
			Expect(types.PluralName[string]()).To(Equal("strings"))
			Expect(types.PluralName[int]()).To(Equal("ints"))
		})
	})

	Context("PackageName", func() {
		It("Should extract package name from custom types", func() {
			Expect(
				types.PackageName(reflect.TypeFor[namedType]()),
			).To(Equal("types_test"))
			Expect(
				types.PackageName(reflect.TypeFor[customNamed]()),
			).To(Equal("types_test"))
		})
	})
})
