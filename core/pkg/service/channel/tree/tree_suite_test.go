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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
)

func TestTree(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Channel Tree Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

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
