// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *master.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(master.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should name masters by their key and resource type", func() {
		key := uuid.New()
		Expect(master.ResourceID(key)).To(Equal(resource.ID{
			Type: resource.TypeEtherCATMaster,
			Key:  key.String(),
		}))
	})

	newMaster := func() master.Master {
		return master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus",
			Interface: "e" + uuid.New().String()[:8],
		}
	}

	svctestutil.ItPublishesEntries(
		"master",
		func() svctestutil.Entries[master.Master, master.Action, master.Writer] {
			return svctestutil.Entries[master.Master, master.Action, master.Writer]{
				Signals:   env,
				Channel:   "sy_ethercat_master",
				NewWriter: svc.NewWriter,
				New:       newMaster,
				SetName: func(name string) master.Action {
					return master.NewSetAction(
						master.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
