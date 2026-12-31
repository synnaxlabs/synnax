// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

func channelsOf(l log.Log) []channel.Key {
	keys := make([]channel.Key, len(l.Channels))
	for i, e := range l.Channels {
		keys[i] = e.Channel
	}
	return keys
}

var _ = Describe("Channel references", func() {
	retrieve := func(ctx SpecContext, db *gorp.DB, key log.Key) log.Log {
		GinkgoHelper()
		var res log.Log
		Expect(gorp.BindValue(gorp.NewRetrieve[log.Key, *log.Log]().
			Where(gorp.MatchKeys[log.Key, *log.Log](key)), &res).
			Exec(ctx, db)).To(Succeed())
		return res
	}

	It(
		"Should keep the entry of a deleted channel, and send no change",
		func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 3))
			first, gone, third := keys[0], keys[1], keys[2]
			l := defaults.Fill(log.Log{
				Project: &proj.Key,
				Name:    "weak",
				Channels: []log.ChannelEntry{
					{Channel: first},
					{Channel: gone, Alias: "gone"},
					{Channel: third},
				},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &l)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, l.Key)
				})).To(Succeed())
			})
			rec := &Recorder[log.Key, log.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, gone, false)
			})).To(Succeed())
			res := retrieve(ctx, db, l.Key)
			Expect(channelsOf(res)).To(Equal([]channel.Key(keys)))
			Expect(res.Channels[1].Alias).To(Equal("gone"))
			Expect(rec.Snapshot()).To(BeEmpty())
			Expect(dispatch(ctx, l.Key, "", []log.Action{
				log.NewSetAction(log.SetPayload{
					Path: []string{"name"}, Value: "after",
				}),
			})).To(Succeed())
			res = retrieve(ctx, db, l.Key)
			Expect(res.Name).To(Equal("after"))
			Expect(channelsOf(res)).To(Equal([]channel.Key(keys)))
		},
	)

	It("Should refuse a channel the Core never issued", func(ctx SpecContext) {
		l := defaults.Fill(log.Log{
			Project:  &proj.Key,
			Name:     "missing",
			Channels: []log.ChannelEntry{{Channel: ch5}, {Channel: 404}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &l)
		})).To(MatchError(
			ContainSubstring("channels.1.channel: channel 404 was never issued"),
		))
	})

	It(
		"Should keep a deleted channel of an imported log",
		func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 2))
			kept, gone := keys[0], keys[1]
			l := defaults.Fill(log.Log{
				Project:  &proj.Key,
				Name:     "export",
				Channels: []log.ChannelEntry{{Channel: kept}, {Channel: gone}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &l)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, l.ResourceID()))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, gone, false)
			})).To(Succeed())
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
					imex.ImportOptions{
						Parent:        proj.ResourceID(),
						RenameIfTaken: true,
					})
				return err
			})).To(Succeed())
			res := retrieve(ctx, db, MustSucceed(uuid.Parse(id.Key)))
			Expect(channelsOf(res)).To(Equal([]channel.Key{kept, gone}))
		},
	)

	It("Should drop channels the Core never issued on open", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		}))
		groups := channeltestutil.OpenGroups(ctx, node.DB)
		channelSvc := channeltestutil.OpenService(ctx, node, statusSvc, groups)
		kept := MustSucceed(
			channeltestutil.CreateVirtual(ctx, node.DB, channelSvc, 1),
		)[0]
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         node.DB,
			Namespace:  "Log",
			Migrations: versions.Migrations,
		})).To(Succeed())
		stored := defaults.Fill(log.Log{
			Key:      uuid.New(),
			Name:     "log",
			Channels: []log.ChannelEntry{{Channel: 6}, {Channel: kept}},
		})
		Expect(gorp.NewCreate[log.Key, *log.Log]().
			Entry(&stored).
			Exec(ctx, node.DB)).To(Succeed())
		MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: node.DB}))
		MustOpen(log.OpenService(ctx, log.ServiceConfig{
			DB:   node.DB,
			ImEx: imex.NewService(),
		}))
		Expect(channelsOf(retrieve(ctx, node.DB, stored.Key))).
			To(Equal([]channel.Key{kept}))
	})
})
