// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestReplication(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Link Replication Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	core testutil.Core
	svc  *replication.Service
	// plant and cloud are links to two other Cores.
	plant, cloud link.Key
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	core = testutil.Open(ctx)
	// A Core without a name can have no link.
	Expect(core.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return core.Core.NewWriter(tx).Rename(ctx, "Lab Core")
	})).To(Succeed())
	svc = core.Replication
	plant = core.LinkDown(ctx, "Plant Core")
	cloud = core.LinkDown(ctx, "Cloud Core")
})

func createProject(ctx context.Context, tx gorp.Tx, name string) project.Key {
	GinkgoHelper()
	p := project.Project{Name: name}
	Expect(core.Project.NewWriter(tx).Create(ctx, &p)).To(Succeed())
	return p.Key
}

// createFolder creates a folder of channels in parent, or at the top with none.
func createFolder(
	ctx context.Context,
	tx gorp.Tx,
	name string,
	parent *resource.ID,
) group.Key {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeChannel, Parent: parent}
	Expect(core.Group.NewWriter(tx).Create(ctx, &g)).To(Succeed())
	return g.Key
}

// createChannel creates a channel in folder, or at the top with none. edit can change
// it first.
func createChannel(
	ctx context.Context,
	tx gorp.Tx,
	folder *group.Key,
	edit ...func(*channel.Channel),
) channel.Key {
	GinkgoHelper()
	ch := channel.Channel{
		Name:     channeltestutil.UniqueChannelName(),
		DataType: telem.Float64T,
		Group:    folder,
	}
	for _, e := range edit {
		e(&ch)
	}
	Expect(core.Channel.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
	return ch.Key()
}

func reduced(every uint32, agg telem.Aggregation) replication.Samples {
	return replication.Samples{Variant: replication.ReducedSamples{
		Every: every, Aggregation: agg,
	}}
}

func every() replication.Samples {
	return replication.Samples{Variant: replication.AllSamples{}}
}
