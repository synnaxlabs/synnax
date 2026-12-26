// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OnProjectSet", func() {
	type call struct {
		key  master.Key
		proj project.Key
	}
	var (
		svc     *master.Service
		tx      gorp.Tx
		stand   project.Key
		h       master.Master
		calls   []call
		hookErr error
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{
			DB: env.DB,
		}))
		svc = MustOpen(master.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		calls, hookErr = nil, nil
		svc.OnProjectSet(func(
			_ context.Context, _ gorp.Tx, key master.Key, proj project.Key,
		) error {
			calls = append(calls, call{key: key, proj: proj})
			return hookErr
		})
		tx = DeferClose(env.DB.OpenTx())
		p := project.Project{Name: "stand_3"}
		Expect(projects.NewWriter(tx).Create(ctx, &p)).To(Succeed())
		stand = p.Key
		h = master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "EtherCAT eth0",
			Interface: "e" + uuid.New().String()[:8],
		}
		Expect(svc.NewWriter(tx).Create(ctx, &h)).To(Succeed())
	})

	set := func(ctx context.Context, field string, value any) error {
		return svc.NewWriter(tx).Apply(ctx, h.Key, master.NewSetAction(
			master.SetPayload{Path: []string{field}, Value: value},
		))
	}

	It("Should call the hook when a master moves into a project", func(
		ctx SpecContext,
	) {
		Expect(set(ctx, "project", stand)).To(Succeed())
		Expect(calls).To(Equal([]call{{key: h.Key, proj: stand}}))
	})

	It("Should not call the hook when the master stays or becomes Core-wide", func(
		ctx SpecContext,
	) {
		Expect(set(ctx, "project", stand)).To(Succeed())
		calls = nil
		Expect(set(ctx, "name", "Pumps")).To(Succeed())
		Expect(svc.NewWriter(tx).Apply(ctx, h.Key, master.NewRemoveAction(
			master.RemovePayload{Key: "project"},
		))).To(Succeed())
		Expect(calls).To(BeEmpty())
	})

	It("Should fail the update with the error of the hook", func(ctx SpecContext) {
		hookErr = errors.New("hook failed")
		Expect(set(ctx, "project", stand)).To(MatchError(hookErr))
	})
})
