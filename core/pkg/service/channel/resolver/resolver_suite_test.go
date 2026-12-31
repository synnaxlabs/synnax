// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	db  *gorp.DB
	svc *channel.Service
)

// openService opens a channel service on node, and the group service that holds its
// folders.
func openService(ctx context.Context, node testutil.Node) (
	*channel.Service,
	*group.Service,
) {
	GinkgoHelper()
	groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB: node.DB,
		NameRules: map[resource.Type]group.NameRule{
			resource.TypeChannel: channel.CheckFolderName,
		},
	}))
	MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
	return MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	})), groups
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc, _ = openService(ctx, node)
})

func TestResolver(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Channel Resolver Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
