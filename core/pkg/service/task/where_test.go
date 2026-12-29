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
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Where", Ordered, func() {
	var (
		v   vectors.Vectors[task.Task, task.Where]
		db  *gorp.DB
		svc *task.Service
	)
	v = MustSucceed(vectors.Read[task.Task, task.Where]("tasks"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		lj := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: env.Status,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    env.Rack,
			Status:  env.Status,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(config.NewRegistry(lj.Stores()...)),
		}))
		rackKeys := lo.Uniq(lo.FilterMap(lo.Values(v.Records), func(
			t task.Task,
			_ int,
		) (rack.Key, bool) {
			if t.Rack == nil {
				return 0, false
			}
			return *t.Rack, true
		}))
		env.CreateRacks(ctx, rackKeys...)
		devices := make(map[rack.Key]string, len(rackKeys))
		for _, k := range rackKeys {
			devices[k] = createLabJackDevice(ctx, db, lj, k, uint32(k)).String()
		}
		for _, t := range v.Records {
			if t.Type == "labjack_write" {
				t.Config = msgpack.EncodedJSON{"device": devices[*t.Rack]}
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
		}
	})

	vectors.DescribeCases(
		v,
		task.MatchWhere,
		func() task.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return db },
	)

	It("Should return a path error for an invalid regex", func() {
		var w task.Where
		Expect(json.Unmarshal(
			[]byte(`{"or":[{"key":{"in":[]}},{"type":{"regex":"(a"}}]}`),
			&w,
		)).To(Succeed())
		Expect(task.MatchWhere(w)).Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(
				"or.1.type.regex: error parsing regexp: missing closing ): `(a`: validation error",
			),
		))
	})
})
