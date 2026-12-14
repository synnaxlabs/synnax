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

	// squash joins the words of s with single spaces, so that a match does not depend
	// on how gofmt aligns or indents the code.
	squash := func(s string) string { return strings.Join(strings.Fields(s), " ") }

	// contain matches content that holds code, however gofmt laid it out.
	contain := func(code string) OmegaMatcher { return ContainSubstring(squash(code)) }

	// generate returns the retrieve file that p generates from source, formatted as
	// oracle sync formats it, with its words joined by single spaces.
	generate := func(p plugin.Plugin, source, namespace string) string {
		GinkgoHelper()
		resp := MustGenerate(source, namespace, loader, p)
		raw := MustContentOf(resp, "retrieve.gen.go")
		return squash(string(MustSucceed(format.Source([]byte(raw)))))
	}

	// expectDerefs expects each function that Gorp passes a pointer to an entry of the
	// Go type name to read the entry into e first.
	expectDerefs := func(content, name string) {
		GinkgoHelper()
		params := strings.Count(content, "pe **"+name)
		Expect(params).To(BeNumerically(">", 0))
		Expect(strings.Count(content, "e := *pe")).To(Equal(params))
	}

	It("Should hold pointer entries in every Gorp type", func() {
		content := generate(pointer, device, "device")
		Expect(content).To(And(
			contain("gorp gorp.Retrieve[Key, *Device]"),
			contain("name     *gorp.SortedIndex[Key, *Device, string]"),
			contain("username *gorp.LookupIndex[Key, *Device, string]"),
			contain("serial   *gorp.UniqueIndex[Key, *Device, string]"),
			contain("rack     *gorp.KeyReference[Key, *Device, rack.Key]"),
			contain("owners   *gorp.TargetReference[Key, *Device]"),
			contain("search   *gorp.SearchIndex[Key, *Device]"),
			contain("sibling  *gorp.UniqueIndex[Key, *Device, group.Sibling]"),
			contain("sibling: group.NewMemberIndex[Key, *Device]("),
			contain(
				"gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Device, rack.Key]{",
			),
			contain(
				"gorp.NewTargetReference(gorp.TargetReferenceConfig[Key, *Device]{",
			),
			contain("search: gorp.NewWeightedSearchIndex[Key, *Device]("),
			contain("func (i indexes) all() []gorp.Index[Key, *Device] {"),
			contain(
				"func (i indexes) references() []gorp.Reference[Key, *Device] {",
			),
			contain(
				"type Order func(r Retrieve) gorp.OrderQuery[Key, *Device]",
			),
			contain("type Filter = gorp.BoundFilter[Retrieve, Key, *Device]"),
			contain("return gorp.MatchKeys[Key, *Device](keys...)"),
			contain("return gorp.AndBound[Retrieve, Key, *Device](fs...)"),
			contain("table *gorp.Table[Key, *Device],"),
			contain(") gorp.Update[Key, *Device] {"),
		))
		Expect(content).ToNot(Or(
			contain("[Key, Device"),
			contain("func(e *Device"),
		))
		expectDerefs(content, "Device")
	})

	It("Should read each entry in its callbacks through a pointer", func() {
		content := generate(pointer, device, "device")
		Expect(content).To(And(
			contain(`func(pe **Device) string {
				e := *pe
				return compare.TextKey(string(e.Name))
			},`),
			contain(`func(pe **Device) string {
				e := *pe
				return e.Username
			},`),
			contain(`func(pe **Device) (string, bool) {
				e := *pe
				if e.Serial == nil {`),
			contain(`func(pe **Device) (string, bool) {
				e := *pe
				return e.Resource, true
			},`),
			contain(`Targets: func(pe **Device) []rack.Key {
				e := *pe
				return []rack.Key{e.Rack}
			},`),
			contain(`Detach: func(pe **Device, _ rack.Key) {
				e := *pe
				e.Shelf = nil
			},`),
			contain(`Locate: func(pe **Device, t gorp.Target) []string {
				e := *pe
				for i, v := range e.Owners {`),
			contain(`				pe **Device,
				to map[rack.Key]rack.Key,
			) error {
				e := *pe`),
			contain(`func(pe **Device) group.Sibling {
				e := *pe
				var s group.Sibling`),
			contain(
				`return gorp.Match(func(_ gorp.Context, pe **Device) (bool, error) {
			e := *pe
			return e.Internal == v, nil
		})`,
			),
		))
	})

	It("Should edit an entry in place in a generated update", func() {
		Expect(generate(pointer, device, "device")).To(contain(
			`Change(func(_ gorp.Context, e *Device) *Device {
			e.Shelf = v
			return e
		})`,
		))
	})

	It("Should keep values at the Retrieve methods", func() {
		Expect(generate(pointer, device, "device")).To(And(
			contain(
				`func Match(f func(ctx gorp.Context, r Retrieve, e *Device) (bool, error)) Filter {
	return gorp.MatchBound[Retrieve, Key, *Device](
		func(ctx gorp.Context, r Retrieve, e **Device) (bool, error) {
			return f(ctx, r, *e)
		},
	)
}`,
			),
			contain(`func (r Retrieve) Entry(e *Device) Retrieve {
	r.gorp = gorp.BindValue(r.gorp, e)
	return r
}`),
			contain(`func (r Retrieve) Entries(es *[]Device) Retrieve {
	r.gorp = gorp.BindValues(r.gorp, es)
	return r
}`),
		))
	})

	It("Should keep value entries when the flag is off", func() {
		content := generate(value, device, "device")
		Expect(content).To(And(
			contain("gorp gorp.Retrieve[Key, Device]"),
			contain(`Targets: func(e *Device) []rack.Key {
				return []rack.Key{e.Rack}
			},`),
			contain("return gorp.MatchBound[Retrieve, Key, Device](f)"),
			contain("r.gorp = r.gorp.Entry(e)"),
			contain("r.gorp = r.gorp.Entries(es)"),
		))
		Expect(content).ToNot(Or(
			contain("*Device]"),
			contain("pe **"),
			contain("BindValue"),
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
			contain(
				"func readConfigReferences() []gorp.Reference[uuid.UUID, *ReadConfig] {",
			),
			contain(
				"gorp.NewKeyReference(gorp.KeyReferenceConfig[uuid.UUID, *ReadConfig, swatch.Key]{",
			),
			contain(`				pe **ReadConfig,
				t swatch.Key,
			) error {
				e := *pe
				var target swatch.Swatch
				if err := gorp.BindValue(
					gorp.NewRetrieve[swatch.Key, *swatch.Swatch]().
						Where(gorp.MatchKeys[swatch.Key, *swatch.Swatch](t)),
					&target,
				).Exec(ctx, tx); err != nil {
					return err
				}`),
			contain("e.Fill.Variant = target.Inline()"),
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
			contain(
				"type Order[D any] func(r Retrieve[D]) gorp.OrderQuery[uuid.UUID, *Event[D]]",
			),
			contain(
				"return func(r Retrieve[any]) gorp.OrderQuery[uuid.UUID, *Event[any]] {",
			),
			contain("name *gorp.SortedIndex[uuid.UUID, *Event[any], string]"),
		))
		expectDerefs(content, "Event[any]")
	})
})
