// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	stltestutil "github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	arcprogram "github.com/synnaxlabs/synnax/pkg/service/arc/program"
	"github.com/synnaxlabs/synnax/pkg/service/arc/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/arc/status"
)

// member is what the compiler reads of a module member, without its documentation and
// argument checks.
type member struct {
	module, name string
	kind         symbol.Kind
	exec         symbol.ExecContext
	trigger      symbol.TriggerBinding
	signature    types.Type
}

func membersOf(modules []*symbol.Symbol) []member {
	var members []member
	for _, mod := range modules {
		for _, m := range mod.Children() {
			members = append(
				members,
				member{mod.Name, m.Name, m.Kind, m.Exec, m.Trigger, m.Type},
			)
		}
	}
	return members
}

var _ = Describe("Core modules", func() {
	It("should match the stand-ins that the Arc docs specs use", func() {
		Expect(membersOf(stltestutil.NewCoreModules())).To(ConsistOf(
			membersOf(slices.Concat(
				status.NewSymbols(),
				arcprogram.NewSymbols(),
				ranges.NewSymbols(),
			)),
		))
	})
})
