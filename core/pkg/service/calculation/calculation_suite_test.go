// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"strings"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestCalculation(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Calculation Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// openNode opens a node and a running channel service on it. Both close when the spec
// ends.
func openNode(ctx SpecContext) (disttestutil.Node, *channel.Service) {
	GinkgoHelper()
	node := disttestutil.NewNode(ctx)
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
	groups := channeltestutil.OpenGroups(ctx, node.DB)
	return node, channeltestutil.OpenService(ctx, node, statuses, groups)
}

// openService opens a node, a running channel service, and a calculation service on
// them. All close when the spec ends.
func openService(
	ctx SpecContext,
) (disttestutil.Node, *channel.Service, *calculation.Service) {
	GinkgoHelper()
	node, channels := openNode(ctx)
	return node, channels, openCalculations(ctx, node, channels)
}

// openChannels opens a channel service on node that does not run, and that keeps each
// channel with a name that starts with "kept_". It closes when the spec ends.
func openChannels(ctx SpecContext, node disttestutil.Node) *channel.Service {
	GinkgoHelper()
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
	return MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statuses,
		Group:   channeltestutil.OpenGroups(ctx, node.DB),
		Internal: func(ch channel.Channel) bool {
			return strings.HasPrefix(ch.Name, "kept_")
		},
	}))
}

// createProjects opens a project service on db, which closes when the spec ends, and
// creates a project with each of names.
func createProjects(
	ctx SpecContext,
	db *gorp.DB,
	names ...string,
) []project.Project {
	GinkgoHelper()
	svc := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	projects := make([]project.Project, len(names))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		w := svc.NewWriter(tx)
		for i, name := range names {
			projects[i].Name = name
			if err := w.Create(ctx, &projects[i]); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
	return projects
}

// createFolder creates a channel folder with name at the top of p.
func createFolder(
	ctx SpecContext,
	db *gorp.DB,
	p project.Project,
	name string,
) group.Group {
	GinkgoHelper()
	g := group.Group{
		Key:    uuid.New(),
		Name:   name,
		Handle: name,
		Scope:  resource.TypeChannel,
		Parent: new(p.ResourceID()),
	}
	Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &g)).To(Succeed())
	return g
}

// openCalculations opens a calculation service on node and channels. It closes when the
// spec ends.
func openCalculations(
	ctx SpecContext,
	node disttestutil.Node,
	channels *channel.Service,
) *calculation.Service {
	GinkgoHelper()
	return MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channels,
	}))
}

// createVirtual creates a virtual channel of dataType with no calculation.
func createVirtual(
	ctx SpecContext,
	db *gorp.DB,
	channels *channel.Service,
	dataType telem.DataType,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Handle:   channeltestutil.UniqueChannelName(),
		DataType: dataType,
		Virtual:  true,
	}
	channeltestutil.Create(ctx, db, channels, &ch)
	return ch
}

// createOutput creates the output of a calculation of expression and ops through svc.
func createOutput(
	ctx SpecContext,
	db *gorp.DB,
	svc *calculation.Service,
	expression string,
	ops ...calculation.Operation,
) channel.Channel {
	GinkgoHelper()
	var out channel.Channel
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		c := calculation.Calculation{Expression: expression, Operations: ops}
		handle := channeltestutil.UniqueChannelName()
		created, err := svc.NewWriter(tx).
			CreateOutput(ctx, &c, channel.Channel{Handle: handle})
		if err == nil {
			out = created[0]
		}
		return err
	})).To(Succeed())
	return out
}
