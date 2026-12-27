// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package query_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/query"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("@ref same", func() {
	var (
		loader *MockFileLoader
		p      *query.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = query.New(query.DefaultOptions())
		loader.Add("schemas/rack", `
			@go output "core/pkg/service/rack"

			Key = uint32

			Rack struct {
				key Key {
					@key
				}
				@resource type "rack"
			}
		`)
		loader.Add("schemas/resource", `
			@go output "core/pkg/service/resource"

			Type = string

			ID struct {
				type Type
				key  string
			}
		`)
		loader.Add("schemas/secret", `
			import "schemas/rack"

			@go output "core/pkg/service/secret"

			Key = uuid

			Base struct {
				key  Key {
					@key
				}
				name string
			}

			Secret union on source extends Base {
				stored {
					value string
				}
				file {
					filename string
					rack     rack.Key
					spare    rack.Key?
				}
				@resource type "secret"
			}
		`)
		loader.Add("schemas/tag", `
			import "schemas/rack"

			@go output "core/pkg/service/tag"

			Key = uuid

			Base struct {
				key Key {
					@key
				}
			}

			Tag union on source extends Base {
				file {
					rack rack.Key
				}
				@resource type "tag"
			}
		`)
	})

	// broker returns the schema of a broker with fields, beside types. Its retrieve
	// domain holds the expressions of retrieve. Its other_ fields use each import,
	// since a schema cannot have an unused one.
	broker := func(retrieve, types, fields string) string {
		return `
			import "schemas/rack"
			import "schemas/resource"
			import "schemas/secret"
			import "schemas/tag"

			@go output "core/pkg/service/broker"

			Key = uuid

			` + types + `

			Broker struct {
				key          Key {
					@key
				}
				other_rack   rack.Key?
				other_id     resource.ID?
				other_secret secret.Key?
				other_tag    tag.Key?
				` + fields + `
				@resource type "broker"
				@retrieve ` + retrieve + `
			}
		`
	}
	generate := func(schema string) *ContentExpectation {
		GinkgoHelper()
		return ExpectContent(
			MustGenerate(schema, "broker", loader, p),
			"retrieve.gen.go",
		)
	}
	const password = `
		password secret.Key? {
			@ref kind      use
			@ref on_delete restrict
			@ref same      rack
		}
	`

	It("Should compare the field of the target with the field of the entry", func() {
		generate(broker("", "", "rack rack.Key\n"+password)).
			ToPreserveOrder(
				`Name:     "password",`,
				"Check: func(",
				"ctx context.Context,",
				"tx gorp.Tx,",
				"e *Broker,",
				"t secret.Key,",
				") error {",
				"var target secret.Secret",
				"gorp.NewRetrieve[secret.Key, *secret.Secret]().",
				"Where(gorp.MatchKeys[secret.Key, *secret.Secret](t)),",
				"&target,",
				"if v, ok := target.Variant.(secret.FileSecret); ok && v.Rack != e.Rack {",
				"validate.ErrValidation,",
				`"secret %q is a file of rack %v, not of rack %v",`,
				"v.Name,",
				"v.Rack,",
				"e.Rack,",
				"return nil",
			).
			ToContain(
				"func newIndexes() indexes {",
				`"github.com/synnaxlabs/synnax/x/go/errors"`,
				`"github.com/synnaxlabs/synnax/x/go/validate"`,
			).
			ToNotContain("StoredSecret", "ownRack").
			ToBeValidGoSource()
	})

	It("Should check a reference below the top-level fields", func() {
		generate(broker("", `
			Auth union on type {
				none {}
				username {
					username string
					`+password+`
				}
			}
		`, "rack rack.Key\nauth Auth")).
			ToPreserveOrder(
				`Name:     "auth.password",`,
				"Check: func(",
				"v.Rack != e.Rack {",
			).
			ToBeValidGoSource()
	})

	It("Should read the field from the base of a union entry", func() {
		generate(`
			import "schemas/rack"
			import "schemas/secret"

			@go output "core/pkg/service/broker"

			Key = uuid

			Base struct {
				key  Key {
					@key
				}
				rack rack.Key
			}

			Broker union on type extends Base {
				open {}
				locked {
					` + password + `
				}
				@resource type "broker"
				@retrieve
			}
		`).
			ToContain("v.Rack != e.Base().Rack {").
			ToBeValidGoSource()
	})

	It("Should check nothing without the expression", func() {
		generate(broker("", "", `
			password secret.Key @ref kind use @ref on_delete restrict
		`)).ToNotContain("Check:", "x/go/errors", "x/go/validate")
	})

	Context("The entry does not have the field", func() {
		const doc = "// ownRack stands in for the rack field, which Broker does not have."

		It("Should take the value as one input of the indexes", func() {
			generate(broker("", "", password+`
				token secret.Key {
					@ref kind      use
					@ref on_delete restrict
					@ref same      rack
				}
			`)).
				ToContain(
					doc,
					"func newIndexes(ownRack rack.Key) indexes {",
					"ok && v.Rack != ownRack {",
				).
				ToBeValidGoSource()
		})

		It("Should take the value as an input of the references", func() {
			generate(broker("references", "", password)).
				ToContain(
					doc,
					"func brokerReferences(ownRack rack.Key) []gorp.Reference[Key, *Broker] {",
					"ok && v.Rack != ownRack {",
				).
				ToBeValidGoSource()
		})
	})

	DescribeTable("Should reject an invalid expression",
		func(types, fields, message string) {
			req := MustGenerateRequest(broker("", types, fields), "broker", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("with no field", "", `password secret.Key {
				@ref kind      use
				@ref on_delete restrict
				@ref same
			}`,
			"broker.Broker: @ref field password needs the name of a field for same"),
		Entry("with two fields", "", `password secret.Key {
				@ref kind      use
				@ref on_delete restrict
				@ref same      rack filename
			}`,
			"broker.Broker: @ref field password needs one value for same, not 2"),
		Entry(
			"on resource IDs",
			"",
			`password resource.ID {
				@ref kind      use
				@ref on_delete restrict
				@ref same      rack
				@ref types     secret
			}`,
			"broker.Broker: @ref field password needs the key type of one resource for "+
				"same",
		),
		Entry("on a weak reference", "", `password secret.Key {
				@ref kind      use
				@ref on_delete weak
				@ref same      rack
			}`,
			"broker.Broker: @ref field password cannot be weak for same"),
		Entry("to a struct", "", `cabinet rack.Key {
				@ref kind      use
				@ref on_delete restrict
				@ref same      key
			}`,
			"broker.Broker: @ref field cabinet needs a union with a name to have the "+
				"same key, not Rack"),
		Entry("to a union with no name", "", `rack rack.Key
			tag tag.Key {
				@ref kind      use
				@ref on_delete restrict
				@ref same      rack
			}`,
			"broker.Broker: @ref field tag needs a union with a name to have the same "+
				"rack, not Tag"),
		Entry(
			"naming a field that no variant of the target has",
			"",
			`
			password secret.Key {
				@ref kind      use
				@ref on_delete restrict
				@ref same      shelf
			}`,
			"broker.Broker: @ref field password names shelf for same, which no Secret has",
		),
		Entry(
			"naming an optional field of the entry",
			"",
			"rack rack.Key?\n"+password,
			"broker.Broker: @ref field password needs one required type of rack on both "+
				"records for same",
		),
		Entry(
			"naming a field of another type",
			"",
			"rack string\n"+password,
			"broker.Broker: @ref field password needs one required type of rack on both "+
				"records for same",
		),
		Entry(
			"naming an optional field of the target",
			"",
			`
			spare    rack.Key
			password secret.Key {
				@ref kind      use
				@ref on_delete restrict
				@ref same      spare
			}`,
			"broker.Broker: @ref field password needs one required type of spare on both "+
				"records for same",
		),
		Entry(
			"naming an optional field of the target that the entry does not have",
			"",
			`
			password secret.Key {
				@ref kind      use
				@ref on_delete restrict
				@ref same      spare
			}`,
			"broker.Broker: @ref field password needs one required type of spare on both "+
				"records for same",
		),
		Entry(
			"on one of two variants that hold a reference",
			`
			Auth union on type {
				username {
					`+password+`
				}
				token {
					password secret.Key? {
						@ref kind      use
						@ref on_delete restrict
					}
				}
			}`,
			"rack rack.Key\nauth Auth",
			"broker.Broker: @ref field auth.password declares different references in its "+
				"variants",
		),
	)
})
