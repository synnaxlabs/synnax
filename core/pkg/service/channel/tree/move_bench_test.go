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
	"fmt"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// moveBench is a channel tree whose channels a binding holds, so a delete keeps a
// tombstone.
type moveBench struct {
	db       *gorp.DB
	channels *channel.Service
	groups   *group.Service
	svc      *tree.Service
	bindings *gorp.Table[string, *binding]
}

// openMoveBench opens a moveBench that closes when b ends.
func openMoveBench(b *testing.B) moveBench {
	b.Helper()
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	node := testutil.OpenNode(ctx)
	db := gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec))
	stop := xtestutil.GoRun(ctx, db.Run)
	m := moveBench{db: db}
	services := make(io.MultiCloser, 0, 5)
	var err error
	closeAll := func() error {
		return errors.Join(services.Close(), stop(), db.Close(), node.Close())
	}
	b.Cleanup(func() {
		if err := closeAll(); err != nil {
			b.Errorf("failed to close: %v", err)
		}
	})
	if m.groups, err = group.OpenService(ctx, group.ServiceConfig{
		DB:        db,
		NameRules: channeltestutil.NameRules(),
	}); err != nil {
		b.Fatalf("failed to open the groups: %v", err)
	}
	services = append(services, m.groups)
	statuses, err := status.OpenService(ctx, status.ServiceConfig{DB: db})
	if err != nil {
		b.Fatalf("failed to open the statuses: %v", err)
	}
	services = append(services, statuses)
	if m.channels, err = channel.OpenService(ctx, channel.ServiceConfig{
		Channel:   node.Channel,
		Framer:    node.Framer,
		TS:        node.Storage.TS,
		DB:        db,
		HostKey:   node.Identity.HostKey,
		Status:    statuses,
		Group:     m.groups,
		Retargets: func(gorp.ReferenceID) bool { return true },
	}); err != nil {
		b.Fatalf("failed to open the channels: %v", err)
	}
	services = append(services, m.channels)
	m.bindings = openBindings(b, db)
	services = append(services, m.bindings)
	if err = m.channels.Heal(ctx); err != nil {
		b.Fatalf("failed to start healing: %v", err)
	}
	rules, err := retention.OpenService(ctx, retention.ServiceConfig{DB: db})
	if err != nil {
		b.Fatalf("failed to open the retention rules: %v", err)
	}
	services = append(services, rules)
	copies, err := openReplication(ctx, db, m.channels)
	if err != nil {
		b.Fatalf("failed to open the replication rules: %v", err)
	}
	services = append(services, copies)
	if m.svc, err = tree.OpenService(ctx, tree.ServiceConfig{
		Channel:     m.channels,
		Group:       m.groups,
		Retention:   rules,
		Replication: copies,
		RecordOf:    recordOf,
		DB:          m.db,
		TextHolders: map[resource.Type]tree.TextHolder{},
	}); err != nil {
		b.Fatalf("failed to open the tree: %v", err)
	}
	return m
}

// openBindings opens the table of the bindings in db. The caller closes it.
func openBindings(b *testing.B, db *gorp.DB) *gorp.Table[string, *binding] {
	b.Helper()
	bindings, err := gorp.OpenTable(b.Context(), gorp.TableConfig[string, *binding]{
		DB:   db,
		Name: "binding",
		References: []gorp.Reference[string, *binding]{
			channelReference(func(b *binding) []*channel.Key {
				return []*channel.Key{&b.Channel}
			}),
		},
	})
	if err != nil {
		b.Fatalf("failed to open the bindings: %v", err)
	}
	return bindings
}

// folder creates a channel folder.
func (m moveBench) folder(b *testing.B) group.Group {
	b.Helper()
	g := group.Group{
		Name:  channeltestutil.UniqueChannelName(),
		Scope: resource.TypeChannel,
	}
	if err := m.db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return m.groups.NewWriter(tx).Create(b.Context(), &g)
	}); err != nil {
		b.Fatalf("failed to create a folder: %v", err)
	}
	return g
}

// create creates a channel named name in g, or in no folder for nil, with a binding
// that holds it, in tx.
func (m moveBench) create(
	b *testing.B,
	tx gorp.Tx,
	name string,
	g *group.Key,
) channel.Key {
	b.Helper()
	ctx := b.Context()
	ch := channel.Channel{Name: name, Group: g, DataType: telem.Float32T, Virtual: true}
	if err := m.channels.NewWriter(tx).Create(ctx, &ch); err != nil {
		b.Fatalf("failed to create a channel: %v", err)
	}
	if err := m.bindings.NewCreate().
		Entry(&binding{Key: ch.Key().String(), Channel: ch.Key()}).
		Exec(ctx, tx); err != nil {
		b.Fatalf("failed to create a binding: %v", err)
	}
	return ch.Key()
}

// tombstones leaves n tombstones in g, made 1,000 to a transaction.
func (m moveBench) tombstones(b *testing.B, n int, g group.Group) []string {
	b.Helper()
	ctx := b.Context()
	names := make([]string, 0, n)
	for start := 0; start < n; start += 1000 {
		if err := m.db.WithTx(ctx, func(tx gorp.Tx) error {
			w := m.channels.NewWriter(tx)
			for range min(1000, n-start) {
				name := channeltestutil.UniqueChannelName()
				names = append(names, name)
				if err := w.Delete(
					ctx,
					m.create(b, tx, name, &g.Key),
					false,
				); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			b.Fatalf("failed to leave tombstones: %v", err)
		}
	}
	return names
}

// BenchmarkPlanMove measures the plan of a move of 10 channels onto the paths of 10
// tombstones, with 0, 1,000, and 100,000 tombstones in another folder. The heal read
// looks up each new path in the tombstone path index, so allocations and bytes stay the
// same at each count.
func BenchmarkPlanMove(b *testing.B) {
	for _, elsewhere := range []int{0, 1_000, 100_000} {
		b.Run(fmt.Sprintf("tombstones=%d", elsewhere), func(b *testing.B) {
			ctx := b.Context()
			m := openMoveBench(b)
			m.tombstones(b, elsewhere, m.folder(b))
			to := m.folder(b)
			names := m.tombstones(b, 10, to)
			var keys []channel.Key
			if err := m.db.WithTx(ctx, func(tx gorp.Tx) error {
				for _, name := range names {
					keys = append(keys, m.create(b, tx, name, nil))
				}
				return nil
			}); err != nil {
				b.Fatalf("failed to create the channels: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				p, err := m.svc.Plan(
					ctx,
					m.db,
					m.svc.Move(keys, &to.Key),
					nil,
					impact.PlanOptions{},
				)
				if err != nil {
					b.Fatalf("failed to plan: %v", err)
				}
				if len(p.Entries) != 20 {
					b.Fatalf("got %d entries, want 20", len(p.Entries))
				}
			}
		})
	}
}
