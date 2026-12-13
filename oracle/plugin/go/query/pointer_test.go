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
	"go/format"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/go/query"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pointer entries", func() {
	var (
		loader  *MockFileLoader
		pointer *query.Plugin
		value   *query.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		opts := query.DefaultOptions()
		value = query.New(opts)
		opts.PointerEntries = true
		pointer = query.New(opts)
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

			Type enum {
				device = "device"
				group  = "group"
				rack   = "rack"
			}

			ID struct {
				type Type
				key  string
			}
		`)
		loader.Add("schemas/group", `
			import "schemas/resource"

			@go output "core/pkg/service/group"

			Key = uuid

			Group struct {
				key   Key {
					@key
				}
				name  string
				scope resource.Type

				@resource type "group"
			}
		`)
		loader.Add("schemas/swatch", `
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
		`)
	})

	const device = `
		import "schemas/rack"
		import "schemas/label"
		import "schemas/resource"
		import "schemas/group"

		@go output "core/pkg/service/device"

		Key = string

		Device struct {
			key      Key {
				@key
			}
			name     string {
				@index sorted
				@search
			}
			username string {
				@filter
				@index lookup
			}
			serial   string? {
				@filter
				@index unique
			}
			resource string {
				@index unique
			}
			internal bool {
				@filter
			}
			author   uuid {
				@filter scalar
			}
			tags     string[]? {
				@filter
			}
			note     string {
				@search secondary
			}
			group    group.Key? {
				@group scope device
				@group namespaced
			}
			rack     rack.Key @ref on_delete restrict @ref kind use
			labels   label.Key[] @ref on_delete detach @ref kind use
			shelf    rack.Key? @ref on_delete detach @ref kind use
			owners   resource.ID[] {
				@ref {
					on_delete detach
					kind      use
					types     rack
				}
			}
			@resource type "device"
			@retrieve
		}
	`

	// generate returns the retrieve file that p generates from source, formatted as
	// oracle sync formats it.
	generate := func(p plugin.Plugin, source, namespace string) string {
		GinkgoHelper()
		resp := MustGenerate(source, namespace, loader, p)
		raw := MustContentOf(resp, "retrieve.gen.go")
		return string(MustSucceed(format.Source([]byte(raw))))
	}

	// expectDerefs expects each function that Gorp passes a pointer to an entry of the
	// Go type name to read the entry into e first.
	expectDerefs := func(content, name string) {
		GinkgoHelper()
		params := strings.Count(content, "pe **"+name)
		Expect(params).To(BeNumerically(">", 0))
		Expect(strings.Count(content, "e := *pe\n")).To(Equal(params))
	}

	It("Should hold pointer entries in every Gorp type", func() {
		content := generate(pointer, device, "device")
		Expect(content).To(And(
			ContainSubstring("gorp gorp.Retrieve[Key, *Device]"),
			ContainSubstring("name     *gorp.SortedIndex[Key, *Device, string]"),
			ContainSubstring("username *gorp.LookupIndex[Key, *Device, string]"),
			ContainSubstring("serial   *gorp.UniqueIndex[Key, *Device, string]"),
			ContainSubstring("rack     *gorp.KeyReference[Key, *Device, rack.Key]"),
			ContainSubstring("owners   *gorp.TargetReference[Key, *Device]"),
			ContainSubstring("search   *gorp.SearchIndex[Key, *Device]"),
			ContainSubstring("sibling  *gorp.UniqueIndex[Key, *Device, group.Sibling]"),
			ContainSubstring("sibling: group.NewMemberIndex[Key, *Device]("),
			ContainSubstring(
				"gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Device, rack.Key]{",
			),
			ContainSubstring(
				"gorp.NewTargetReference(gorp.TargetReferenceConfig[Key, *Device]{",
			),
			ContainSubstring("search: gorp.NewWeightedSearchIndex[Key, *Device]("),
			ContainSubstring("func (i indexes) all() []gorp.Index[Key, *Device] {"),
			ContainSubstring(
				"func (i indexes) references() []gorp.Reference[Key, *Device] {",
			),
			ContainSubstring(
				"type Order func(r Retrieve) gorp.OrderQuery[Key, *Device]",
			),
			ContainSubstring("type Filter = gorp.BoundFilter[Retrieve, Key, *Device]"),
			ContainSubstring("return gorp.MatchKeys[Key, *Device](keys...)"),
			ContainSubstring("return gorp.AndBound[Retrieve, Key, *Device](fs...)"),
			ContainSubstring("table *gorp.Table[Key, *Device],"),
			ContainSubstring(") gorp.Update[Key, *Device] {"),
		))
		Expect(content).ToNot(Or(
			ContainSubstring("[Key, Device"),
			ContainSubstring("func(e *Device"),
		))
		expectDerefs(content, "Device")
	})

	It("Should read each entry in its callbacks through a pointer", func() {
		content := generate(pointer, device, "device")
		Expect(content).To(And(
			ContainSubstring(`func(pe **Device) string {
				e := *pe
				return compare.TextKey(string(e.Name))
			},`),
			ContainSubstring(`func(pe **Device) (string, bool) {
				e := *pe
				if e.Serial == nil {`),
			ContainSubstring(`func(pe **Device) (string, bool) {
				e := *pe
				return e.Resource, true
			},`),
			ContainSubstring(`Targets: func(pe **Device) []rack.Key {
				e := *pe
				return []rack.Key{e.Rack}
			},`),
			ContainSubstring(`Detach: func(pe **Device, _ rack.Key) {
				e := *pe
				e.Shelf = nil
			},`),
			ContainSubstring(`Locate: func(pe **Device, t gorp.Target) []string {
				e := *pe
				for i, v := range e.Owners {`),
			ContainSubstring(`				pe **Device,
				to map[rack.Key]rack.Key,
			) error {
				e := *pe`),
			ContainSubstring(`func(pe **Device) group.Sibling {
				e := *pe
				var s group.Sibling`),
			ContainSubstring(
				`return gorp.Match(func(_ gorp.Context, pe **Device) (bool, error) {
			e := *pe
			return e.Internal == v, nil
		})`,
			),
		))
	})

	It("Should edit an entry in place in a generated update", func() {
		Expect(generate(pointer, device, "device")).To(ContainSubstring(
			`Change(func(_ gorp.Context, e *Device) *Device {
			e.Shelf = v
			return e
		})`,
		))
	})

	It("Should keep values at the Retrieve methods", func() {
		Expect(generate(pointer, device, "device")).To(And(
			ContainSubstring(
				`func Match(f func(ctx gorp.Context, r Retrieve, e *Device) (bool, error)) Filter {
	return gorp.MatchBound[Retrieve, Key, *Device](
		func(ctx gorp.Context, r Retrieve, e **Device) (bool, error) {
			return f(ctx, r, *e)
		},
	)
}`,
			),
			ContainSubstring(`func (r Retrieve) Entry(e *Device) Retrieve {
	r.gorp = gorp.BindValue(r.gorp, e)
	return r
}`),
			ContainSubstring(`func (r Retrieve) Entries(es *[]Device) Retrieve {
	r.gorp = gorp.BindValues(r.gorp, es)
	return r
}`),
		))
	})

	It("Should keep value entries when the flag is off", func() {
		content := generate(value, device, "device")
		Expect(content).To(And(
			ContainSubstring("gorp gorp.Retrieve[Key, Device]"),
			ContainSubstring(`Targets: func(e *Device) []rack.Key {
				return []rack.Key{e.Rack}
			},`),
			ContainSubstring("return gorp.MatchBound[Retrieve, Key, Device](f)"),
			ContainSubstring("r.gorp = r.gorp.Entry(e)"),
			ContainSubstring("r.gorp = r.gorp.Entries(es)"),
		))
		Expect(content).ToNot(Or(
			ContainSubstring("*Device]"),
			ContainSubstring("pe **"),
			ContainSubstring("BindValue"),
		))
	})

	It("Should read an inlined target into a value", func() {
		content := generate(pointer, `
			import "schemas/swatch"

			@go output "core/pkg/service/modbus"

			ReadConfig struct {
				key  uuid {
					@key
				}
				fill swatch.Ref?
				@retrieve references
			}
		`, "modbus")
		Expect(content).To(And(
			ContainSubstring(
				"func readConfigReferences() []gorp.Reference[uuid.UUID, *ReadConfig] {",
			),
			ContainSubstring(
				"gorp.NewKeyReference(gorp.KeyReferenceConfig[uuid.UUID, *ReadConfig, swatch.Key]{",
			),
			ContainSubstring(`				pe **ReadConfig,
				t swatch.Key,
			) error {
				e := *pe
				var target swatch.Swatch
				if err := gorp.BindValue(
					gorp.NewRetrieve[swatch.Key, *swatch.Swatch]().Where(gorp.MatchKeys[swatch.Key, *swatch.Swatch](t)),
					&target,
				).Exec(ctx, tx); err != nil {
					return err
				}`),
			ContainSubstring("e.Fill.Variant = target.Inline()"),
		))
		expectDerefs(content, "ReadConfig")
	})

	It("Should order a generic type over pointers", func() {
		content := generate(pointer, `
			@go output "core/pkg/service/event"

			Event struct<D?> {
				key     uuid   { @key }
				name    string { @index sorted }
				details D
				@retrieve indexes
			}
		`, "event")
		Expect(content).To(And(
			ContainSubstring(
				"type Order[D any] func(r Retrieve[D]) gorp.OrderQuery[uuid.UUID, *Event[D]]",
			),
			ContainSubstring(
				"return func(r Retrieve[any]) gorp.OrderQuery[uuid.UUID, *Event[any]] {",
			),
			ContainSubstring("name *gorp.SortedIndex[uuid.UUID, *Event[any], string]"),
		))
		expectDerefs(content, "Event[any]")
	})
})
