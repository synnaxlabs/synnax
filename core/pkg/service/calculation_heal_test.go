// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"fmt"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation heal", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	It("Should move the primary input to the new channel with no Repick", func(
		ctx SpecContext,
	) {
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		create := func(name string) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		a := create(UniqueChannelName())
		c := calculation.Calculation{
			Expression: fmt.Sprintf("return %s.%s * 2", g.Name, a.Name),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&c,
				channel.Channel{Name: UniqueChannelName(), Group: &g.Key},
			)
			return err
		})).To(Succeed())
		Expect(c.Primary).To(Equal(new(a.Key())))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, a.Key(), false)
		})).To(Succeed())
		var (
			mu      sync.Mutex
			repicks []calculation.Repick
		)
		disconnect := db.Observe().OnChange(func(_ context.Context, cm gorp.Commit) {
			mu.Lock()
			defer mu.Unlock()
			repicks = append(repicks, layer.Calculation.Repicks(cm)...)
		})
		healed := create(a.Name)
		disconnect()
		var stored calculation.Calculation
		Expect(layer.Calculation.NewRetrieve().
			Where(calculation.MatchKeys(c.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Primary).To(Equal(new(healed.Key())))
		mu.Lock()
		defer mu.Unlock()
		Expect(repicks).To(BeEmpty())
	})
})
