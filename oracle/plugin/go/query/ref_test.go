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

	It(
		"Should register a reference to the key of another resource",
		func() {
			resp := MustGenerate(device(`
			rack rack.Key @ref on_delete restrict @ref kind use
		`), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(
					"rack *gorp.KeyReference[Key, *Device, rack.Key]",
					"rack: gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Device, rack.Key]{",
					`Name:     "rack",`,
					`Table:    "rack",`,
					"OnDelete: gorp.Restrict,",
					"Targets: func(e *Device) []rack.Key {",
					"return []rack.Key{e.Rack}",
					"func (i indexes) references() []gorp.Reference[Key, *Device]",
					`const tableName = "device"`,
					`"github.com/synnaxlabs/synnax/core/pkg/service/rack"`,
					"func MatchRacks(vals ...rack.Key) Filter",
					"return r.indexes.rack.Filter(vals...)",
				).
				ToNotContain("Detach:", "resourceTarget", `"slices"`, "gorp.Target")
		},
	)

	It("Should alias two referenced packages that share one name", func() {
		loader.Add("schemas/bus", `
			@go output "core/pkg/service/bus"

			Key = uuid

			Bus struct {
				key Key {
					@key
				}
				@resource type "bus"
			}
		`)
		loader.Add("schemas/can_bus", `
			@go output "core/pkg/service/can/bus"

			Key = uuid

			Bus struct {
				key Key {
					@key
				}
				@resource type "can_bus"
			}
		`)
		resp := MustGenerate(`
			import "schemas/bus"
			import "schemas/can_bus"

			@go output "core/pkg/service/can"

			Key = uuid

			Config struct {
				key    Key {
					@key
				}
				shared bus.Key @ref on_delete restrict @ref kind use
				can    can_bus.Key @ref on_delete restrict @ref kind use
				@resource type "can_config"
				@retrieve
			}
		`, "can", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToContain(
				`servicebus "github.com/synnaxlabs/synnax/core/pkg/service/bus"`,
				`canbus "github.com/synnaxlabs/synnax/core/pkg/service/can/bus"`,
				"gorp.KeyReferenceConfig[Key, *Config, servicebus.Key]",
				"gorp.KeyReferenceConfig[Key, *Config, canbus.Key]",
			)
	})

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

	DescribeTable(
		"Should declare the kind of a reference",
		func(field, kind string) {
			resp := MustGenerate(device(field), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain("Kind:     gorp." + kind + ",")
		},
		Entry("a place on a key", `rack rack.Key {
				@ref {
					on_delete restrict
					kind      place
				}
			}`, "Place"),
		Entry("a use on an array", `labels label.Key[] {
				@ref {
					on_delete detach
					kind      use
				}
			}`, "Use"),
		Entry("a use on resource IDs", `owner resource.ID? {
				@ref {
					on_delete cascade
					types     rack
					kind      use
				}
			}`, "Use"),
	)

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

	DescribeTable(
		"Should declare a reference on the base of a union once",
		func(schema, field, name, targets, match string) {
			resp := MustGenerate(union(schema, field), "device", loader, p)
			content := MustContentOf(resp, "retrieve.gen.go")
			Expect(strings.Count(content, `Name:     "`+name+`",`)).To(Equal(1))
			Expect(content).To(ContainSubstring(targets))
			Expect(content).To(ContainSubstring(match))
		},
		Entry(
			"a restrict key",
			"rack",
			`rack rack.Key @ref on_delete restrict @ref kind place`,
			"rack",
			"targets = append(targets, v1.Rack)",
			"func MatchRacks(",
		),
		Entry(
			"a cascade optional key",
			"label",
			`label label.Key? @ref on_delete cascade @ref kind use`,
			"label",
			"targets = append(targets, *v1.Label)",
			"func MatchLabels(",
		),
	)

	It("Should refuse to inline a key that a struct holds", func() {
		req := MustGenerateRequest(device(`
				spare rack.Key @ref on_delete inline @ref kind use
			`), "device", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"Device: @ref field spare needs a union variant to hold it to inline",
		)))
	})

	It("Should declare a resource target for an ID reference on a union", func() {
		resp := MustGenerate(union(
			"resource",
			`owner resource.ID? @ref on_delete cascade @ref types device @ref kind use`,
		), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").ToContain(
			"func resourceTarget(id resource.ID) gorp.Target {",
			"targets[i] = resourceTarget(v)",
		)
	})

	It("Should name the index of a union reference after the field", func() {
		resp := MustGenerate(union(
			"rack",
			`rack rack.Key {
				@ref on_delete restrict
				@ref kind place
				@go name "RackKey"
			}`,
		), "device", loader, p)
		content := MustContentOf(resp, "retrieve.gen.go")
		Expect(content).To(ContainSubstring("r.indexes.rack.Filter("))
		Expect(content).ToNot(ContainSubstring("r.indexes.rackKey"))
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

	It("Should register an optional reference to its own type", func() {
		resp := MustGenerate(device(`
			parent Key? {
				@ref {
					on_delete cascade
					kind      use
					acyclic
				}
			}
		`), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToContain(
				`Table:    "device",`,
				"OnDelete: gorp.Cascade,",
				"Acyclic:  true,",
				"if e.Parent == nil {",
				"return []Key{*e.Parent}",
			)
	})

	It("Should mark the reference to the owner of the record", func() {
		resp := MustGenerate(device(`
			rack rack.Key? {
				@ref {
					on_delete cascade
					kind      place
					owner
				}
			}
		`), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").ToContain(
			"Kind:     gorp.Place,",
			"Owner:    true,",
		)
	})

	Describe("union record", func() {
		union := func(dep, variant string) string {
			return `
				import "schemas/` + dep + `"

				@go output "core/pkg/service/device"

				Base struct {
					key uuid @key
				}

				Device union on kind extends Base {
					physical {
						` + variant + `
					}
					virtual {}
					@resource type "device"
					@retrieve
				}
			`
		}

		It(
			"Should register a reference that a variant of the union holds",
			func() {
				resp := MustGenerate(union("rack", `
					rack rack.Key? @ref on_delete restrict @ref kind use
				`), "device", loader, p)
				ExpectContent(resp, "retrieve.gen.go").
					ToContain(
						"func (i indexes) references() []gorp.Reference[uuid.UUID, *Device]",
						`Name:     "rack",`,
						`Table:    "rack",`,
						"OnDelete: gorp.Restrict,",
						"switch v1 := e.Variant.(type) {",
						"case PhysicalDevice:",
						"if v1.Rack != nil {",
					).
					ToNotContain("case VirtualDevice:")
			},
		)

		It(
			"Should write the variant back after a detach clears its reference",
			func() {
				resp := MustGenerate(union("label", `
					tag label.Key? @ref on_delete detach @ref kind use
				`), "device", loader, p)
				ExpectContent(resp, "retrieve.gen.go").ToContain(
					"OnDelete: gorp.Detach,",
					"case PhysicalDevice:",
					"v2.Tag = nil",
					"e.Variant = v2",
				)
			},
		)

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

	It("Should detach a deleted target from an array", func() {
		resp := MustGenerate(device(`
			labels label.Key[] @ref on_delete detach @ref kind use
		`), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToContain(
				`"slices"`,
				"Targets: func(e *Device) []label.Key {",
				"return e.Labels",
				"Detach: func(e *Device, t label.Key) {",
				"e.Labels = slices.DeleteFunc(e.Labels, func(v label.Key) bool {",
				"return v == t",
				"func MatchLabels(vals ...label.Key) Filter",
				"return r.indexes.labels.Filter(vals...)",
				"func MatchHasLabels(has bool) Filter",
				"return r.indexes.labels.FilterHolding(has)",
			).
			ToNotContain("func MatchLabel(", "func setLabels")
	})

	It("Should locate a target in an array by its index", func() {
		resp := MustGenerate(device(`
			labels label.Key[] @ref on_delete detach @ref kind use
		`), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToContain(
				`"strconv"`,
				"Locate: func(e *Device, t label.Key) []string {",
				"for i, v := range e.Labels {",
				"if v == t {",
				`return []string{"labels", strconv.Itoa(i)}`,
			).
			ToBeValidGoSource()
	})

	It("Should locate a resource ID in an array by its index", func() {
		resp := MustGenerate(device(`
			owners resource.ID[] {
				@ref {
					on_delete detach
					kind      use
					types     rack
				}
			}
		`), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToContain(
				"Locate: func(e *Device, t gorp.Target) []string {",
				"for i, v := range e.Owners {",
				"if resourceTarget(v) == t {",
				`return []string{"owners", strconv.Itoa(i)}`,
			).
			ToBeValidGoSource()
	})

	It("Should detach an optional field and write it", func() {
		resp := MustGenerate(device(`
			shelf rack.Key? @ref on_delete detach @ref kind use
		`), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToContain(
				"Detach: func(e *Device, _ rack.Key) { e.Shelf = nil },",
				"func MatchHasShelf(has bool) Filter",
				"func setShelf(",
				"table *gorp.Table[Key, *Device],",
				"v *rack.Key,",
				"keys ...Key,",
				") gorp.Update[Key, *Device] {",
				"Where(gorp.MatchKeys[Key, *Device](keys...)).",
				"e.Shelf = v",
			)
	})

	DescribeTable(
		"Should hold no target while a field with a zero default is zero",
		func(field, zero string) {
			resp := MustGenerate(device(field), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(
					"if e.Spare == "+zero+" {",
					"return nil",
					"Detach: func(e *Device, _ ",
					"e.Spare = "+strings.Trim(zero, "()")+" },",
					"func MatchHasSpare(has bool) Filter",
					"func setSpare(",
				)
		},
		Entry(
			"an integer key",
			`spare rack.Key = 0 @ref on_delete detach @ref kind use`,
			"0",
		),
		Entry(
			"a string key",
			`spare Key = "" @ref on_delete detach @ref kind use`,
			`""`,
		),
		Entry(
			"a UUID key",
			`spare label.Key = 0 @ref on_delete detach @ref kind use`,
			"(label.Key{})",
		),
	)

	DescribeTable(
		"Should retarget a top-level field",
		func(field string, body []string) {
			resp := MustGenerate(device(field), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").ToContain(body...)
		},
		Entry(
			"a required key",
			`rack rack.Key @ref on_delete restrict @ref kind use`,
			[]string{
				"Retarget: func(",
				"_ gorp.Tx,",
				"to map[rack.Key]rack.Key,",
				") error {",
				"if t, ok := to[e.Rack]; ok {",
				"e.Rack = t",
			},
		),
		Entry(
			"a key with a zero default",
			`spare rack.Key = 0 @ref on_delete detach @ref kind use`,
			[]string{"if t, ok := to[e.Spare]; ok {", "e.Spare = t"},
		),
		Entry(
			"an optional key",
			`shelf rack.Key? @ref on_delete detach @ref kind use`,
			[]string{
				"if e.Shelf != nil {",
				"if t, ok := to[*e.Shelf]; ok {",
				"*e.Shelf = t",
			},
		),
		Entry(
			"an array of keys, through RetargetEach",
			`labels label.Key[] @ref on_delete restrict @ref kind use`,
			[]string{
				"e.Labels = gorp.RetargetEach(",
				"func(k1 label.Key) label.Key {",
				"return k1",
				"func(k1 *label.Key, t label.Key) {",
				"*k1 = t",
			},
		),
		Entry(
			"a required resource ID, changing only its key",
			`holder resource.ID {
				@ref {
					on_delete cascade
					kind      place
					types     rack
				}
			}`,
			[]string{
				"if t, ok := to[gorp.Target{Table: string(e.Holder.Type), " +
					"Key: e.Holder.Key}]; ok {",
				"e.Holder.Key = t.Key",
			},
		),
		Entry(
			"an optional resource ID, changing only its key",
			`holder resource.ID? {
				@ref {
					on_delete detach
					kind      use
					types     rack
				}
			}`,
			[]string{
				"Retarget: func(",
				"_ gorp.Tx,",
				"to map[gorp.Target]gorp.Target,",
				") error {",
				"if e.Holder != nil {",
				"if t, ok := to[gorp.Target{Table: string((*e.Holder).Type), " +
					"Key: (*e.Holder).Key}]; ok {",
				"e.Holder.Key = t.Key",
			},
		),
	)

	DescribeTable(
		"Should import the slices package only for an array reference with a Detach "+
			"or a Drop",
		func(onDelete string, imports bool) {
			resp := MustGenerate(device(`
				labels label.Key[] @ref on_delete `+onDelete+` @ref kind use
			`), "device", loader, p)
			content := ExpectContent(resp, "retrieve.gen.go").
				ToContain("gorp.RetargetEach(")
			if imports {
				content.ToContain(`"slices"`, "slices.DeleteFunc(")
			} else {
				content.ToNotContain(`"slices"`)
			}
		},
		Entry("a restrict reference", "restrict", true),
		Entry("a cascade reference", "cascade", false),
		Entry("a detach reference", "detach", true),
		Entry("a weak reference", "weak", true),
	)

	DescribeTable(
		"Should drop a key from an array of keys only for a Restrict reference",
		func(onDelete string, drops bool) {
			resp := MustGenerate(device(`
				labels label.Key[] @ref on_delete `+onDelete+` @ref kind use
			`), "device", loader, p)
			content := ExpectContent(resp, "retrieve.gen.go").ToBeValidGoSource()
			if drops {
				content.ToContain(
					"Drop: func(e *Device, t label.Key) {",
					"e.Labels = slices.DeleteFunc(e.Labels, func(v label.Key) bool {",
					"return v == t",
				)
			} else {
				content.ToNotContain("Drop:")
			}
		},
		Entry("a restrict reference", "restrict", true),
		Entry("a cascade reference", "cascade", false),
		Entry("a detach reference", "detach", false),
		Entry("a weak reference", "weak", false),
	)

	DescribeTable(
		"Should give no Drop to a reference on a top-level scalar",
		func(field string) {
			resp := MustGenerate(device(field), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain("OnDelete: gorp.Restrict,").
				ToNotContain("Drop:").
				ToBeValidGoSource()
		},
		Entry("a required key", `rack rack.Key @ref on_delete restrict @ref kind use`),
		Entry(
			"an optional key",
			`shelf rack.Key? @ref on_delete restrict @ref kind use`,
		),
		Entry(
			"a key that is zero by default",
			`spare rack.Key = 0 @ref on_delete restrict @ref kind use`,
		),
	)

	It("Should always hold the target of a required field", func() {
		resp := MustGenerate(device(`
			rack rack.Key @ref on_delete cascade @ref kind use
		`), "device", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToNotContain("func MatchHasRack", "func setRack", "if e.Rack == 0")
	})

	It(
		"Should register a reference to resource IDs of named types",
		func() {
			resp := MustGenerate(device(`
			owner resource.ID? {
				@ref {
					on_delete cascade
					kind      use
					types     rack device
					unique
				}
			}
		`), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(
					"owner *gorp.TargetReference[Key, *Device]",
					"owner: gorp.NewTargetReference(gorp.TargetReferenceConfig[Key, *Device]{",
					`Tables:   []string{"rack", "device"},`,
					"Unique:   true,",
					"return []gorp.Target{resourceTarget(*e.Owner)}",
					"func MatchOwners(vals ...resource.ID) Filter",
					"targets[i] = resourceTarget(v)",
					"func resourceTarget(id resource.ID) gorp.Target {",
					"return gorp.Target{Table: string(id.Type), Key: id.Key}",
				)
		},
	)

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

		It(
			"Should generate only the indexes of a generic type over any",
			func() {
				resp := MustGenerate(status(`
				labels label.Key[] @ref on_delete detach @ref kind use
				owner resource.ID? {
					@ref {
						on_delete cascade
						kind      use
						types     label
						unique
					}
				}
			`, "@retrieve indexes"), "status", loader, p)
				ExpectContent(resp, "retrieve.gen.go").
					ToContain(
						"labels *gorp.KeyReference[Key, *Status[any], label.Key]",
						"owner *gorp.TargetReference[Key, *Status[any]]",
						"Targets: func(e *Status[any]) []label.Key {",
						"Detach: func(e *Status[any], t label.Key) {",
						"Targets: func(e *Status[any]) []gorp.Target {",
						"func (i indexes) references() []gorp.Reference[Key, *Status[any]]",
						"func resourceTarget(id resource.ID) gorp.Target {",
						`"context"`,
					).
					ToNotContain(
						"type Retrieve struct",
						"type Filter",
						"func MatchKeys",
					)
			},
		)

		It("Should import context for a reference that inlines", func() {
			resp := MustGenerate(`
				import "schemas/swatch"

				@go output "core/pkg/service/look"

				Look struct {
					key  uuid {
						@key
					}
					fill swatch.Ref?

					@retrieve indexes
				}
			`, "look", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(`"context"`, "ctx context.Context,").
				ToNotContain("type Retrieve struct")
		})

		It("Should accept a primitive key type", func() {
			resp := MustGenerate(`
				import "schemas/label"

				@go output "core/pkg/service/alias"

				Alias struct {
					tag  label.Key @ref on_delete cascade @ref kind use
					name string

					@retrieve indexes
					@retrieve key "string"
				}
			`, "alias", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(
					"tag *gorp.KeyReference[string, *Alias, label.Key]",
					`"github.com/synnaxlabs/synnax/core/pkg/service/label"`,
				)
		})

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
			loader.Add("schemas/kv", `
				@go output "core/pkg/service/kv"

				Key = string

				Entry struct {
					key Key {
						@key
					}
					@resource type "kv"
				}
			`)
		})

		config := func(types, fields string) string {
			var imports strings.Builder
			namespaces := []string{
				"rack", "label", "channel", "kv", "resource", "swatch", "gauge",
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

		generate := func(types, fields string) *ContentExpectation {
			GinkgoHelper()
			resp := MustGenerate(config(types, fields), "modbus", loader, p)
			return ExpectContent(resp, "retrieve.gen.go")
		}

		It("Should skip a zero key and reset it on detach", func() {
			generate("", `
				rack rack.Key = 0 @ref on_delete restrict @ref kind use
			`).
				ToContain(
					"func readConfigReferences() []gorp.Reference[uuid.UUID, *ReadConfig]",
					`Name:     "rack",`,
					`Table:    "rack",`,
					"OnDelete: gorp.Restrict,",
					"if e.Rack != 0 {",
					`targets = append(targets, e.Rack)`,
					"Detach: func(e *ReadConfig, t rack.Key) {",
					`if e.Rack == t {`,
					"e.Rack = 0",
					`"context"`,
				).
				ToNotContain(
					"type Retrieve struct",
					"type indexes struct",
					`"slices"`,
				)
		})

		It(
			"Should inline a deleted target in an optional union and detach a missing one",
			func() {
				generate("", `
				fill swatch.Ref?
			`).
					ToContain(
						`"context"`,
						`Name:     "fill.key",`,
						`Table:    "swatch",`,
						"OnDelete: gorp.Inline,",
						"ctx context.Context,",
						"tx gorp.Tx,",
						"e *ReadConfig,",
						"t swatch.Key,",
						"var target swatch.Swatch",
						"if err := gorp.BindValue(",
						"gorp.NewRetrieve[swatch.Key, *swatch.Swatch]().",
						"Where(gorp.MatchKeys[swatch.Key, *swatch.Swatch](t)),",
						"&target,",
						"if e.Fill != nil {",
						"if v2, ok := e.Fill.Variant.(swatch.NamedRef); ok && v2.Key == t {",
						"e.Fill.Variant = target.Inline()",
						"return nil",
						"Detach: func(e *ReadConfig, t swatch.Key) {",
						"e.Fill = nil",
					).
					ToNotContain("FixedRef")
			},
		)

		It("Should inline a deleted target in each union of an array", func() {
			generate("", `
				fills swatch.Ref[]
			`).
				ToContain(
					"for i3 := range e.Fills {",
					"if v4, ok := e.Fills[i3].Variant.(swatch.NamedRef); ok && v4.Key == t {",
					"e.Fills[i3].Variant = target.Inline()",
				).
				ToNotContain("Detach:", `"slices"`)
		})

		It(
			"Should reset a required union with a missing target to its default",
			func() {
				generate(`
				Label struct {
					fill swatch.Ref = { type = "fixed", value = "red" }
				}
			`, `
				label Label
				title Label = { fill = { type = "fixed", value = "blue" } }
			`).
					ToContain(
						"Detach: func(e *ReadConfig, t swatch.Key) {",
						"if v3, ok := e.Label.Fill.Variant.(swatch.NamedRef); ok && v3.Key == t {",
						"var d4 ReadConfig",
						"d4.SetDefaults()",
						"e.Label.Fill = d4.Label.Fill",
						"e.Title.Fill = d4.Title.Fill",
					)
			},
		)

		It("Should take the default of the element that holds the union", func() {
			generate(`
				Label struct {
					fill swatch.Ref = { type = "fixed", value = "red" }
				}
				Marker union on type {
					spot { label Label }
					plain {}
				}
			`, `
				labels  Label[]
				by_name map<string, Label>
				label   Label?
				markers Marker[]
			`).
				ToContain(
					"var d7 Label",
					"d7.SetDefaults()",
					"e.Labels[i5].Fill = d7.Fill",
					"var d9 Label",
					"v6.Fill = d9.Fill",
					"e.ByName[k7] = v6",
					"var d4 Label",
					"e.Label.Fill = d4.Fill",
					"var d10 SpotMarker",
					"v8.Label.Fill = d10.Label.Fill",
					"e.Markers[i7].Variant = v8",
				)
		})

		It("Should not detach from a required union with no default", func() {
			generate("", "fill swatch.Ref").ToNotContain("Detach:")
		})

		It(
			"Should write back the variant that holds a union it inlines",
			func() {
				generate(`
				Marker union on type {
					spot {
						fill swatch.Ref?
					}
					plain {}
				}
			`, `
				marker Marker
			`).
					ToContain(
						"switch v3 := e.Marker.Variant.(type) {",
						"case SpotMarker:",
						"if v3.Fill != nil {",
						"if v4, ok := v3.Fill.Variant.(swatch.NamedRef); ok && v4.Key == t {",
						"v3.Fill.Variant = target.Inline()",
						"e.Marker.Variant = v3",
					).
					ToNotContain("case PlainMarker:")
			},
		)

		It("Should declare the kind of a nested reference", func() {
			generate(`
				Inner struct {
					channel channel.Key = 0 {
						@ref {
							on_delete restrict
							kind      use
						}
					}
				}
			`, `
				inner Inner
			`).
				ToContain(`Name:     "inner.channel",`, "Kind:     gorp.Use,")
		})

		It("Should reset a zero string key", func() {
			generate("", `
				entry kv.Key = "" @ref on_delete restrict @ref kind use
			`).
				ToContain(`if e.Entry != "" {`, `e.Entry = ""`)
		})

		It("Should reset a zero UUID key to its composite zero", func() {
			generate("", `
				tag label.Key = 0 @ref on_delete restrict @ref kind use
			`).
				ToContain("if e.Tag != (label.Key{}) {", "e.Tag = label.Key{}")
		})

		It("Should reach a key through a nested struct", func() {
			generate(`
				Inner struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				inner Inner
			`).
				ToContain(
					`Name:     "inner.channel",`,
					`Table:    "channel",`,
					"if e.Inner.Channel != 0 {",
					`if e.Inner.Channel == t {`,
					"e.Inner.Channel = 0",
				)
		})

		It("Should reach a key through an optional struct", func() {
			generate(`
				Inner struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				inner Inner?
			`).
				ToContain("if e.Inner != nil {", "if e.Inner.Channel != 0 {")
		})

		It("Should check an optional fixed-size array of structs for nil before it "+
			"ranges over it", func() {
			generate(`
				Inner struct {
					channel channel.Key? @ref on_delete detach @ref kind use
				}
			`, `
				inners Inner[4]?
			`).
				ToPreserveOrder(
					"Targets: func(e *ReadConfig) []channel.Key {",
					"if e.Inners != nil {",
					"for _, v1 := range e.Inners {",
				).
				ToPreserveOrder(
					"Retarget: func(",
					"if e.Inners != nil {",
					"for i",
				).
				ToBeValidGoSource()
		})

		It("Should hold no reference through a field that the codec omits", func() {
			generate(`
				Inner struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				inner  Inner
				staged Inner? @go marshal omit
			`).
				ToContain(`Name:     "inner.channel",`).
				ToNotContain("staged.channel", "e.Staged")
		})

		It("Should range over an array of structs", func() {
			generate(`
				Entry struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				entries Entry[]
			`).
				ToContain(
					`Name:     "entries.channel",`,
					"var targets []channel.Key",
					"for _, v1 := range e.Entries {",
					"if targets == nil {",
					"targets = make([]channel.Key, 0, len(e.Entries))",
					"if v1.Channel != 0 {",
					"for i2 := range e.Entries {",
					`if e.Entries[i2].Channel == t {`,
					"e.Entries[i2].Channel = 0",
				)
		})

		It(
			"Should switch over every variant of a union that holds the key",
			func() {
				generate(`
				Base struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
				Channel union on type extends Base {
					coil {}
					register {
						address uint16
					}
				}
			`, `
				channels Channel[]
			`).
					ToContain(
						`Name:     "channels.channel",`,
						"switch v2 := v1.Variant.(type) {",
						"case CoilChannel:",
						"case RegisterChannel:",
						"if v2.Channel != 0 {",
						"switch v4 := e.Channels[i3].Variant.(type) {",
						"e.Channels[i3].Variant = v4",
					)
			},
		)

		It(
			"Should reach a key that only some variants of a union declare",
			func() {
				generate(`
				Entry union on type {
					plain {
						topic string
					}
					sparkplug {
						channel channel.Key = 0 @ref on_delete restrict @ref kind use
					}
				}
			`, `
				entries Entry[]
			`).
					ToContain("case SparkplugEntry:", "if v2.Channel != 0 {").
					ToNotContain("case PlainEntry:")
			},
		)

		It(
			"Should drop the array element that holds a required key",
			func() {
				generate(`
				Alert struct {
					tag label.Key @ref on_delete detach @ref kind use
					component string
				}
			`, `
				alerts Alert[]
			`).
					ToContain(
						`"slices"`,
						`Name:     "alerts.tag",`,
						"OnDelete: gorp.Detach,",
						`targets = append(targets, v1.Tag)`,
						"e.Alerts = slices.DeleteFunc(e.Alerts, func(v2 Alert) bool {",
						`if v2.Tag == t {`,
						"return true",
						"return false",
					)
			},
		)

		DescribeTable(
			"Should drop the array element or map entry that holds a target",
			func(types, fields string, drop []string) {
				generate(types, fields).ToContain(drop...).ToBeValidGoSource()
			},
			Entry("a field that is zero by default", `
				Entry struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				entries Entry[]
			`, []string{
				"Drop: func(e *ReadConfig, t channel.Key) {",
				"e.Entries = slices.DeleteFunc(e.Entries, func(v6 Entry) bool {",
				"if v6.Channel == t {",
			}),
			Entry("a required field", `
				Alert struct {
					tag label.Key @ref on_delete restrict @ref kind use
				}
			`, `
				alerts Alert[]
			`, []string{
				"Drop: func(e *ReadConfig, t label.Key) {",
				"e.Alerts = slices.DeleteFunc(e.Alerts, func(v6 Alert) bool {",
				"if v6.Tag == t {",
			}),
			Entry("an optional field", `
				Entry struct {
					channel channel.Key? @ref on_delete restrict @ref kind use
				}
			`, `
				entries Entry[]
			`, []string{
				"Drop: func(e *ReadConfig, t channel.Key) {",
				"e.Entries = slices.DeleteFunc(e.Entries, func(v6 Entry) bool {",
				"if v6.Channel != nil && *v6.Channel == t {",
			}),
			Entry("a field of a map value", `
				Pair struct {
					command channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				lines map<uint8, Pair> = {}
			`, []string{
				`"maps"`,
				"Drop: func(e *ReadConfig, t channel.Key) {",
				"maps.DeleteFunc(e.Lines, func(_ uint8, v8 Pair) bool {",
				"if v8.Command == t {",
			}),
			Entry("an array of keys", "", `
				channels channel.Key[] @ref on_delete restrict @ref kind use
			`, []string{
				"Drop: func(e *ReadConfig, t channel.Key) {",
				"e.Channels = slices.DeleteFunc(e.Channels, func(k6 channel.Key) bool {",
			}),
			Entry("a map of keys", `
				Ports struct {
					channels map<uint16, channel.Key> = {} {
						@ref on_delete restrict
						@ref kind      use
					}
				}
			`, `
				ports Ports
			`, []string{
				"Drop: func(e *ReadConfig, t channel.Key) {",
				"for k8, v9 := range e.Ports.Channels {",
				"delete(e.Ports.Channels, k8)",
			}),
		)

		DescribeTable(
			"Should give no Drop to a reference that no array or map holds",
			func(types, fields string) {
				generate(types, fields).
					ToContain("OnDelete: gorp.Restrict,").
					ToNotContain("Drop:").
					ToBeValidGoSource()
			},
			Entry("a top-level field", "", `
				rack rack.Key = 0 @ref on_delete restrict @ref kind use
			`),
			Entry("a field of a nested struct", `
				Inner struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				inner Inner
			`),
		)

		It("Should give no Drop to a reference that is not Restrict", func() {
			generate(`
				Entry struct {
					channel channel.Key = 0 @ref on_delete detach @ref kind use
				}
			`, `
				entries Entry[]
			`).ToNotContain("Drop:")
		})

		It("Should detach a key from a nested array of keys", func() {
			generate(`
				Axes struct {
					y1 channel.Key[] @ref on_delete detach @ref kind use
				}
			`, `
				axes Axes
			`).
				ToContain(
					"var targets []channel.Key",
					"for _, k1 := range e.Axes.Y1 {",
					"e.Axes.Y1 = slices.DeleteFunc(e.Axes.Y1, func(k2 channel.Key) bool {",
					`"github.com/synnaxlabs/synnax/core/pkg/service/channel"`,
				)
		})

		It("Should clear a nested optional key", func() {
			generate(`
				Inner struct {
					owner resource.ID? {
						@ref {
							on_delete detach
							kind      use
							types     rack
						}
					}
				}
			`, `
				inner Inner
				rack  rack.Key = 0 @ref on_delete restrict @ref kind use
			`).
				ToContain(
					`Name:     "inner.owner",`,
					`Tables:   []string{"rack"},`,
					"if e.Inner.Owner != nil {",
					"Key: (*e.Inner.Owner).Key}",
					"e.Inner.Owner = nil",
				).
				ToNotContain("resourceTarget")
		})

		It("Should retarget a key in each element of an array", func() {
			generate(`
				Alert struct {
					tag label.Key @ref on_delete detach @ref kind use
				}
			`, `
				alerts Alert[]
			`).
				ToContain(
					"Retarget: func(",
					"_ gorp.Tx,",
					"to map[label.Key]label.Key,",
					") error {",
					"for i3 := range e.Alerts {",
					"if t, ok := to[e.Alerts[i3].Tag]; ok {",
					"e.Alerts[i3].Tag = t",
				).
				ToNotContain("slices.ContainsFunc")
		})

		It("Should hold, detach, and retarget each value of a map of keys", func() {
			generate(`
				Ports struct {
					channels map<uint16, channel.Key> = {} {
						@ref on_delete restrict
						@ref kind      use
					}
				}
			`, `
				ports Ports
			`).
				ToContain(
					`Name:     "ports.channels",`,
					"OnDelete: gorp.Restrict,",
					"for _, k1 := range e.Ports.Channels {",
					"targets = append(targets, k1)",
					"for k2, v3 := range e.Ports.Channels {",
					"if v3 == t {",
					"delete(e.Ports.Channels, k2)",
					"for k4, v5 := range e.Ports.Channels {",
					"if t, ok := to[v5]; ok {",
					"v5 = t",
					"e.Ports.Channels[k4] = v5",
				)
		})

		It("Should range over the values of a map of structs", func() {
			generate(`
				Pair struct {
					command channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				lines map<uint8, Pair> = {}
			`).
				ToContain(
					`Name:     "lines.command",`,
					"for _, v1 := range e.Lines {",
					"if v1.Command != 0 {",
					"for k3, v2 := range e.Lines {",
					"if v2.Command == t {",
					"v2.Command = 0",
					"e.Lines[k3] = v2",
					"for k5, v4 := range e.Lines {",
					"if t, ok := to[v4.Command]; ok {",
					"v4.Command = t",
					"e.Lines[k5] = v4",
				)
		})

		It("Should switch over each union value of a map and write it back", func() {
			generate(`
				Base struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
				Channel union on type extends Base {
					coil {}
					register {
						address uint16
					}
				}
			`, `
				channels map<uint16, Channel> = {}
			`).
				ToContain(
					`Name:     "channels.channel",`,
					"for k4, v3 := range e.Channels {",
					"switch v5 := v3.Variant.(type) {",
					"case CoilChannel:",
					"v3.Variant = v5",
					"e.Channels[k4] = v3",
				)
		})

		DescribeTable("Should locate a target by the path to the field that holds it",
			func(types, fields string, locate []string) {
				generate(types, fields).ToContain(locate...).ToBeValidGoSource()
			},
			Entry("an index of an array of structs", `
				Entry struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				entries Entry[]
			`, []string{
				`"strconv"`,
				"Locate: func(e *ReadConfig, t channel.Key) []string {",
				"for i4, v5 := range e.Entries {",
				"if v5.Channel == t {",
				`return []string{"entries", strconv.Itoa(i4), "channel"}`,
			}),
			Entry("an index of a nested array of keys", `
				Axes struct {
					y1 channel.Key[] @ref on_delete detach @ref kind use
				}
			`, `
				axes Axes
			`, []string{
				"for i4, k5 := range e.Axes.Y1 {",
				"if k5 == t {",
				`return []string{"axes", "y1", strconv.Itoa(i4)}`,
			}),
			Entry("an optional key in an array of structs", `
				Entry struct {
					channel channel.Key? @ref on_delete detach @ref kind use
				}
			`, `
				entries Entry[]
			`, []string{
				"for i4, v5 := range e.Entries {",
				"if v5.Channel != nil && *v5.Channel == t {",
				`return []string{"entries", strconv.Itoa(i4), "channel"}`,
			}),
			Entry("a map key of a map of keys", `
				Ports struct {
					channels map<uint16, channel.Key> = {} {
						@ref on_delete restrict
						@ref kind      use
					}
				}
			`, `
				ports Ports
			`, []string{
				"for k6, v7 := range e.Ports.Channels {",
				"if v7 == t {",
				`return []string{"ports", "channels", fmt.Sprint(k6)}`,
			}),
			Entry("a map key, through each variant of a union", `
				Base struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
				Channel union on type extends Base {
					coil {}
					register {
						address uint16
					}
				}
			`, `
				channels map<uint16, Channel> = {}
			`, []string{
				`"fmt"`,
				"for k9, v10 := range e.Channels {",
				"switch v11 := v10.Variant.(type) {",
				"if v11.Channel == t {",
				`return []string{"channels", fmt.Sprint(k9), "channel"}`,
			}),
		)

		// routes returns a union whose variants hold one key in the given two shapes.
		routes := func(dial, answer string) string {
			return `
				Route union on type {
					dial {
						channel ` + dial + `
					}
					answer {
						channel ` + answer + `
					}
				}
			`
		}
		const (
			restrict = "@ref on_delete restrict @ref kind use"
			detach   = "@ref on_delete detach @ref kind use"
			cascade  = "@ref on_delete cascade @ref kind use"
		)

		DescribeTable(
			"Should read a required and an optional key each in its own shape",
			func(dial, answer, optional, required string) {
				generate(routes(dial+restrict, answer+restrict), `
					route Route
				`).
					ToContain(
						`Name:     "route.channel",`,
						"case "+optional+":\nif v1.Channel != nil {\n"+
							"targets = append(targets, *v1.Channel)\n}",
						"case "+required+":\ntargets = append(targets, v1.Channel)",
						"case "+optional+":\nif v2.Channel != nil {\n"+
							"if t, ok := to[*v2.Channel]; ok {\n*v2.Channel = t\n}\n}",
						"case "+required+":\n"+
							"if t, ok := to[v2.Channel]; ok {\nv2.Channel = t\n}",
					).
					ToNotContain("Detach:", "Drop:", "Locate:").
					ToBeValidGoSource()
			},
			Entry("the optional one first",
				"channel.Key? ", "channel.Key ", "DialRoute", "AnswerRoute"),
			Entry("the required one first",
				"channel.Key ", "channel.Key? ", "AnswerRoute", "DialRoute"),
		)

		It("Should drop and locate each key of an array in its own shape", func() {
			generate(routes("channel.Key? "+restrict, "channel.Key "+restrict), `
				routes Route[]
			`).
				ToContain(
					"e.Routes = slices.DeleteFunc(e.Routes, func(v3 Route) bool {",
					"if v4.Channel == t {",
					"if v6.Channel != nil && *v6.Channel == t {",
					"v6.Channel = nil",
					"if v11.Channel != nil && *v11.Channel == t {",
					"if v11.Channel == t {",
					`return []string{"routes", strconv.Itoa(i9), "channel"}`,
					"case DialRoute:\nif v13.Channel != nil && *v13.Channel == t {\n"+
						"return true",
					"case AnswerRoute:\nif v13.Channel == t {\nreturn true",
				).
				ToBeValidGoSource()
		})

		DescribeTable(
			"Should reject one reference that holds its targets in two other shapes",
			func(dial, answer string) {
				req := MustGenerateRequest(
					config(routes(dial, answer), "routes Route[]"),
					"modbus",
					loader,
				)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"@ref field routes.channel holds targets in different shapes",
				)))
			},
			Entry("a required key and a zero default",
				"channel.Key "+restrict, "channel.Key = 0 "+restrict),
			Entry("an optional key and a zero default",
				"channel.Key? "+restrict, "channel.Key = 0 "+restrict),
			Entry("a required key and an array",
				"channel.Key "+restrict, "channel.Key[] "+restrict),
			Entry("an optional key and a map",
				"channel.Key? "+restrict, "map<uint8, channel.Key> = {} "+restrict),
			Entry("keys that detach",
				"channel.Key? "+detach, "channel.Key "+detach),
			Entry("keys that cascade",
				"channel.Key? "+cascade, "channel.Key "+cascade),
			Entry("keys of which one detaches",
				"channel.Key? "+detach, "channel.Key "+restrict),
		)

		It("Should reject an inlined key that is required in one variant only", func() {
			const inline = "@ref on_delete inline @ref kind use"
			req := MustGenerateRequest(config(`
				Marker union on type {
					spot {
						swatch swatch.Key? `+inline+`
					}
					pin {
						swatch swatch.Key `+inline+`
					}
				}
			`, "marker Marker"), "modbus", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"@ref field marker.swatch holds targets in different shapes",
			)))
		})

		It("Should not locate a target that fields alone reach", func() {
			generate(`
				Inner struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
			`, `
				inner Inner
			`).ToNotContain("Locate:", `"strconv"`, `"fmt"`)
		})

		It("Should drop each map entry that holds a deleted resource ID", func() {
			generate(`
				Inner struct {
					owners map<uint8, resource.ID> = {} {
						@ref {
							on_delete detach
							kind      use
							types     rack
						}
					}
				}
			`, `
				inner Inner
				rack  rack.Key = 0 @ref on_delete restrict @ref kind use
			`).
				ToContain(
					"if (gorp.Target{Table: string(v3.Type), Key: v3.Key}) == t {",
					"delete(e.Inner.Owners, k2)",
				)
		})

		It("Should detach a nested optional resource ID with code that parses", func() {
			generate(`
				Inner struct {
					owner resource.ID? {
						@ref {
							on_delete detach
							kind      use
							types     rack
						}
					}
				}
			`, `
				inner Inner
				rack  rack.Key = 0 @ref on_delete restrict @ref kind use
			`).
				ToBeValidGoSource().
				ToContain(
					"if e.Inner.Owner != nil && (gorp.Target{Table: string((*e.Inner." +
						"Owner).Type), Key: (*e.Inner.Owner).Key}) == t {",
				)
		})

		It(
			"Should drop the map entries that hold a required key in each variant",
			func() {
				generate(`
				Pair struct {
					command channel.Key @ref on_delete restrict @ref kind use
				}
				Ports union on model {
					small {
						outputs map<uint8, Pair> = {}
					}
					large {
						outputs map<uint16, Pair> = {}
					}
				}
			`, `
				ports Ports
			`).
					ToContain(
						"Detach: func(e *ReadConfig, t channel.Key) {",
						"maps.DeleteFunc(v4.Outputs, func(_ uint8, v5 Pair) bool {",
						"maps.DeleteFunc(v6.Outputs, func(_ uint16, v7 Pair) bool {",
					)
			},
		)

		It(
			"Should drop the array elements that hold a required key in each variant",
			func() {
				generate(`
				Pair struct {
					command channel.Key @ref on_delete restrict @ref kind use
				}
				Ports union on model {
					small {
						outputs Pair[]
					}
					large {
						outputs Pair[]
					}
				}
			`, `
				ports Ports
			`).
					ToContain(
						"Detach: func(e *ReadConfig, t channel.Key) {",
						"v4.Outputs = slices.DeleteFunc(v4.Outputs, func(v5 Pair) bool {",
						"v6.Outputs = slices.DeleteFunc(v6.Outputs, func(v7 Pair) bool {",
					)
			},
		)

		It("Should drop the map entry that holds a required key", func() {
			generate(`
				Pair struct {
					command channel.Key @ref on_delete detach @ref kind use
				}
			`, `
				lines map<uint8, Pair> = {}
			`).
				ToContain(
					`"maps"`,
					"OnDelete: gorp.Detach,",
					"maps.DeleteFunc(e.Lines, func(_ uint8, v2 Pair) bool {",
					"if v2.Command == t {",
					"return true",
					"return false",
				)
		})

		It(
			"Should reset a union to its empty default in place of dropping its element",
			func() {
				generate(`
				Command union on type {
					none {}
					channel {
						channel channel.Key @ref on_delete restrict @ref kind use
					}
				}
				Tag struct {
					name    string
					command Command = none
				}
			`, `
				tags Tag[]
			`).
					ToContain(
						"Detach: func(e *ReadConfig, t channel.Key) {\n"+
							"\t\t\t\tfor i3 := range e.Tags {\n"+
							"switch v4 := e.Tags[i3].Command.Variant.(type) {\n"+
							"case ChannelCommand:\n"+
							"if v4.Channel == t {\n"+
							"e.Tags[i3].Command.Variant = NoneCommand{}\n",
						"Drop: func(e *ReadConfig, t channel.Key) {\n"+
							"\t\t\t\te.Tags = slices.DeleteFunc(",
					)
			},
		)

		It(
			"Should drop the element when the union field has no empty default",
			func() {
				generate(`
				Command union on type {
					none {}
					channel {
						channel channel.Key @ref on_delete restrict @ref kind use
					}
				}
				Tag struct {
					name    string
					command Command
				}
			`, `
				tags Tag[]
			`).
					ToContain(
						"Detach: func(e *ReadConfig, t channel.Key) {\n" +
							"\t\t\t\te.Tags = slices.DeleteFunc(",
					).
					ToNotContain("Variant = NoneCommand{}")
			},
		)

		It(
			"Should reset a union in each value of a map and write the value back",
			func() {
				generate(`
				Command union on type {
					none {}
					channel {
						channel channel.Key @ref on_delete restrict @ref kind use
					}
				}
				Tag struct {
					command Command = none
				}
			`, `
				tags map<string, Tag> = {}
			`).
					ToContain(
						"Detach: func(e *ReadConfig, t channel.Key) {\n" +
							"\t\t\t\tfor k4, v3 := range e.Tags {\n" +
							"switch v5 := v3.Command.Variant.(type) {\n" +
							"case ChannelCommand:\n" +
							"if v5.Channel == t {\n" +
							"v3.Command.Variant = NoneCommand{}\n" +
							"}\n}\n" +
							"e.Tags[k4] = v3\n",
					)
			},
		)

		It(
			"Should reset a top-level union and accept a detach reference there",
			func() {
				generate(`
				Command union on type {
					none {}
					channel {
						channel channel.Key @ref on_delete detach @ref kind use
					}
				}
			`, `
				command Command = none
			`).
					ToContain(
						"OnDelete: gorp.Detach,",
						"Detach: func(e *ReadConfig, t channel.Key) {\n"+
							"\t\t\t\tswitch v2 := e.Command.Variant.(type) {\n"+
							"case ChannelCommand:\n"+
							"if v2.Channel == t {\n"+
							"e.Command.Variant = NoneCommand{}\n",
					)
			},
		)

		It("Should not reset an optional union field", func() {
			generate(`
				Command union on type {
					none {}
					channel {
						channel channel.Key @ref on_delete restrict @ref kind use
					}
				}
				Tag struct {
					command Command?
				}
			`, `
				tags Tag[]
			`).
				ToContain(
					"Detach: func(e *ReadConfig, t channel.Key) {\n" +
						"\t\t\t\te.Tags = slices.DeleteFunc(",
				).
				ToNotContain("Variant = NoneCommand{}")
		})

		It("Should not reset to a default variant that has fields", func() {
			generate(`
				Command union on type {
					none {
						reason string = ""
					}
					channel {
						channel channel.Key @ref on_delete restrict @ref kind use
					}
				}
				Tag struct {
					command Command = none
				}
			`, `
				tags Tag[]
			`).
				ToContain(
					"Detach: func(e *ReadConfig, t channel.Key) {\n" +
						"\t\t\t\te.Tags = slices.DeleteFunc(",
				).
				ToNotContain("Variant = NoneCommand{}")
		})

		It(
			"Should drop the element of an array inside the variant in place of a reset",
			func() {
				generate(`
				Binding struct {
					channel channel.Key @ref on_delete restrict @ref kind use
				}
				Command union on type {
					none {}
					channels {
						bindings Binding[]
					}
				}
				Tag struct {
					command Command = none
				}
			`, `
				tags Tag[]
			`).
					ToContain("Bindings = slices.DeleteFunc(").
					ToNotContain("Variant = NoneCommand{}")
			},
		)

		It(
			"Should drop the sites it cannot reset and reset the others of one reference",
			func() {
				generate(`
				Command union on type {
					none {}
					channel {
						channel channel.Key @ref on_delete restrict @ref kind use
					}
				}
				Entry union on type {
					kept {
						command Command = none
					}
					strict {
						command Command
					}
				}
			`, `
				entries Entry[]
			`).
					ToContain(
						"Detach: func(e *ReadConfig, t channel.Key) {\n"+
							"\t\t\t\te.Entries = slices.DeleteFunc(",
						"case StrictEntry:",
						"case KeptEntry:",
						".Command.Variant = NoneCommand{}",
					)
			},
		)

		It("Should retarget a key in every variant of a union", func() {
			generate(`
				Base struct {
					channel channel.Key = 0 @ref on_delete restrict @ref kind use
				}
				Channel union on type extends Base {
					coil {}
					register {
						address uint16
					}
				}
			`, `
				channels Channel[]
			`).
				ToContain(
					"Retarget: func(",
					"_ gorp.Tx,",
					"to map[channel.Key]channel.Key,",
					") error {",
					"switch v6 := e.Channels[i5].Variant.(type) {",
					"if t, ok := to[v6.Channel]; ok {",
					"v6.Channel = t",
					"e.Channels[i5].Variant = v6",
				)
		})

		It(
			"Should retarget a resource ID in a nested array of resource IDs",
			func() {
				generate(`
				Entry struct {
					owners resource.ID[] {
						@ref {
							on_delete detach
							kind      use
							types     rack
						}
					}
				}
			`, `
				entries Entry[]
				rack    rack.Key = 0 @ref on_delete restrict @ref kind use
			`).
					ToContain(
						"Retarget: func(",
						"_ gorp.Tx,",
						"to map[gorp.Target]gorp.Target,",
						") error {",
						"e.Entries[i5].Owners = gorp.RetargetEach(",
						"func(k6 resource.ID) gorp.Target {",
						"return gorp.Target{Table: string(k6.Type), Key: k6.Key}",
						"func(k6 *resource.ID, t gorp.Target) {",
						"k6.Key = t.Key",
					)
			},
		)

		It(
			"Should leave out Detach when a required key has no array",
			func() {
				generate("", `
				rack rack.Key @ref on_delete restrict @ref kind use
			`).
					ToContain(`targets = append(targets, e.Rack)`).
					ToNotContain("Detach:")
			},
		)

		It(
			"Should skip a recursive type that holds no reference",
			func() {
				generate(`
				Node struct {
					children Node[]
				}
			`, `
				tree Node
				rack rack.Key = 0 @ref on_delete restrict @ref kind use
			`).
					ToContain(`Name:     "rack",`).
					ToNotContain("tree.")
			},
		)

		It(
			"Should generate the references that the variants of a union hold",
			func() {
				resp := MustGenerate(`
					import "schemas/rack"

					@go output "core/pkg/service/modbus"

					Base struct {
						key uuid @key
					}

					ReadConfig union on kind extends Base {
						serial {
							rack rack.Key = 0 @ref on_delete restrict @ref kind use
						}
						tcp {}
						@retrieve references
					}
				`, "modbus", loader, p)
				ExpectContent(resp, "retrieve.gen.go").ToContain(
					"func readConfigReferences() []gorp.Reference[uuid.UUID, *ReadConfig]",
					`Name:     "rack",`,
					"case SerialReadConfig:",
				)
			},
		)

		It(
			"Should generate the references of several types in one package",
			func() {
				resp := MustGenerate(config(`
				WriteConfig struct {
					key uuid {
						@key
					}
					rack rack.Key = 0 @ref on_delete restrict @ref kind use
					@retrieve references
				}
			`, `
				rack rack.Key = 0 @ref on_delete restrict @ref kind use
			`), "modbus", loader, p)
				ExpectContent(resp, "retrieve.gen.go").ToContain(
					"func readConfigReferences()",
					"func writeConfigReferences()",
				)
			},
		)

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

		It(
			"Should check cycles through a nested reference to its own type",
			func() {
				resp := MustGenerate(device(`
				inner Inner
			`)+`
				Inner struct {
					parent Key? {
						@ref {
							on_delete cascade
							kind      use
							acyclic
						}
					}
				}
			`, "device", loader, p)
				ExpectContent(resp, "retrieve.gen.go").ToContain(
					`Name:     "inner.parent",`,
					`Table:    "device",`,
					"Acyclic:  true,",
				)
			},
		)

		It(
			"Should store a nested reference on a type that generates a Retrieve",
			func() {
				resp := MustGenerate(device(`
				inner Inner[]
			`)+`
				Inner struct {
					rack rack.Key @ref on_delete detach @ref kind use
				}
			`, "device", loader, p)
				ExpectContent(resp, "retrieve.gen.go").ToContain(
					"innerRack *gorp.KeyReference[Key, *Device, rack.Key]",
					"innerRack: gorp.NewKeyReference(",
					`Name:     "inner.rack",`,
					"e.Inner = slices.DeleteFunc(",
					"i.innerRack,",
				)
			},
		)

		Describe("weak and direction", func() {
			It(
				"Should reset a weak key that holds none at zero in its Detach",
				func() {
					generate(`
				Chan struct {
					channel channel.Key = 0 @ref on_delete weak @ref kind use
				}
			`, `
				channels Chan[]
			`).
						ToContain(
							`Name:     "channels.channel",`,
							"OnDelete: gorp.Weak,",
							"if v1.Channel != 0 {",
							"Detach: func(e *ReadConfig, t channel.Key) {",
							"if e.Channels[i2].Channel == t {",
							"e.Channels[i2].Channel = 0",
						).
						ToNotContain(`"slices"`, "Tag:")
				},
			)

			It("Should drop the element of a required weak key in its Detach", func() {
				generate(`
				Binding struct {
					name    string
					channel channel.Key @ref on_delete weak @ref kind use
				}
			`, `
				bindings Binding[]
			`).
					ToContain(
						"OnDelete: gorp.Weak,",
						"e.Bindings = slices.DeleteFunc(e.Bindings, func(v2 Binding) bool {",
						"if v2.Channel == t {",
					)
			})

			It("Should write the direction of a nested reference into its tag", func() {
				generate(`
				Chan struct {
					channel channel.Key = 0 {
						@ref on_delete restrict
						@ref kind      use
						@ref direction write
					}
				}
			`, `
				channels Chan[]
			`).
					ToContain(
						`Name:     "channels.channel",`,
						"Tag:      2, // direction write",
					)
			})

			It(
				"Should give the direction of a field to every reference below it",
				func() {
					content := MustContentOf(MustGenerate(config(`
				Chan struct {
					state   channel.Key = 0 @ref on_delete weak @ref kind use
					command channel.Key = 0 @ref on_delete weak @ref kind use
				}
				Group struct {
					channels Chan[]
				}
			`, `
				group Group @ref direction read
			`), "modbus", loader, p), "retrieve.gen.go")
					Expect(strings.Count(content, "Tag:      1, // direction read")).
						To(Equal(2))
					Expect(
						content,
					).To(ContainSubstring(`Name:     "group.channels.state",`))
					Expect(
						content,
					).To(ContainSubstring(`Name:     "group.channels.command",`))
				},
			)

			It(
				"Should give each variant its own reference when the variants give "+
					"one reference two directions",
				func() {
					content := MustContentOf(MustGenerate(config(`
				Port union on type {
					input {
						channel channel.Key = 0 {
							@ref on_delete weak
							@ref kind      use
							@ref direction read
						}
					}
					output {
						channel channel.Key = 0 {
							@ref on_delete weak
							@ref kind      use
							@ref direction write
						}
					}
				}
			`, `
				ports Port[]
			`), "modbus", loader, p), "retrieve.gen.go")
					in := strings.Index(content, `Name:     "ports.input.channel",`)
					out := strings.Index(content, `Name:     "ports.output.channel",`)
					Expect(in).To(BeNumerically(">=", 0))
					Expect(out).To(BeNumerically(">", in))
					Expect(content).ToNot(ContainSubstring(`"ports.channel"`))
					read, write := content[in:out], content[out:]
					Expect(read).To(ContainSubstring("Tag:      1, // direction read"))
					Expect(read).To(ContainSubstring("case InputPort:"))
					Expect(read).ToNot(ContainSubstring("case OutputPort:"))
					Expect(write).
						To(ContainSubstring("Tag:      2, // direction write"))
					Expect(write).To(ContainSubstring("case OutputPort:"))
					Expect(write).ToNot(ContainSubstring("case InputPort:"))
				},
			)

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

	Describe("weak and direction on a retrieved type", func() {
		It("Should register a weak reference with no Detach", func() {
			resp := MustGenerate(device(`
			spare rack.Key @ref on_delete weak @ref kind use
		`), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(
					`Name:     "spare",`,
					"OnDelete: gorp.Weak,",
					"return []rack.Key{e.Spare}",
				).
				ToNotContain("Detach:", "Tag:")
		})

		It("Should clear a weak reference that can hold none in its Detach", func() {
			resp := MustGenerate(device(`
			spare rack.Key? @ref on_delete weak @ref kind use
		`), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(
					"OnDelete: gorp.Weak,",
					"Detach: func(e *Device, _ rack.Key) { e.Spare = nil },",
				).
				ToBeValidGoSource()
		})

		It("Should write the direction of a reference into its tag", func() {
			resp := MustGenerate(device(`
			spare rack.Key {
				@ref on_delete restrict
				@ref kind      use
				@ref direction read
			}
		`), "device", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToContain(`Name:     "spare",`, "Tag:      1, // direction read").
				ToBeValidGoSource()
		})

		It(
			"Should give the direction of a top-level field to the references below it",
			func() {
				resp := MustGenerate(device(`
			inner Inner[] @ref direction write
		`)+`
			Inner struct {
				rack rack.Key @ref on_delete weak @ref kind use
			}
		`, "device", loader, p)
				ExpectContent(resp, "retrieve.gen.go").
					ToContain(
						`Name:     "inner.rack",`,
						"OnDelete: gorp.Weak,",
						"Tag:      2, // direction write",
					).
					ToNotContain("func MatchInners(").
					ToBeValidGoSource()
			},
		)
	})
})
