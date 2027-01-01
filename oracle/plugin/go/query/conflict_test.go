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
	"github.com/synnaxlabs/oracle/plugin/go/query"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Go Query import conflicts", func() {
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
		`, "node", loader, query.New(query.DefaultOptions()))
		ExpectContent(resp, "retrieve.gen.go").
			ToBeValidGoSource().
			ToContain(
				`prototypes "github.com/synnaxlabs/synnax/core/proto/types"`,
				`"github.com/synnaxlabs/x/types"`,
				"func MatchKeys(keys ...types.Uint12) Filter",
				"func MatchKinds(vals ...prototypes.Kind) Filter",
			)
	})

	It("Should name two packages for the folder above their major version", func() {
		loader := NewMockFileLoader().
			Add("schemas/frames", `
				@go output "core/frame/work/v2"

				Kind uint32
			`).
			Add("schemas/nets", `
				@go output "core/net/work/v2"

				Kind uint32
			`)
		resp := MustGenerate(`
			import "schemas/frames"
			import "schemas/nets"

			@go output "core/pkg/service/node"

			Node struct {
				key   uint32 {
					@key
				}
				frame frames.Kind {
					@filter
				}
				net   nets.Kind {
					@filter
				}
				@retrieve
			}
		`, "node", loader, query.New(query.DefaultOptions()))
		ExpectContent(resp, "retrieve.gen.go").
			ToBeValidGoSource().
			ToContain(
				`framework "github.com/synnaxlabs/synnax/core/frame/work/v2"`,
				`network "github.com/synnaxlabs/synnax/core/net/work/v2"`,
				"func MatchFrames(vals ...framework.Kind) Filter",
				"func MatchNets(vals ...network.Kind) Filter",
			)
	})
})
