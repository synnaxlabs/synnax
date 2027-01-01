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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gotypes "github.com/synnaxlabs/oracle/plugin/go/types"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Go Types import conflicts", func() {
	It("Should rename a package that has the name of an external package", func() {
		loader := NewMockFileLoader().Add("schemas/kinds", `
			@go output "core/proto/types"

			Kind uint32
		`)
		resp := MustGenerate(`
			import "schemas/kinds"

			@go output "core/pkg/service/node"

			Node struct {
				key  uint12 {
					@key
				}
				kind kinds.Kind {
					@filter
				}
				@retrieve
			}
		`, "node", loader, gotypes.New(gotypes.DefaultOptions()))
		ExpectContent(resp, "types.gen.go").
			ToBeValidGoSource().
			ToContain(
				`prototypes "github.com/synnaxlabs/synnax/core/proto/types"`,
				`"github.com/synnaxlabs/x/types"`,
				"Key types.Uint12",
				"Kind prototypes.Kind",
			)
	})

	It("Should rename a package that has the name above a major version", func() {
		loader := NewMockFileLoader().Add("schemas/shapes", `
			@go output "core/geo/json"

			Shape struct {
				name string
			}
		`)
		resp := MustGenerate(`
			import "schemas/shapes"

			@go output "core/pkg/service/node"

			Kind enum {
				area = "area"
				line = "line"
			}

			Place union on kind Kind {
				area {
					shape shapes.Shape
				}
				line {
					shape shapes.Shape
				}
			}
		`, "node", loader, gotypes.New(gotypes.DefaultOptions()))
		ExpectContent(resp, "node/types.gen.go").
			ToBeValidGoSource().
			ToContain(
				`"encoding/json/v2"`,
				`geojson "github.com/synnaxlabs/synnax/core/geo/json"`,
				"geojson.Shape",
				"json.Unmarshal(",
			)
	})
})

var _ = Describe("RenderResolved", func() {
	const outputPath = "core/pkg/service/node"
	conflicts := map[string][]string{"work": {"core/frame/work", "core/net/work"}}

	It("Should return the first content when no import conflicts", func() {
		calls := 0
		Expect(MustSucceed(gotypes.RenderResolved(outputPath, "",
			func(overrides map[string]string) ([]byte, map[string][]string, error) {
				calls++
				Expect(overrides).To(BeNil())
				return []byte("content"), nil, nil
			},
		))).To(Equal([]byte("content")))
		Expect(calls).To(Equal(1))
	})

	It("Should render again with an alias for each package in conflict", func() {
		Expect(MustSucceed(gotypes.RenderResolved(outputPath, "",
			func(overrides map[string]string) ([]byte, map[string][]string, error) {
				if overrides == nil {
					return []byte("first"), conflicts, nil
				}
				Expect(overrides).To(Equal(map[string]string{
					"core/frame/work": "framework",
					"core/net/work":   "network",
				}))
				return []byte("second"), nil, nil
			},
		))).To(Equal([]byte("second")))
	})

	It("Should alias a package in conflict with a major version", func() {
		Expect(MustSucceed(gotypes.RenderResolved(outputPath, "",
			func(overrides map[string]string) ([]byte, map[string][]string, error) {
				if overrides == nil {
					return []byte("first"), map[string][]string{
						"json": {"core/geo/json", "encoding/json/v2"},
					}, nil
				}
				Expect(overrides).To(HaveKeyWithValue("core/geo/json", "geojson"))
				return []byte("second"), nil, nil
			},
		))).To(Equal([]byte("second")))
	})

	It("Should name the output path when a conflict stays", func() {
		Expect(gotypes.RenderResolved(outputPath, "",
			func(map[string]string) ([]byte, map[string][]string, error) {
				return []byte("content"), conflicts, nil
			},
		)).Error().To(MatchError(ContainSubstring(
			"unresolvable import alias conflicts in " + outputPath,
		)))
	})

	DescribeTable("Should return the error of a render",
		func(failOverridden bool) {
			failed := errors.New("render failed")
			Expect(gotypes.RenderResolved(outputPath, "",
				func(overrides map[string]string) ([]byte, map[string][]string, error) {
					if (overrides != nil) == failOverridden {
						return nil, nil, failed
					}
					return []byte("content"), conflicts, nil
				},
			)).Error().To(MatchError(failed))
		},
		Entry("the first", false),
		Entry("the second", true),
	)
})
