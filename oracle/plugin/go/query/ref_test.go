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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/query"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("@ref", func() {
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
		loader.Add("schemas/label", `
			@go output "core/pkg/service/label"

			Key = uuid

			Label struct {
				key Key {
					@key
				}
				@resource type "label"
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
		loader.Add("schemas/swatch", `
			import "schemas/resource"

			@go output "core/pkg/service/swatch"

			Key = uuid

			Swatch struct {
				key   Key {
					@key
				}
				value string
				@resource type "swatch"
			}

			Ref union on type {
				named {
					key Key @ref on_delete inline @ref kind use
				}
				fixed {
					value string
				}
			}

			Spot union on type {
				named {
					key Key? @ref on_delete inline @ref kind use
				}
			}

			Pin union on type {
				named {
					key Key @ref on_delete inline @ref kind use
				}
			}

			Band union on type {
				owned {
					owner resource.ID {
						@ref on_delete inline
						@ref kind      use
						@ref types     swatch
					}
				}
			}
		`)
		loader.Add("schemas/gauge", `
			@go output "core/pkg/service/gauge"

			Key = uint16

			Gauge struct<T> {
				key   Key {
					@key
				}
				value T?
				@resource type "gauge"
			}

			Ref union on type {
				named {
					key Key @ref on_delete inline @ref kind use
				}
			}
		`)
	})

	device := func(fields string) string {
		return `
			import "schemas/rack"
			import "schemas/label"
			import "schemas/resource"

			@go output "core/pkg/service/device"

			Key = string

			Device struct {
				key Key {
					@key
				}
				home  rack.Key
				tag   label.Key?
				owned resource.ID?
				` + fields + `
				@resource type "device"
				@retrieve
			}
		`
	}

	It("Should refuse two referenced packages that share their name and their "+
		"parent's name", func() {
		loader.Add("schemas/one_bus", `
			@go output "core/pkg/service/one/bus"

			Key = uuid

			Bus struct {
				key Key {
					@key
				}
				@resource type "one_bus"
			}
		`)
		loader.Add("schemas/other_bus", `
			@go output "core/pkg/distribution/one/bus"

			Key = uuid

			Bus struct {
				key Key {
					@key
				}
				@resource type "other_bus"
			}
		`)
		req := MustGenerateRequest(`
			import "schemas/one_bus"
			import "schemas/other_bus"

			@go output "core/pkg/service/can"

			Key = uuid

			Config struct {
				key   Key {
					@key
				}
				one   one_bus.Key @ref on_delete restrict @ref kind use
				other other_bus.Key @ref on_delete restrict @ref kind use
				@resource type "can_config"
				@retrieve
			}
		`, "can", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"unresolvable import alias conflicts",
		)))
	})

	union := func(schema, field string) string {
		var imports strings.Builder
		for dep := range strings.SplitSeq(schema, ",") {
			imports.WriteString("import \"schemas/" + dep + "\"\n")
		}
		return `
			` + imports.String() + `

			@go output "core/pkg/service/device"

			Key = string

			Base struct {
				key Key @key
				` + field + `
			}

			Device union on model extends Base {
				t4 {}
				t7 {}
				@resource type "device"
				@retrieve
			}
		`
	}

	It("Should refuse to inline a key that a struct holds", func() {
		req := MustGenerateRequest(device(`
				spare rack.Key @ref on_delete inline @ref kind use
			`), "device", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"Device: @ref field spare needs a union variant to hold it to inline",
		)))
	})

	It("Should refuse a detach reference on a union", func() {
		req := MustGenerateRequest(
			union("label", `labels label.Key[] @ref on_delete detach @ref kind use`),
			"device",
			loader,
		)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"device.Device: @ref on_delete detach is not supported on the base " +
				"fields of a union (labels)",
		)))
	})

	Describe("union record", func() {
		It(
			"Should reject a variant reference that collides with the search index",
			func() {
				req := MustGenerateRequest(`
					import "schemas/rack"

					@go output "core/pkg/service/device"

					Base struct {
						key  uuid   @key
						name string @search
					}

					Device union on kind extends Base {
						physical {
							search rack.Key? @ref on_delete restrict @ref kind use
						}
						virtual {}
						@resource type "device"
						@retrieve
					}
				`, "device", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"@ref field search collides with the search index",
				)))
			},
		)
	})

	DescribeTable(
		"Should reject an invalid reference",
		func(fields, message string) {
			req := MustGenerateRequest(device(fields), "device", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry(
			"without on_delete",
			`rack rack.Key @ref`,
			"@ref field rack needs on_delete cascade, restrict, detach, inline, or weak",
		),
		Entry("without a kind", `rack rack.Key @ref on_delete restrict`,
			"@ref field rack needs kind place or use"),
		Entry(
			"detaching a required field",
			`rack rack.Key @ref on_delete detach @ref kind use`,
			"@ref field rack needs to be optional, an array, or zero by default to detach",
		),
		Entry(
			"detaching a field with a default that is not zero",
			`rack rack.Key = 4 @ref on_delete detach @ref kind use`,
			"@ref field rack needs to be optional, an array, or zero by default to detach",
		),
		Entry(
			"to a key that no resource holds",
			`count uint32 @ref on_delete restrict @ref kind use`,
			"@ref field count needs the key type of a resource, not uint32",
		),
		Entry("naming types on a key", `rack rack.Key {
				@ref {
					on_delete restrict
					kind      use
					types     rack
				}
			}`,
			"@ref field rack can name types only when it holds resource IDs"),
		Entry(
			"to resource IDs without types",
			`owner resource.ID @ref on_delete cascade @ref kind use`,
			"@ref field owner needs types to name the resource types it may reference",
		),
		Entry("to an unknown resource type", `owner resource.ID {
				@ref {
					on_delete cascade
					kind      use
					types     rock
				}
			}`,
			"@ref field owner names unknown resource type rock"),
		Entry("acyclic across types", `rack rack.Key? {
				@ref {
					on_delete cascade
					kind      use
					acyclic
				}
			}`,
			"@ref field rack can be acyclic only when it references its own type"),
		Entry("to an owner with kind use", `rack rack.Key? {
				@ref {
					on_delete cascade
					kind      use
					owner
				}
			}`,
			"@ref field rack needs kind place to name the owner"),
		Entry("to several owners", `racks rack.Key[] {
				@ref {
					on_delete detach
					kind      place
					owner
				}
			}`,
			"@ref field racks needs to hold one key, directly on the record, to name "+
				"the owner"),
		Entry("to an owner of its own type", `parent Key? {
				@ref {
					on_delete cascade
					kind      place
					owner
				}
			}`,
			"@ref field parent cannot name an owner of its own type"),
		Entry("to a second owner", `rack rack.Key? {
				@ref {
					on_delete cascade
					kind      place
					owner
				}
			}
			spare rack.Key? {
				@ref {
					on_delete cascade
					kind      place
					owner
				}
			}`,
			"@ref fields rack and spare both name the owner, and a record has one"),
		Entry("with an index", `rack rack.Key {
				@ref on_delete restrict
				@ref kind use
				@index lookup
			}`,
			"@ref field rack has its own index and filter, so it cannot carry @index"),
		Entry("with a filter", `rack rack.Key {
				@ref on_delete restrict
				@ref kind use
				@filter
			}`,
			"@ref field rack has its own index and filter, so it cannot carry @index"),
		Entry("with an unknown expression", `rack rack.Key? {
				@ref {
					on_delete cascade
					kind      use
					uniqe
				}
			}`,
			"@ref field rack has unknown expression uniqe"),
		Entry("with an unknown kind", `rack rack.Key {
				@ref {
					on_delete restrict
					kind      spot
				}
			}`,
			"@ref field rack needs kind place or use"),
		Entry(
			"with a kind on the on_delete line",
			`rack rack.Key @ref on_delete restrict kind use`,
			"@ref field rack needs one value for on_delete, not 3",
		),
		Entry("with two kinds", `rack rack.Key {
				@ref {
					on_delete restrict
					kind      use place
				}
			}`,
			"@ref field rack needs one value for kind, not 2"),
		Entry(
			"with a flag before another flag",
			`rack rack.Key @ref acyclic unique`,
			"@ref field rack needs no value for acyclic, not 1",
		),
		Entry("named search", `search rack.Key {
				@ref on_delete restrict
				@ref kind use
			}
			name string @search`,
			"@ref field search collides with the search index"),
	)

	It(
		"Should reject a key type that identifies two resources",
		func() {
			loader.Add("schemas/shelf", `
				import "schemas/rack"

				@go output "core/pkg/service/shelf"

				Shelf struct {
					key rack.Key {
						@key
					}
					@resource type "shelf"
				}
			`)
			req := MustGenerateRequest(`
				import "schemas/rack"
				import "schemas/shelf"

				@go output "core/pkg/service/device"

				Device struct {
					key string {
						@key
					}
					rack  rack.Key @ref on_delete restrict @ref kind use
					shelf shelf.Shelf?
					@resource type "device"
					@retrieve
				}
			`, "device", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"@ref field rack has key type rack.Key, which identifies both rack and shelf",
			)))
		},
	)

	It("Should accept a key type that two types of one resource share", func() {
		loader.Add("schemas/rack_api", `
			import "schemas/rack"

			@go output "core/pkg/api/rack"

			APIRack struct {
				key rack.Key {
					@key
				}
				@resource type "rack"
			}
		`)
		req := MustGenerateRequest(`
			import "schemas/rack"
			import "schemas/rack_api"

			@go output "core/pkg/service/device"

			Device struct {
				key string {
					@key
				}
				rack rack.Key @ref on_delete restrict @ref kind use
				api  rack_api.APIRack?
				@resource type "device"
				@retrieve
			}
		`, "device", loader)
		MustSucceed(p.Generate(req))
	})

	It(
		"Should reject a reference on a type that no table stores",
		func() {
			req := MustGenerateRequest(`
			import "schemas/rack"

			@go output "core/pkg/service/device"

			Config struct {
				rack rack.Key @ref on_delete restrict @ref kind use
			}
		`, "device", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"device.Config: @ref field rack needs a @retrieve type to store it",
			)))
		},
	)

	Describe("@retrieve indexes", func() {
		status := func(fields, retrieve string) string {
			return `
			import "schemas/label"
			import "schemas/resource"

			@go output "core/pkg/service/status"

			Key = string

			Status struct<Details?> {
				key Key {
					@key
				}
				details Details
				tag     label.Key?
				source  resource.ID?
				` + fields + `
				` + retrieve + `
			}
		`
		}

		DescribeTable(
			"Should reject",
			func(fields, retrieve, message string) {
				req := MustGenerateRequest(
					status(fields, retrieve),
					"status",
					loader,
				)
				Expect(
					p.Generate(req),
				).Error().
					To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"a generic type with a generated Retrieve",
				`labels label.Key[] @ref on_delete detach @ref kind use`,
				"@retrieve",
				"core/pkg/service/status: status.Status: a generic @retrieve type needs @retrieve indexes",
			),
			Entry(
				"a filter with no generated Retrieve",
				`name string @filter`,
				"@retrieve indexes",
				"@retrieve indexes generates no matchers, so field name cannot take "+
					"@filter",
			),
			Entry(
				"a type with no index",
				`name string`,
				"@retrieve indexes",
				"@retrieve indexes needs a field with @index, @ref, or @search",
			),
		)
	})

	Describe("@retrieve references", func() {
		BeforeEach(func() {
			loader.Add("schemas/channel", `
				@go output "core/pkg/service/channel"

				Key = uint32

				Channel struct {
					key Key {
						@key
					}
					@resource type "channel"
				}
			`)
		})

		config := func(types, fields string) string {
			var imports strings.Builder
			namespaces := []string{
				"rack", "label", "channel", "resource", "swatch", "gauge",
			}
			for _, ns := range namespaces {
				if strings.Contains(types+fields, ns+".") {
					imports.WriteString(`import "schemas/` + ns + `"` + "\n")
				}
			}
			return imports.String() + `
			@go output "core/pkg/service/modbus"

			` + types + `

			ReadConfig struct {
				key uuid {
					@key
				}
				` + fields + `
				@retrieve references
			}
		`
		}

		DescribeTable(
			"Should reject",
			func(types, fields, message string) {
				req := MustGenerateRequest(config(types, fields), "modbus", loader)
				Expect(
					p.Generate(req),
				).Error().
					To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"a recursive type that holds a reference",
				`Node struct {
					rack     rack.Key = 0 @ref on_delete restrict @ref kind use
					children Node[]
				}`,
				`tree Node`,
				"@ref fields inside the recursive type Node are not supported",
			),
			Entry(
				"a recursive type that holds a reference through a map",
				`Pair struct {
					rack rack.Key = 0 @ref on_delete restrict @ref kind use
				}
				Node struct {
					ports    map<uint8, Pair> = {}
					children Node[]
				}`,
				`tree Node`,
				"@ref fields inside the recursive type Node are not supported",
			),
			Entry(
				"a reference to a map of key arrays",
				`Ports struct {
					channels map<uint16, channel.Key[]> = {} {
						@ref on_delete restrict
						@ref kind      use
					}
				}`,
				`ports Ports`,
				"@ref field channels needs a map of keys, not a map of Array",
			),
			Entry(
				"detaching a required key outside an array",
				`Inner struct {
					rack rack.Key @ref on_delete detach @ref kind use
				}`,
				`inner Inner`,
				"@ref field inner.rack needs to be optional, an array, or zero by "+
					"default to detach",
			),
			Entry(
				"an acyclic reference",
				"",
				`rack rack.Key? {
					@ref {
						on_delete cascade
						kind      use
						acyclic
					}
				}`,
				"@ref field rack can be acyclic only when it references its own type",
			),
			Entry("a type with no reference", "", `name string`,
				"@retrieve references needs a @ref field"),
			Entry(
				"inlining a key that no union variant holds",
				"",
				`swatch swatch.Key @ref on_delete inline @ref kind use`,
				"@ref field swatch is not a field of a union variant that a field "+
					"holds, so it cannot inline",
			),
			Entry(
				"inlining one key path through different unions",
				`Marker union on type {
					spot {
						fill swatch.Ref
					}
					pin {
						fill swatch.Pin
					}
				}`,
				`marker Marker`,
				"@ref field marker.fill.key sits in different unions, so it cannot inline",
			),
			Entry(
				"inlining a key of a generic type",
				"",
				`fill gauge.Ref`,
				"@ref field fill.key cannot inline the generic type Gauge",
			),
			Entry(
				"inlining an optional key",
				"",
				`spots swatch.Spot[]`,
				"@ref field spots.key is not required, so it cannot inline",
			),
			Entry(
				"inlining a resource ID",
				"",
				`band swatch.Band`,
				"@ref field band.owner needs the key type of one resource to inline",
			),
			Entry(
				"union variants that give one field different references",
				`Channel union on type {
					coil {
						channel channel.Key = 0 @ref on_delete restrict @ref kind use
					}
					register {
						channel channel.Key = 0 @ref on_delete detach @ref kind use
					}
				}`,
				`channels Channel[]`,
				"@ref field channels.channel declares different references in its "+
					"variants",
			),
			Entry(
				"union variants that give one field different kinds",
				`Channel union on type {
					coil {
						channel channel.Key = 0 {
							@ref {
								on_delete restrict
								kind      use
							}
						}
					}
					register {
						channel channel.Key = 0 {
							@ref {
								on_delete restrict
								kind      place
							}
						}
					}
				}`,
				`channels Channel[]`,
				"@ref field channels.channel declares different references in its "+
					"variants",
			),
			Entry(
				"a reference that only a field the codec omits reaches",
				`Inner struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}`,
				`staged Inner? @go marshal omit`,
				"modbus.Inner: @ref field channel needs a @retrieve type to store it",
			),
		)

		Describe("weak and direction", func() {
			DescribeTable(
				"Should reject",
				func(types, fields, message string) {
					req := MustGenerateRequest(config(types, fields), "modbus", loader)
					Expect(
						p.Generate(req),
					).Error().
						To(MatchError(ContainSubstring(message)))
				},
				Entry(
					"a direction under a field that sets one",
					`Chan struct {
					channel channel.Key = 0 {
						@ref on_delete weak
						@ref kind      use
						@ref direction write
					}
				}`,
					`channels Chan[] @ref direction read`,
					"modbus.ReadConfig: @ref fields channels and channels.channel both "+
						"set a direction on one path",
				),
				Entry(
					"two fields above a reference that set a direction",
					`Chan struct {
					channel channel.Key = 0 @ref on_delete weak @ref kind use
				}
				Group struct {
					channels Chan[] @ref direction write
				}`,
					`group Group @ref direction write`,
					"modbus.ReadConfig: @ref fields group and group.channels both set a "+
						"direction on one path",
				),
				Entry(
					"variants that give one reference two directions and two policies",
					`Port union on type {
					input {
						channel channel.Key = 0 {
							@ref on_delete weak
							@ref kind      use
							@ref direction read
						}
					}
					output {
						channel channel.Key = 0 {
							@ref on_delete restrict
							@ref kind      use
							@ref direction write
						}
					}
				}`,
					`port Port`,
					"@ref field port.channel declares different references in its "+
						"variants",
				),
				Entry(
					"a direction on a field that holds no reference",
					`Chan struct {
					name string
				}`,
					`channels Chan[] @ref direction read
				rack rack.Key = 0 @ref on_delete restrict @ref kind use`,
					"modbus.ReadConfig: @ref field channels sets a direction but holds "+
						"no @ref field",
				),
				Entry(
					"a direction other than read or write",
					`Chan struct {
					channel channel.Key = 0 @ref on_delete weak @ref kind use
				}`,
					`channels Chan[] @ref direction both`,
					"modbus.ReadConfig: @ref field channels needs direction read or write",
				),
				Entry(
					"a reference with a direction other than read or write",
					"",
					`rack rack.Key = 0 {
					@ref on_delete restrict
					@ref kind      use
					@ref direction both
				}`,
					"modbus.ReadConfig: @ref field rack needs direction read or write",
				),
			)
		})
	})
})
