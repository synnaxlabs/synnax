// Copyright 2027 Synnax Labs, Inc.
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

	// broker returns the schema of a broker with fields, beside types. Its other_
	// fields
	// use each import, since a schema cannot have an unused one.
	broker := func(types, fields string) string {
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
				@retrieve
			}
		`
	}
	const password = `
		password secret.Key? {
			@ref kind      use
			@ref on_delete restrict
			@ref same      rack
		}
	`

	DescribeTable("Should reject an invalid expression",
		func(types, fields, message string) {
			req := MustGenerateRequest(broker(types, fields), "broker", loader)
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
