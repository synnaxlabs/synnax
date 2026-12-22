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
	"context"
	"slices"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var (
	db  *gorp.DB
	svc *channel.Service
)

// errRollback is the error that rolls back the transactions of bodyFails and
// laterHookFails.
var errRollback = errors.New("rollback")

// bodyFails rolls back a transaction from its body.
func bodyFails(gorp.Tx) error { return errRollback }

// laterHookFails fails the commit of tx in a hook that runs after the hooks that the
// transaction registered before it.
func laterHookFails(tx gorp.Tx) error {
	gorp.BeforeCommit(tx, func(context.Context) error { return errRollback })
	return nil
}

func TestChannel(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Channel Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// serviceConfig builds a channel ServiceConfig for the node on db, opening the group,
// label, and status services the channel service depends on. It also returns the group
// service.
func serviceConfig(
	ctx context.Context,
	node testutil.Node,
	db *gorp.DB,
) (channel.ServiceConfig, *group.Service) {
	GinkgoHelper()
	groupSvc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB: db,
		NameRules: map[resource.Type]group.NameRule{
			resource.TypeChannel: channel.CheckFolderName,
		},
	}))
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	return channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      db,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}, groupSvc
}

// openService opens a channel service for the node and creates the node's built-in
// control channel, mirroring what the service layer's OpenLayer does in production.
// Tests rely on the control channel for their local-key and channel-count expectations.
// Extra configs override the derived distribution-layer fields.
func openService(
	ctx context.Context,
	node testutil.Node,
	cfgs ...channel.ServiceConfig,
) *channel.Service {
	GinkgoHelper()
	cfg, _ := serviceConfig(ctx, node, node.DB)
	svc := MustOpen(channel.OpenService(
		ctx,
		append([]channel.ServiceConfig{cfg}, cfgs...)...,
	))
	StartRun(svc.Run)
	return svc
}

// openNodeWithClock opens a Node on the pointer log whose storage holds samples of a
// recorded channel on clock, a clock with no channel. It also returns the config that
// opened the node's channel service, whose group, label, and status services stay open.
func openNodeWithClock(
	ctx context.Context,
	clock channel.Key,
) (testutil.Node, channel.ServiceConfig) {
	GinkgoHelper()
	store := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{
			PointerLogEnabled: new(true),
			ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
				return []cesium.ChannelKey{uint32(clock)}, nil
			},
		},
	))
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	cfg, _ := serviceConfig(ctx, node, node.DB)
	svc := MustSucceed(channel.OpenService(ctx, cfg))
	index := channel.Channel{
		Name:     channeltestutil.UniqueChannelName(),
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	data := channel.Channel{
		Name:     channeltestutil.UniqueChannelName(),
		DataType: telem.Float64T,
	}
	Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := svc.NewWriter(tx)
		if err := w.Create(ctx, &index); err != nil {
			return err
		}
		data.LocalIndex = index.LocalKey
		return w.Create(ctx, &data)
	})).To(Succeed())
	Expect(svc.Close()).To(Succeed())
	w := MustSucceed(store.TS.OpenWriter(ctx, cesium.WriterConfig{
		Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data.Key())}}},
		Types: map[cesium.ChannelKey]telem.DataType{
			uint32(data.Key()): telem.Float64T,
		},
		Start: telem.SecondTS,
	}))
	Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(
		[]cesium.ChannelKey{uint32(clock), uint32(data.Key())},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		},
	), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
	return node, cfg
}

// createStored writes channels in their current shape straight to the channel table of
// db, after the stored channel migrations, so a service that opens later reads them.
func createStored(ctx context.Context, db *gorp.DB, channels ...channel.Channel) {
	GinkgoHelper()
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  types.Name[channel.Channel](),
		Migrations: versions.NewMigrations(1, parser.Config{}),
	})).To(Succeed())
	Expect(
		gorp.WrapWriter[channel.Key, *channel.Channel](
			db,
		).Set(ctx, lo.ToSlicePtr(channels)...),
	).
		To(Succeed())
}

// createV062 stores channels as a v0.62 Core left them: in the v1 shape, after each
// migration before the first one of v0.63, which run when a service opens db.
func createV062(ctx context.Context, db *gorp.DB, channels ...v1.Channel) {
	GinkgoHelper()
	chain := versions.NewMigrations(1, parser.Config{})
	upgrade := slices.IndexFunc(chain, func(m gorp.Migration) bool {
		return strings.HasPrefix(m.Key(), "v63_")
	})
	Expect(upgrade).To(BeNumerically(">", 0))
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  types.Name[channel.Channel](),
		Migrations: chain[:upgrade],
	})).To(Succeed())
	Expect(
		gorp.WrapWriter[v1.Key, *v1.Channel](db).Set(ctx, lo.ToSlicePtr(channels)...),
	).
		To(Succeed())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = openService(ctx, node)
})

var testSubject = control.Subject{Name: "test_writer"}
