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
	"slices"
	"strings"
	"sync/atomic"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("KeysByPaths", func() {
	var (
		stand, hidden group.Group
		name          string
		top, inStand  channel.Channel
		inHidden      channel.Channel
	)
	folder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		g := group.Group{
			Key:   uuid.New(),
			Name:  UniqueChannelName(),
			Scope: resource.TypeChannel,
		}
		Expect(gorp.WrapWriter[group.Key, group.Group](db).Set(ctx, g)).To(Succeed())
		return g
	}
	create := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		// The name index holds one channel of a name, so the channels of one name are
		// stored as a v0.62 Core left them.
		ch.Name = name
		Expect(gorp.WrapWriter[channel.Key, channel.Channel](db).Set(ctx, ch)).
			To(Succeed())
		return ch
	}
	BeforeEach(func(ctx SpecContext) {
		stand, hidden = folder(ctx), folder(ctx)
		name = UniqueChannelName()
		top = create(ctx, name, nil)
		inStand = create(ctx, name, &stand.Key)
		inHidden = create(ctx, name, &hidden.Key)
	})
	allowed := func(id resource.ID) bool { return id != hidden.ResourceID() }

	It("Should look up a key, a name at the top level, and a path, in order",
		func(ctx SpecContext) {
			Expect(svc.KeysByPaths(ctx, db, allowed, []string{
				inStand.Key().String(),
				name,
				stand.Name + "." + name,
			})).To(Equal(channel.Keys{inStand.Key(), top.Key(), inStand.Key()}))
		})

	It("Should compare each name in NFC", func(ctx SpecContext) {
		cafe := create(ctx, "café_"+name, nil)
		Expect(svc.KeysByPaths(ctx, db, nil, []string{"café_" + name})).
			To(Equal(channel.Keys{cafe.Key()}))
	})

	It("Should name the paths of the name that the subject can see when a path is "+
		"missing", func(ctx SpecContext) {
		missing := "rig." + name
		shown := []string{name, stand.Name + "." + name}
		slices.Sort(shown)
		Expect(
			svc.KeysByPaths(ctx, db, allowed, []string{missing}),
		).Error().
			To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(fmt.Sprintf(
					"%s does not exist. Did you mean %s?",
					missing,
					strings.Join(shown, ", "),
				)),
			))
	})

	It("Should treat a channel behind a folder that the subject cannot see as missing",
		func(ctx SpecContext) {
			path := hidden.Name + "." + name
			Expect(svc.KeysByPaths(ctx, db, allowed, []string{path})).Error().
				To(MatchError(query.ErrNotFound))
			Expect(svc.KeysByPaths(ctx, db, nil, []string{path})).
				To(Equal(channel.Keys{inHidden.Key()}))
		})

	It("Should look up by key a channel that the subject can see behind a folder that "+
		"it cannot", func(ctx SpecContext) {
		Expect(svc.KeysByPaths(ctx, db, allowed, []string{inHidden.Key().String()})).
			To(Equal(channel.Keys{inHidden.Key()}))
	})

	It("Should name no path when no channel of the name exists", func(ctx SpecContext) {
		missing := UniqueChannelName()
		Expect(svc.KeysByPaths(ctx, db, nil, []string{missing})).Error().
			To(MatchError(missing + " does not exist"))
	})

	It("Should refuse a key that no channel holds", func(ctx SpecContext) {
		Expect(svc.KeysByPaths(ctx, db, nil, []string{"4294967"})).Error().
			To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("PathsByKeys", func() {
	It("Should return the path of each channel past the license limit", func(
		ctx SpecContext,
	) {
		var (
			errLimit = errors.New("channel limit exceeded")
			limited  atomic.Bool
		)
		node := testutil.NewNode(ctx)
		limitSvc := openService(ctx, node, channel.ServiceConfig{
			Limit: func(types.Uint20) error {
				if limited.Load() {
					return errLimit
				}
				return nil
			},
		})
		g := group.Group{
			Key:   uuid.New(),
			Name:  UniqueChannelName(),
			Scope: resource.TypeChannel,
		}
		Expect(gorp.WrapWriter[group.Key, group.Group](node.DB).Set(ctx, g)).
			To(Succeed())
		idx := channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Leaseholder: 1,
		}
		inFolder := channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.Int64T,
			Leaseholder: 1,
			Group:       &g.Key,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := limitSvc.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			inFolder.LocalIndex = idx.LocalKey
			return w.Create(ctx, &inFolder)
		})).To(Succeed())
		limited.Store(true)
		var found []channel.Channel
		Expect(limitSvc.NewRetrieve().
			Where(channel.MatchKeys(inFolder.Key())).
			Entries(&found).
			Exec(ctx, node.DB)).To(MatchError(errLimit))
		paths := MustSucceed(limitSvc.PathsByKeys(
			ctx,
			node.DB,
			[]channel.Key{idx.Key(), inFolder.Key()},
		))
		Expect(paths).To(HaveLen(2))
		Expect(
			channel.PathTexts([]channel.Path{paths[idx.Key()], paths[inFolder.Key()]}),
		).
			To(Equal([]string{idx.Name, g.Name + "." + inFolder.Name}))
	})

	It("Should give no path to a key that holds no channel", func(ctx SpecContext) {
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		paths := MustSucceed(svc.PathsByKeys(
			ctx,
			db,
			[]channel.Key{ch.Key(), channel.Key(1 << 30)},
		))
		Expect(paths).To(HaveLen(1))
		Expect(channel.PathTexts([]channel.Path{paths[ch.Key()]})).
			To(Equal([]string{ch.Name}))
	})
})
