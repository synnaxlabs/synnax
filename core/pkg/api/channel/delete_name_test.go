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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// oldDelete runs the delete of the route before it went through impact.Apply, in a
// transaction that it then aborts, and returns its error.
func oldDelete(
	ctx SpecContext,
	db *gorp.DB,
	svc *channel.Service,
	req apichannel.DeleteRequest,
) error {
	GinkgoHelper()
	tx := db.OpenTx()
	defer func() { Expect(tx.Close()).To(Succeed()) }()
	if len(req.Keys) > 0 {
		if err := Delete(ctx, svc, tx, req.Keys...); err != nil {
			return err
		}
	}
	if len(req.Names) > 0 {
		return svc.NewWriter(tx).DeleteManyByHandles(ctx, req.Names, false)
	}
	return nil
}

var _ = Describe("Delete by key and by name", func() {
	// retriever returns ctx with a new subject that can retrieve each channel of l, so
	// a delete can name them.
	retriever := func(
		ctx SpecContext,
		db *gorp.DB,
		l *service.Layer,
	) freighter.Context {
		GinkgoHelper()
		u := CreateUser(ctx, db, l)
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			l.RBAC,
			l.User,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeChannel},
		))
		return AuthedCtx(ctx, u)
	}

	It("Should delete a channel named by key and another named by name, as it did "+
		"before", func(ctx SpecContext) {
		index := createStored(ctx, telem.TimestampT)
		data := createStored(ctx, telem.Float32T)
		req := apichannel.DeleteRequest{
			Keys:  channel.Keys{data.Key()},
			Names: []string{index.Handle},
		}
		Expect(oldDelete(ctx, db, channelSvc, req)).To(Succeed())
		subject := retriever(ctx, db, layer)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := apiSvc.Delete(subject, tx, req)
			return err
		})).To(Succeed())
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchKeys(index.Key(), data.Key())).
			Count(ctx, db)).To(BeZero())
	})

	It("Should name the channel that it named before when a task holds two deleted "+
		"channels", func(ctx SpecContext) {
		a, b := createChannel(ctx, telem.Float32T), createChannel(ctx, telem.Float32T)
		dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		tsk := modbustestutil.NewReadTask(dev.Key, a.Key())
		channels, ok := tsk.Config["channels"].([]any)
		Expect(ok).To(BeTrue())
		tsk.Config["channels"] = append(channels, map[string]any{
			"type":    "coil",
			"key":     UniqueChannelName(),
			"address": 1,
			"channel": b.Key(),
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		req := apichannel.DeleteRequest{Keys: channel.Keys{b.Key(), a.Key()}}
		want := oldDelete(ctx, db, channelSvc, req)
		Expect(want).To(MatchError(validate.ErrValidation))
		Expect(deleteChannels(AuthedCtx(ctx, author), req)).Error().
			To(MatchError(want))
	})

	Describe("License limit", Ordered, func() {
		var (
			limited   *service.Layer
			limitedDB *gorp.DB
			svc       *apichannel.Service
			over      channel.Channel
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			limitedDB = node.DB
			signer := svctestutil.NewSigner()
			lic := svctestutil.NewLicense()
			limited = MustOpenContext(
				svclayer.Open(ctx, node, service.LayerConfig{
					License: license.ServiceConfig{
						Key:     signer.Sign(lic),
						Anchors: signer.Anchors,
					},
				}),
			)
			svc = MustSucceed(apichannel.NewService(apichannel.ServiceConfig{
				DB:          limitedDB,
				RBAC:        limited.RBAC,
				Channel:     limited.Channel,
				Calculation: limited.Calculation,
				Holders:     limited.TaskHolders,
				TaskPoints:  limited.TaskPoints,
				Impact:      limited.Impact,
				Tree:        limited.Tree,
			}))
			for range 2 {
				over = channel.Channel{
					Handle:     UniqueChannelName(),
					DataType: telem.TimestampT,
				}
				Expect(limitedDB.WithTx(ctx, func(tx gorp.Tx) error {
					return limited.Channel.NewWriter(tx).Create(ctx, &over)
				})).To(Succeed())
			}
			// A newer license with one channel fewer than the Core holds puts the last
			// channel over the limit, as a renewal with a lower cap does.
			smaller := svctestutil.NewLicense()
			smaller.Iat = lic.Iat + 1
			smaller.Channels = limited.Channel.CountLimited() - 1
			MustSucceed(limited.License.Activate(ctx, signer.Sign(smaller)))
		})

		It("Should delete a channel over the license limit by name as it did before",
			func(ctx SpecContext) {
				req := apichannel.DeleteRequest{Names: []string{over.Handle}}
				Expect(oldDelete(ctx, limitedDB, limited.Channel, req)).To(Succeed())
				subject := retriever(ctx, limitedDB, limited)
				Expect(limitedDB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.Delete(subject, tx, req)
					return err
				})).To(Succeed())
				Expect(MustSucceed(limited.Channel.NewRetrieve().
					Where(channel.MatchKeys(over.Key())).
					Exists(ctx, limitedDB))).To(BeFalse())
			})
	})
})
