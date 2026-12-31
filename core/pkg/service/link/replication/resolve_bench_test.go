// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gmeasure"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// SCRATCH, never committed: 10,000 channels in 1,000 folders, 1,000 entries of except.
var _ = Describe("MEASURE", func() {
	It("Should time Resolve and Draft", func(ctx SpecContext) {
		tx := DeferClose(core.DB.OpenTx())
		var except []resource.ID
		channels := make([]channel.Channel, 0, 10000)
		for i := range 1000 {
			f := createFolder(ctx, tx, fmt.Sprintf("Folder_%d", i), nil)
			if i < 500 {
				except = append(except, group.ResourceID(f))
			}
			for j := range 10 {
				channels = append(channels, channel.Channel{
					Name: fmt.Sprintf(
						"c_%d_%d",
						i,
						j,
					),
					DataType: telem.Float64T,
					Group:    &f,
				})
			}
		}
		Expect(core.Channel.NewWriter(tx).CreateMany(ctx, &channels)).To(Succeed())
		for i := 5000; i < 5500; i++ {
			except = append(except, channels[i].ResourceID())
		}
		r := replication.Rule{Link: plant, Except: except, Samples: every()}
		start := time.Now()
		Expect(svc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		fmt.Printf("MEASURE create %v\n", time.Since(start))
		e := gmeasure.NewExperiment("replication")
		for range 20 {
			e.MeasureDuration("resolve", func() {
				Expect(
					MustSucceed(svc.Resolve(ctx, tx, plant)).Copied,
				).To(HaveLen(4500))
			})
			e.MeasureDuration(
				"draft, stored entries",
				func() { MustSucceed2(svc.Draft(ctx, tx, r)) },
			)
			e.MeasureDuration("draft, new entries", func() {
				d := r
				d.Link = cloud
				MustSucceed2(svc.Draft(ctx, tx, d))
			})
		}
		fmt.Println("MEASURE\n" + e.String())
	})
})
