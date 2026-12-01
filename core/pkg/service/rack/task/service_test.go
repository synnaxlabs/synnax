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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/rack/task"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	var (
		svc   *task.Service
		tasks *tasktestutil.Tasks
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB: db,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Stores: svc.Stores(),
		}))
	})

	Describe("OpenService", func() {
		It("Should reject a config missing the DB", func(ctx SpecContext) {
			Expect(task.OpenService(ctx, task.ServiceConfig{})).Error().
				To(MatchError(ContainSubstring("db: must be non-nil")))
		})
	})

	Describe("Stores", func() {
		It("Should expose the rack status store", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf("rack_status"))
		})
	})

	Describe("Normalize", func() {
		It("Should import a config released Cores stamped at 1", func(ctx SpecContext) {
			MustSucceed(
				MustSucceed(
					svc.Status.Decode(ctx, 1, msgpack.EncodedJSON{}),
				).Normalize(ctx, db),
			)
		})
	})

	Describe("Write", func() {
		It("Should store an empty config under the given key", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Status, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Status.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
		})
	})
})
