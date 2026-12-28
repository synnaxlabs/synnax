// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides test helpers for the services built on a bus.
package testutil

import (
	"context"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// Services holds the services that a bus service of a device make needs.
type Services struct {
	// DB is the database that each service stores its records in.
	DB *gorp.DB
	// Status stores the statuses of the services.
	Status *status.Service
	// Channel holds the channels that task configs read from and write to.
	Channel *channel.Service
	// Enumeration stores the enumerations that ICD fields refer to.
	Enumeration *enumeration.Service
	// ICD stores the ICDs whose messages task configs read and send.
	ICD *icd.Service
	// Group stores the groups that channels and legacy devices sit in.
	Group *group.Service
	// Rack stores the racks that devices sit on.
	Rack *rack.Service
}

// OpenServices opens Services on node. Each service closes when the spec or suite that
// opened it ends.
func OpenServices(ctx context.Context, node disttestutil.Node) Services {
	ginkgo.GinkgoHelper()
	s := Services{DB: node.DB}
	testutil.MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: s.DB}))
	s.Status = testutil.MustOpen(
		status.OpenService(ctx, status.ServiceConfig{DB: s.DB}),
	)
	s.Group = testutil.MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        s.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	s.Channel = testutil.MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      s.DB,
		HostKey: node.Identity.HostKey,
		Status:  s.Status,
		Group:   s.Group,
	}))
	testutil.StartRun(s.Channel.Run)
	s.Enumeration = testutil.MustOpen(enumeration.OpenService(
		ctx,
		enumeration.ServiceConfig{DB: s.DB},
	))
	s.ICD = testutil.MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
		DB:          s.DB,
		ImEx:        imex.NewService(),
		Enumeration: s.Enumeration,
		Scale: testutil.MustOpen(
			scale.OpenService(ctx, scale.ServiceConfig{DB: s.DB}),
		),
	}))
	roles := testutil.MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: s.DB}))
	s.Rack = testutil.MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:      s.DB,
		HostKey: node.Identity.HostKey,
		Status:  s.Status,
		DriverRole: testutil.MustSucceed(
			racktestutil.CreateDriverRole(ctx, s.DB, roles),
		),
		// No Driver reports for the rack, so a check would overwrite task statuses.
		HealthCheckInterval: telem.Hour,
	}))
	return s
}

// DescribeService describes the bus service of deviceMake that open returns. services
// runs before each spec, after the suite setup.
func DescribeService[R, W any, PR bus.TaskConfig[R], PW bus.TaskConfig[W]](
	deviceMake string,
	services func() Services,
	open func(ctx context.Context, s Services) *bus.Service[R, W, PR, PW],
) bool {
	ginkgo.GinkgoHelper()
	sp := &serviceSpecs[R, W, PR, PW]{deviceMake: deviceMake}
	return ginkgo.Describe("Service", func() {
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			sp.s = services()
			sp.svc = open(ctx, sp.s)
			sp.ic = icd.ICD{Name: "Pump"}
			gomega.Expect(sp.s.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, sp.s.ICD, &sp.ic)
			})).To(gomega.Succeed())
		})
		sp.itStores()
		sp.itChecksReads()
		sp.itChecksWrites()
	})
}

// serviceSpecs holds the service and the ICD that each spec of DescribeService starts
// from.
type serviceSpecs[R, W any, PR bus.TaskConfig[R], PW bus.TaskConfig[W]] struct {
	deviceMake string
	s          Services
	svc        *bus.Service[R, W, PR, PW]
	ic         icd.ICD
}

func (sp *serviceSpecs[R, W, PR, PW]) itStores() {
	ginkgo.It("Should store the configs of read and write tasks", func() {
		gomega.Expect(sp.svc.Read.Type()).To(gomega.Equal(sp.deviceMake + "_read"))
		gomega.Expect(sp.svc.Write.Type()).To(gomega.Equal(sp.deviceMake + "_write"))
		gomega.Expect(sp.svc.Stores()).
			To(gomega.HaveExactElements(sp.svc.Read, sp.svc.Write))
	})

	ginkgo.It("Should reference the ICD of each read entry and write target", func() {
		gomega.Expect(sp.s.DB.References("icd")).To(gomega.ContainElements(
			gomega.HaveField("ID", gorp.ReferenceID{
				Table: sp.deviceMake + "_read_config", Name: "entries.icd",
			}),
			gomega.HaveField("ID", gorp.ReferenceID{
				Table: sp.deviceMake + "_write_config", Name: "targets.icd",
			}),
		))
	})
}

func (sp *serviceSpecs[R, W, PR, PW]) itChecksReads() {
	ginkgo.It("Should check each entry of a read task config against its ICD", func(
		ctx ginkgo.SpecContext,
	) {
		gone := uuid.New()
		cfg := msgpack.EncodedJSON{
			"entries": []any{map[string]any{
				"icd":      sp.ic.Key,
				"messages": []any{map[string]any{"message": gone}},
			}},
		}
		gomega.Expect(sp.svc.Read.Prepare(ctx, sp.s.DB, uuid.New(), "Pump", cfg)).
			Error().To(gomega.SatisfyAll(
			gomega.MatchError(validate.ErrValidation),
			gomega.MatchError("entries.0.messages.0.message: the ICD Pump does not "+
				"have the message"),
		))
	})
}

func (sp *serviceSpecs[R, W, PR, PW]) itChecksWrites() {
	ginkgo.It("Should check each target of a write task config against its ICD", func(
		ctx ginkgo.SpecContext,
	) {
		gone := uuid.New()
		cfg := msgpack.EncodedJSON{
			"targets": []any{map[string]any{
				"icd":     sp.ic.Key,
				"message": map[string]any{"message": gone},
			}},
		}
		gomega.Expect(sp.svc.Write.Prepare(ctx, sp.s.DB, uuid.New(), "Pump", cfg)).
			Error().To(gomega.SatisfyAll(
			gomega.MatchError(validate.ErrValidation),
			gomega.MatchError(
				"targets.0.message.message: the ICD Pump does not have the message",
			),
		))
	})
}
