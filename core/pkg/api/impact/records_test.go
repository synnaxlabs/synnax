// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
)

// records creates and reads the folders, channels, schematics, and users of a spec.
// Set its fields in BeforeAll.
type records struct {
	db    *gorp.DB
	layer *service.Layer
	// proj holds the schematics that deleteShown creates.
	proj project.Key
}

// createFolder creates a channel folder in parent, or at the root when parent is nil.
func (r *records) createFolder(ctx context.Context, parent *group.Group) group.Group {
	GinkgoHelper()
	g := group.Group{
		Name:  channeltestutil.UniqueChannelName(),
		Scope: resource.TypeChannel,
	}
	if parent != nil {
		g.Parent = new(parent.ResourceID())
	}
	Expect(r.db.WithTx(ctx, func(tx gorp.Tx) error {
		return r.layer.Group.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

// createChannel creates a virtual channel named name in the folder g, or at the root
// when g is nil.
func (r *records) createChannel(
	ctx context.Context,
	name string,
	g *group.Key,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Handle:     name,
		DataType: telem.Float32T,
		Virtual:  true,
		Group:    g,
	}
	Expect(r.db.WithTx(ctx, func(tx gorp.Tx) error {
		return r.layer.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// deleteShown creates a channel named name in folder g, shows it in a schematic, and
// deletes it, so a tombstone keeps its path. It returns the channel and the schematic.
func (r *records) deleteShown(
	ctx context.Context,
	name string,
	g group.Group,
) (channel.Channel, schematic.Key) {
	GinkgoHelper()
	ch := r.createChannel(ctx, name, &g.Key)
	var value schematic.ReadoutNodeConfig
	value.SetDefaults()
	value.Channel = ch.Key()
	s := schematic.Schematic{
		Name:    uuid.New().String(),
		Project: &r.proj,
		Nodes: []schematic.Node{{
			Key:    "value",
			Config: schematic.NodeConfig{Variant: value},
		}},
	}
	Expect(r.db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := r.layer.Schematic.NewWriter(tx).Create(ctx, &s); err != nil {
			return err
		}
		return r.layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
	})).To(Succeed())
	return ch, s.Key
}

// shown returns the channel that the schematic k shows.
func (r *records) shown(ctx context.Context, k schematic.Key) channel.Key {
	GinkgoHelper()
	var s schematic.Schematic
	Expect(r.layer.Schematic.NewRetrieve().
		Where(schematic.MatchKeys(k)).
		Entry(&s).
		Exec(ctx, r.db)).To(Succeed())
	value, ok := s.Nodes[0].Config.Variant.(schematic.ReadoutNodeConfig)
	Expect(ok).To(BeTrue())
	return value.Channel
}

// groupOf returns the folder of the channel k.
func (r *records) groupOf(ctx context.Context, k channel.Key) *group.Key {
	GinkgoHelper()
	var ch channel.Channel
	Expect(r.layer.Channel.NewRetrieve().
		Where(channel.MatchKeys(k)).
		Entry(&ch).
		Exec(ctx, r.db)).To(Succeed())
	return ch.Group
}

// createUser creates a user that may retrieve, update, and delete objects.
func (r *records) createUser(ctx context.Context, objects ...resource.ID) user.User {
	GinkgoHelper()
	return r.createUserWith(ctx, []access.Action{
		access.ActionRetrieve,
		access.ActionUpdate,
		access.ActionDelete,
	}, objects...)
}

// createUserWith creates a user that may take the actions on objects.
func (r *records) createUserWith(
	ctx context.Context,
	actions []access.Action,
	objects ...resource.ID,
) user.User {
	GinkgoHelper()
	u := apitestutil.CreateUser(ctx, r.db, r.layer)
	r.grant(ctx, u, actions, objects...)
	return u
}

// grant lets u take the actions on objects.
func (r *records) grant(
	ctx context.Context,
	u user.User,
	actions []access.Action,
	objects ...resource.ID,
) {
	GinkgoHelper()
	apitestutil.Grant(ctx, r.db, r.layer, u, actions, objects...)
}
