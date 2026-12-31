// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	"context"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestTree(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Channel Tree Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// openReplication opens a replication service on db for the folders of channels.
func openReplication(
	ctx context.Context,
	db *gorp.DB,
	channels *channel.Service,
) (*replication.Service, error) {
	return replication.OpenService(ctx, replication.ServiceConfig{
		DB:            db,
		Channel:       channels,
		ClusterKey:    uuid.New(),
		MetricsFolder: func() group.Key { return uuid.Nil() },
		IsMetric:      func(channel.Channel) bool { return false },
	})
}

// openChannels opens a channel service on db with the distribution layer of node and a
// new status service. Extra configs override the fields it sets.
func openChannels(
	ctx context.Context,
	node testutil.Node,
	db *gorp.DB,
	groups *group.Service,
	cfgs ...channel.ServiceConfig,
) *channel.Service {
	GinkgoHelper()
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	return MustOpen(channel.OpenService(ctx, append([]channel.ServiceConfig{{
		Channel: node.Channel,
		Framer:  node.Framer,
		TS:      node.Storage.TS,
		DB:      db,
		HostKey: node.Identity.HostKey,
		Status:  statuses,
		Group:   groups,
	}}, cfgs...)...))
}

// env is a tree service, and the services that it edits, on a store of its own.
type env struct {
	db       *gorp.DB
	groups   *group.Service
	channels *channel.Service
	rules    *retention.Service
	copies   *replication.Service
	svc      *tree.Service
}

// openEnv opens an env on a store that encodes with msgpack, since the records that the
// specs define have no generated codec. cfgs override the config of the channel
// service.
func openEnv(ctx context.Context, cfgs ...channel.ServiceConfig) env {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	e := env{db: DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))}
	StartRun(e.db.Run)
	e.groups = MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        e.db,
		NameRules: NameRules(),
		// These services open after groups, so the hook reads them when it runs.
		DeleteMembers: map[resource.Type]group.DeleteMembers{
			resource.TypeChannel: func(
				ctx context.Context,
				tx gorp.Tx,
				folders []group.Key,
			) error {
				if err := e.rules.NewWriter(tx).
					DeleteGroups(ctx, folders...); err != nil {
					return err
				}
				if err := e.copies.NewWriter(tx).
					DeleteGroups(ctx, folders...); err != nil {
					return err
				}
				return e.channels.NewWriter(tx).DeleteTombstones(ctx, folders...)
			},
		},
	}))
	e.channels = openChannels(ctx, node, e.db, e.groups, cfgs...)
	e.rules = MustOpen(retention.OpenService(ctx, retention.ServiceConfig{DB: e.db}))
	// Each replication rule names a stored link.
	MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[link.Key, *link.Link]{
		DB: e.db, Name: "core_link",
	}))
	e.copies = MustOpen(openReplication(ctx, e.db, e.channels))
	e.svc = MustSucceed(tree.OpenService(ctx, tree.ServiceConfig{
		Channel:     e.channels,
		Group:       e.groups,
		Retention:   e.rules,
		Replication: e.copies,
		RecordOf:    recordOf,
		DB:          e.db,
		TextHolders: map[resource.Type]tree.TextHolder{},
	}))
	return e
}

func (e env) create(
	ctx context.Context,
	name string,
	scope resource.Type,
	parent *group.Group,
) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: scope}
	if parent != nil {
		g.Parent = new(parent.ResourceID())
	}
	Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.groups.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

func (e env) createGroup(
	ctx context.Context,
	scope resource.Type,
	parent *group.Group,
) group.Group {
	GinkgoHelper()
	return e.create(ctx, UniqueChannelName(), scope, parent)
}

func (e env) createNamedFolder(
	ctx context.Context,
	name string,
	parent *group.Group,
) group.Group {
	GinkgoHelper()
	return e.create(ctx, name, resource.TypeChannel, parent)
}

func (e env) createFolder(ctx context.Context, parent *group.Group) group.Group {
	GinkgoHelper()
	return e.createGroup(ctx, resource.TypeChannel, parent)
}

func (e env) createChannel(
	ctx context.Context,
	name string,
	g *group.Group,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
	if g != nil {
		ch.Group = &g.Key
	}
	Create(ctx, e.db, e.channels, &ch)
	return ch
}

func (e env) renameChannel(ctx context.Context, k channel.Key, name string) {
	GinkgoHelper()
	Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.channels.NewWriter(tx).Rename(ctx, k, name, false)
	})).To(Succeed())
}

func (e env) renameFolder(ctx context.Context, k group.Key, name string) {
	GinkgoHelper()
	Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.groups.NewWriter(tx).Rename(ctx, k, name)
	})).To(Succeed())
}

func (e env) plan(
	ctx context.Context,
	edit tree.Edit,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	return e.svc.Plan(ctx, e.db, edit, nil, opts)
}

func (e env) apply(
	ctx context.Context,
	edit tree.Edit,
	opts impact.ApplyOptions,
) (applied impact.Plan, err error) {
	err = e.db.WithTx(ctx, func(tx gorp.Tx) error {
		applied, err = e.svc.Apply(ctx, tx, edit, nil, opts)
		return err
	})
	return applied, err
}

// records are the folders and the channels of an env.
type records struct {
	groups   []group.Group
	channels []channel.Channel
}

// stored returns what snap holds.
func (e env) stored(ctx context.Context, snap gorp.Snapshot) (r records) {
	GinkgoHelper()
	Expect(e.groups.NewRetrieve().Entries(&r.groups).Exec(ctx, snap)).To(Succeed())
	Expect(e.channels.NewRetrieve().Entries(&r.channels).Exec(ctx, snap)).To(Succeed())
	return r
}
