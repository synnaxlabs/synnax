// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the new names of time channels that stay", func() {
	// The upgrade writes each FreeName in the texts before RetireIndexes gives it. A
	// stopped text still has the old names, and must find no channel there.
	It("Should give each one the FreeName from before and free the old names", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		cfg, _ := serviceConfig(ctx, node, node.DB)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		// The order of a set is random, so one pair alone could pass by chance.
		const pairs = 8
		var (
			want = make(map[channel.Key]string, 2*pairs)
			keys = make(channel.Keys, 0, 2*pairs)
			old  = make([]string, 0, 2*pairs)
		)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			for i := range pairs {
				for _, suffix := range []string{"", "_2"} {
					ch := channel.Channel{
						Name:     fmt.Sprintf("clock_%c%s", 'a'+i, suffix),
						DataType: telem.TimestampT,
					}
					if err := w.Create(ctx, &ch); err != nil {
						return err
					}
					StageIndexFacts(ctx, tx, ch.Key())
					keys, old = append(keys, ch.Key()), append(old, ch.Name)
				}
			}
			for _, key := range keys {
				name, err := w.FreeName(ctx, key, nil)
				if err != nil {
					return err
				}
				want[key] = name
			}
			return w.RetireIndexes(ctx, nil, nil, nil, nil, want)
		})).To(Succeed())
		var chs []channel.Channel
		Expect(svc.NewRetrieve().Where(channel.MatchPaths(old...)).
			Entries(&chs).Exec(ctx, node.DB)).To(Succeed())
		Expect(chs).To(BeEmpty())
		for key, name := range want {
			var ch channel.Channel
			Expect(svc.NewRetrieve().Where(channel.MatchKeys(key)).
				Entry(&ch).Exec(ctx, node.DB)).To(Succeed())
			Expect(ch.Name).To(Equal(name))
		}
	})
})
