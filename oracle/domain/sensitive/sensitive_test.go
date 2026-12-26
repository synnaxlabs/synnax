// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sensitive_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/domain/sensitive"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
)

const schema = `
	Login struct {
		username string
		password string { @sensitive }
	}
	Named struct { name string }

	Child struct extends Login {}
	Dropped struct extends Login { -password }
	Listed struct { logins Login[] }
	Mapped struct { logins map<string, Login> }
	Alias = Login
	Aliased struct { login Alias }

	Box struct<T> { value T }
	Boxed struct { login Box<Login> }
	BoxedName struct { name Box<Named> }
	Bound struct<T extends Login> { value T }
	Defaulted struct<T extends Named = Login> { value T }

	Auth union on method {
		none {}
		login Login
	}
	Extended union on method extends Login {
		none {}
	}
	Plain union on method {
		none {}
		named Named
	}

	Clean struct { child Clean? named Named }
	Tree struct {
		child Tree?
		login Login
	}
`

var _ = Describe("Sensitive", func() {
	var table *resolution.Table
	BeforeEach(func() {
		resolved, diag := Analyze(schema, "x", NewMockFileLoader())
		Expect(diag).To(HaveNoDiagnostics())
		table = resolved
	})

	It("Should find the mark on a field", func() {
		form := resolution.MustForm[resolution.StructForm](table.MustGet("x.Login"))
		Expect(sensitive.IsField(form.Fields[0])).To(BeFalse())
		Expect(sensitive.IsField(form.Fields[1])).To(BeTrue())
	})

	DescribeTable("Should report whether a type contains a sensitive field",
		func(name string, want bool) {
			Expect(sensitive.InType(table.MustGet("x."+name), table)).To(Equal(want))
			ref := resolution.TypeRef{Name: "x." + name}
			Expect(sensitive.InRef(ref, table)).To(Equal(want))
			fields := []resolution.Field{{Name: "f", Type: ref}}
			Expect(sensitive.InFields(fields, table)).To(Equal(want))
		},
		Entry("a struct with a marked field", "Login", true),
		Entry("a struct with no marked field", "Named", false),
		Entry("a child struct", "Child", true),
		Entry("a child struct that drops the field", "Dropped", true),
		Entry("a list", "Listed", true),
		Entry("a map", "Mapped", true),
		Entry("an alias", "Alias", true),
		Entry("a field of an alias", "Aliased", true),
		Entry("a generic struct", "Box", false),
		Entry("a type argument", "Boxed", true),
		Entry("a type argument with no marked field", "BoxedName", false),
		Entry("the constraint of a type parameter", "Bound", true),
		Entry("the default of a type parameter", "Defaulted", true),
		Entry("a union variant", "Auth", true),
		Entry("the base of a union", "Extended", true),
		Entry("a union with no marked field", "Plain", false),
		Entry("a recursive struct with no marked field", "Clean", false),
		Entry("a recursive struct", "Tree", true),
	)
})
