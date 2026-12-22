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
	"crypto/rand"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a kept bare name after its folder is renamed", func() {
	It("Should keep refusing a bare name in a raw format string that cannot hold its "+
		"path, after its folder is renamed and a top-level channel takes the name",
		func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			stand := MustSucceed(groupSvc.CreateOrRetrieve(
				ctx,
				`rig "`+rand.Text()+`"`,
				resource.TypeChannel,
			))
			createChannels(ctx, []channel.Channel{{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
				Group:       &stand.Key,
			}})
			raw := `func f() str { return rf"{` + name + `}" }`
			key := importOlderArc(ctx, "arc", "paths", raw)
			Expect(storedText(ctx, key)).To(Equal(raw))
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(storedHint(name, stand.Name))
			renamed := "stand_" + rand.Text()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Rename(ctx, stand.Key, renamed)
			})).To(Succeed())
			Expect(storedText(ctx, key)).To(Equal(raw))
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(storedHint(name, stand.Name, renamed))
			createChannels(ctx, []channel.Channel{{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			}})
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(storedMoved(name, stand.Name, renamed))
		})
})
