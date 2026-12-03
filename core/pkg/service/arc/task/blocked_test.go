// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/control"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
)

var _ = Describe("blocked", func() {
	It(
		"Should keep a transfer that lands between the read and the seed",
		func(ctx SpecContext) {
			b := newBlocked("task", runtime.Dependencies{
				Writes: set.New[channel.Key](1),
				Names:  map[channel.Key]string{1: "cmd"},
			})
			newer := control.State{
				Subject:   control.Subject{Key: "second", Name: "Schematic 2"},
				Resource:  1,
				Authority: 200,
			}
			b.apply(ctx, control.Update{Transfers: []control.Transfer{{To: &newer}}})
			b.seed([]control.State{{
				Subject:   control.Subject{Key: "first", Name: "Schematic 1"},
				Resource:  1,
				Authority: 100,
			}})
			b.start()
			Expect(b.warning().Description).To(Equal(
				"Schematic 2 controls cmd[200]. Release these channels or raise the " +
					"authority of the task.",
			))
		},
	)
})
