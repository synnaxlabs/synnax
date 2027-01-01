// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/domain/imex"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

const source = `
LabelKey = uuid

Label struct {
	key LabelKey @key
	@resource type "label"
}

Log struct {
	key    uuid @key
	name   string
	secret string {
		@go imex omit
	}
	plain  string {
		@go marshal omit
	}
	sealed string {
		@go wire omit
	}
	group  LabelKey? {
		@ref on_delete detach
	}
	label  LabelKey? {
		@ref on_delete detach
		@ref kind      use
	}
	@go imex
}

Body struct {
	key uuid @key
	@go imex body
}

Hand struct {
	key uuid @key
	@go imex hand
}

Prepare struct {
	key uuid @key
	@go imex prepare
}

Schema struct {
	key uuid @key
	@go imex schema
}

Base struct {
	key    uuid @key
	parent LabelKey? {
		@ref on_delete detach
	}
}

Event union on type extends Base {
	info {}
	failure {
		owner LabelKey? {
			@ref on_delete detach
		}
	}
	@go imex
}
`

var _ = Describe("ImEx", func() {
	var table *resolution.Table
	BeforeEach(func() {
		table = MustGenerateRequest(source, "log", NewMockFileLoader()).Resolutions
	})

	typeOf := func(name string) resolution.Type {
		GinkgoHelper()
		return MustBeOK(table.Get("log." + name))
	}
	fieldOf := func(name string) resolution.Field {
		GinkgoHelper()
		form := resolution.MustForm[resolution.StructForm](typeOf("Log"))
		return MustBeOK(form.Field(name))
	}

	Describe("MarkerOf", func() {
		DescribeTable("Should read the mark of a type",
			func(name string, marker imex.Marker) {
				Expect(MustBeOK(imex.MarkerOf(typeOf(name)))).To(Equal(marker))
			},
			Entry("with a generated export", "Log", imex.Bare),
			Entry("that another resource exports", "Body", imex.Body),
			Entry("with a hand-written export", "Hand", imex.Hand),
			Entry("whose service changes the record first", "Prepare", imex.Prepare),
			Entry("with only a generated schema", "Schema", imex.Schema),
		)

		It("Should find no mark on a type with no file", func() {
			_, ok := imex.MarkerOf(typeOf("Label"))
			Expect(ok).To(BeFalse())
		})
	})

	DescribeTable("Omits", func(field string, omits bool) {
		Expect(imex.Omits(fieldOf(field))).To(Equal(omits))
	},
		Entry("Should report a field that stays in the Core", "secret", true),
		Entry("Should not report a field that the codec omits", "plain", false),
		Entry("Should not report a plain field", "name", false),
	)

	DescribeTable("Encoded", func(field string, encoded bool) {
		Expect(imex.Encoded(fieldOf(field))).To(Equal(encoded))
	},
		Entry("Should not report a field that the codec omits", "plain", false),
		Entry("Should not report a field that the JSON omits", "sealed", false),
		Entry("Should report a field that stays in the Core", "secret", true),
		Entry("Should report a plain field", "name", true),
	)

	DescribeTable(
		"Places",
		func(name string, places ...string) {
			Expect(imex.Places(typeOf(name), table)).To(Equal(places))
		},
		Entry("Should name each place of a record, and no use", "Log", "group"),
		Entry(
			"Should name the places in each variant once",
			"Event",
			"parent",
			"owner",
		),
	)
})
