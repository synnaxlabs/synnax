// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// OpenService opens a channel service on the database and layers of node and runs it.
// The run stops and the service closes when the spec or the container ends.
func OpenService(
	ctx context.Context,
	node testutil.Node,
	status *status.Service,
	groups *group.Service,
) *channel.Service {
	ginkgo.GinkgoHelper()
	svc := xtestutil.MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  status,
		Group:   groups,
	}))
	xtestutil.StartRun(svc.Run)
	return svc
}

// OpenGroups opens a group service on db with the folder name rules of channels. The
// service closes when the spec or the container ends.
func OpenGroups(ctx context.Context, db *gorp.DB) *group.Service {
	ginkgo.GinkgoHelper()
	return xtestutil.MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        db,
		NameRules: NameRules(),
	}))
}

// Create creates ch through svc in a transaction of its own on db, and expects the
// create to succeed.
func Create(
	ctx context.Context,
	db *gorp.DB,
	svc *channel.Service,
	ch *channel.Channel,
) {
	ginkgo.GinkgoHelper()
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, ch)
	})).To(gomega.Succeed())
}

// CreateFolder creates a top-level channel folder named name through groups in a
// transaction of its own on db, expects the create to succeed, and returns the folder.
func CreateFolder(
	ctx context.Context,
	db *gorp.DB,
	groups *group.Service,
	name string,
) group.Group {
	ginkgo.GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeChannel}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groups.NewWriter(tx).Create(ctx, &g)
	})).To(gomega.Succeed())
	return g
}
