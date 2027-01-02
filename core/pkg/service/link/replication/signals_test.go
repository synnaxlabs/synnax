// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	. "github.com/synnaxlabs/synnax/pkg/service/link/replication/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		line  link.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = svclayer.Start(ctx, node)
		u := apitestutil.CreateUser(ctx, db, layer)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Core.NewWriter(tx).Rename(ctx, "Core A"); err != nil {
				return err
			}
			s := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: "API key"},
			}}
			err := layer.Secret.NewWriter(tx).Create(ctx, &s, []byte("key"))
			if err != nil {
				return err
			}
			l := link.Link{
				Name:   "Plant",
				Route:  link.Route{Variant: link.AnswerRoute{User: u.Key}},
				Secret: s.Base().Key,
			}
			err = layer.Link.NewWriter(tx).Create(ctx, &l)
			line = l.Key
			return err
		})).To(Succeed())
	})

	// A stream of record changes ends at a sample whose record the Core cannot tell.
	DescribeTable("Should tell the record of each sample",
		func(
			ctx SpecContext,
			name string,
			write func(context.Context, gorp.Tx) (resource.ID, error),
		) {
			var ch channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchNames(name)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			responses := svctestutil.OpenStreamer(ctx, layer.Framer, ch.Key())
			var written resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				written, err = write(ctx, tx)
				return err
			})).To(Succeed())
			var res framer.StreamerResponse
			Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
			var records []resource.ID
			for sample := range SeriesAt(res.Frame, 0).Samples() {
				records = append(records, MustSucceed(
					layer.Signals.Records()[ch.Key()].Of(sample),
				))
			}
			Expect(records).To(Equal([]resource.ID{written}))
		},
		Entry("of a set rule", "sy_replication_rule_set", func(
			ctx context.Context,
			tx gorp.Tx,
		) (resource.ID, error) {
			r := replication.Rule{
				Link: line, Everything: true,
				Samples: replication.Samples{Variant: replication.AllSamples{}},
			}
			err := Store(ctx, layer.Replication, tx, &r)
			return replication.ResourceID(r.Key), err
		}),
		Entry("of a set destination", "sy_replication_destination_set", func(
			ctx context.Context,
			tx gorp.Tx,
		) (resource.ID, error) {
			return replication.DestinationID(line), layer.Replication.NewWriter(tx).
				SetDestination(
					ctx, replication.Destination{Link: line, From: telem.SecondTS},
				)
		}),
	)
})
