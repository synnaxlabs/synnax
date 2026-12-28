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
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the lists of an imported older Arc file", func() {
	It("Should write in quotes the path of a channel that the text writes by a bare "+
		"name, and list the channel", func(ctx SpecContext) {
		stand := MustSucceed(groupSvc.CreateOrRetrieve(
			ctx,
			"Stand "+rand.Text(),
			resource.TypeChannel,
		))
		src, dst := channeltestutil.UniqueChannelName(), channeltestutil.UniqueChannelName()
		top, nested := createNested(ctx, src, dst, stand.Key)
		key := importOlderArc(ctx, "arc", "lists", src+" -> "+dst)
		Expect(storedText(ctx, key)).
			To(Equal(src + " -> '" + stand.Name + "." + dst + "'"))
		// The compile after the create stores the lists of the stored text.
		Eventually(ctx, func(g Gomega) {
			var a arc.Arc
			g.Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			g.Expect(a.Base().Reads).To(Equal([]channel.Key{top.Key()}))
			g.Expect(a.Base().Writes).To(Equal([]channel.Key{nested.Key()}))
		}).Should(Succeed())
	})
})
