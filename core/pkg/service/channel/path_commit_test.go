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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Paths across a commit", func() {
	// paused is a fixture on a store whose next commit stops once its writes are
	// visible, before Gorp applies its index changes.
	type paused struct {
		fixture
		kv *pausingKV
	}
	open := func(ctx SpecContext) paused {
		GinkgoHelper()
		owned := DeferClose(storagetestutil.OpenLayer(ctx))
		kv := &pausingKV{DB: owned.KV}
		db := gorp.Wrap(
			kv,
			gorp.WithCodec(encoding.NewDecodeFallbackCodec(orc.Codec, msgpack.Codec)),
		)
		DeferCleanup(GoRun(ctx, db.Run))
		n := testutil.NewNode(ctx, distribution.LayerConfig{Storage: &storage.Layer{
			KV:   kv,
			TS:   owned.TS,
			Gorp: db,
		}})
		cfg, groups := serviceConfig(ctx, n, db)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		return paused{db: db, groups: groups, svc: svc, kv: kv}
	}
	// during runs commit in its own transaction, and calls read while the commit is in
	// flight.
	during := func(
		ctx SpecContext,
		p paused,
		read func(),
		commit func(tx gorp.Tx) error,
	) {
		GinkgoHelper()
		applied, release := make(chan struct{}), make(chan struct{})
		hook := func() {
			close(applied)
			<-release
		}
		p.kv.hook.Store(&hook)
		done := make(chan error, 1)
		go func() { done <- p.db.WithTx(ctx, commit) }()
		Eventually(applied).Should(BeClosed())
		// The commit waits on release, so it closes even when read fails.
		func() {
			defer close(release)
			read()
		}()
		Eventually(done).Should(Receive(Succeed()))
	}

	It("Should never return a channel for a path its record does not hold, during a "+
		"commit", func(ctx SpecContext) {
		p := open(ctx)
		old, next := UniqueChannelName(), UniqueChannelName()
		ch := p.createIn(ctx, old, nil)
		var read channel.Channel
		var byName, byPath []channel.Key
		during(ctx, p, func() {
			read = p.stored(ctx, ch.Key())
			byName = p.keysAt(ctx, p.db, channel.MatchHandles(old))
			byPath = p.keysAt(ctx, p.db, channel.MatchPaths(old))
		}, func(tx gorp.Tx) error {
			return p.svc.NewWriter(tx).ChangeHandle(ctx, ch.Key(), next, false)
		})
		Expect(read.Handle).To(Equal(next))
		Expect(byName).To(BeEmpty())
		Expect(byPath).To(BeEmpty(), "path %q returned %v", old, byPath)
	})

	It("Should find a channel at a path that it holds before and after a commit, "+
		"while the commit is in flight", func(ctx SpecContext) {
		p := open(ctx)
		dir, name := UniqueChannelName(), UniqueChannelName()
		old := p.folder(ctx, dir, nil)
		ch := p.createIn(ctx, name, old)
		path := dir + "." + name
		Expect(p.keysAt(ctx, p.db, channel.MatchPaths(path))).To(ConsistOf(ch.Key()))
		// The commit gives the handle of the folder to a new folder and moves the
		// channel
		// into it, so the channel sits at path before and after.
		var got []channel.Key
		read := func() { got = p.keysAt(ctx, p.db, channel.MatchPaths(path)) }
		during(ctx, p, read, func(tx gorp.Tx) error {
			gw := p.groups.NewWriter(tx)
			if err := gw.ChangeHandle(ctx, *old, dir+"_old"); err != nil {
				return err
			}
			next := group.Group{Name: dir, Scope: resource.TypeChannel}
			if err := gw.Create(ctx, &next); err != nil {
				return err
			}
			return p.svc.NewWriter(tx).SetGroup(ctx, &next.Key, ch.Key())
		})
		Expect(p.keysAt(ctx, p.db, channel.MatchPaths(path))).To(ConsistOf(ch.Key()))
		Expect(got).To(ConsistOf(ch.Key()), "path %q during the commit", path)
	})

	It("Should never return a channel for a path that it holds neither before nor "+
		"after a commit, while the commit is in flight", func(ctx SpecContext) {
		p := open(ctx)
		dir, name := UniqueChannelName(), UniqueChannelName()
		folder := p.folder(ctx, dir, nil)
		ch := p.createIn(ctx, name, nil)
		path := dir + "." + name
		Expect(p.keysAt(ctx, p.db, channel.MatchPaths(path))).To(BeEmpty())
		// Before the commit the channel sits at name, and after it at dir_b.name.
		var got []channel.Key
		read := func() { got = p.keysAt(ctx, p.db, channel.MatchPaths(path)) }
		during(ctx, p, read, func(tx gorp.Tx) error {
			if err := p.groups.NewWriter(tx).
				ChangeHandle(ctx, *folder, dir+"_b"); err != nil {
				return err
			}
			return p.svc.NewWriter(tx).SetGroup(ctx, folder, ch.Key())
		})
		Expect(p.keysAt(ctx, p.db, channel.MatchPaths(path))).To(BeEmpty())
		Expect(p.keysAt(ctx, p.db, channel.MatchPaths(dir+"_b."+name))).
			To(ConsistOf(ch.Key()))
		Expect(got).To(BeEmpty(), "path %q during the commit", path)
	})
})

// pausingKV is a kv.DB whose next transaction commit runs hook once its writes are
// visible, before gorp applies the index changes of the commit.
type pausingKV struct {
	kv.DB
	hook atomic.Pointer[func()]
}

func (p *pausingKV) OpenTx() kv.Tx { return &pausingTx{Tx: p.DB.OpenTx(), kv: p} }

type pausingTx struct {
	kv.Tx
	kv *pausingKV
}

func (t *pausingTx) Commit(ctx context.Context, opts ...any) error {
	hook := t.kv.hook.Swap(nil)
	if hook == nil {
		return t.Tx.Commit(ctx, opts...)
	}
	wrapped := slices.Clone(opts)
	for i, o := range wrapped {
		if applied, ok := o.(kv.OnApplied); ok {
			wrapped[i] = kv.OnApplied(func() {
				(*hook)()
				applied()
			})
		}
	}
	return t.Tx.Commit(ctx, wrapped...)
}
