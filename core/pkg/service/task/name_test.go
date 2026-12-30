// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	v5 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v5"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// openNamed opens the services of tasks over a new store.
func openNamed(ctx SpecContext) (*racktestutil.Services, *task.Service) {
	GinkgoHelper()
	env := racktestutil.OpenServices(ctx)
	lj := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
		DB:     env.DB,
		Status: env.Status,
		Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: env.DB})),
	}))
	return env, MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:      env.DB,
		Rack:    env.Rack,
		Status:  env.Status,
		ImEx:    imex.NewService(),
		Configs: MustSucceed(config.NewRegistry(lj.Stores()...)),
	}))
}

func newNamed(name string) *task.Task {
	return &task.Task{Key: uuid.New(), Name: name, Type: "labjack_read"}
}

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[task.Key, *task.Task] {
	env, svc := openNamed(ctx)
	return svctestutil.Names[task.Key, *task.Task]{
		DB:   env.DB,
		Kind: "a task",
		New:  newNamed,
		Name: func(e *task.Task) string { return e.Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *task.Task, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(ctx context.Context, tx gorp.Tx, e *task.Task, name string) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, task.NewSetAction(
				task.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v5.NewNameMigration(env.Status),
		EmptyName:            "Task",
	}
})

var _ = Describe("NumberDuplicateNames", func() {
	var (
		env *racktestutil.Services
		svc *task.Service
		tx  gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		env, svc = openNamed(ctx)
		tx = DeferClose(env.DB.OpenTx())
	})

	DescribeTable("Should keep the names of tasks that can share one", func(
		ctx SpecContext,
		share func(*task.Task),
	) {
		first, second := newNamed("Fridge"), newNamed("Fridge")
		share(first)
		share(second)
		Expect(gorp.WrapWriter[task.Key, *task.Task](tx).Set(ctx, first, second)).
			To(Succeed())
		Expect(svc.NumberDuplicateNames(ctx, tx)).To(BeEmpty())
	},
		Entry("internal tasks", func(t *task.Task) { t.Internal = true }),
		Entry("the tasks of Arcs", func(t *task.Task) { t.Type = "arc" }),
	)
})
