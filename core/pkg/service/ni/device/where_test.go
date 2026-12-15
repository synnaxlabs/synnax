// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Where", Ordered, func() {
	var (
		v       vectors.Vectors[device.Device, device.Where]
		whereDB *gorp.DB
		svc     *device.Service
	)
	v = MustSucceed(vectors.Read[device.Device, device.Where]("ni_devices"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		whereDB = env.DB
		chassisSvc := MustOpen(chassis.OpenService(ctx, chassis.ServiceConfig{
			DB:     whereDB,
			Status: env.Status,
		}))
		svc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     whereDB,
			Status: env.Status,
		}))
		env.CreateRacks(ctx, vectors.Distinct(v, func(d device.Device) rack.Key {
			return d.Rack
		})...)
		type holder struct {
			key  chassis.Key
			rack rack.Key
		}
		holders := vectors.Distinct(v, func(d device.Device) holder {
			if d.Chassis == nil {
				return holder{}
			}
			return holder{key: *d.Chassis, rack: d.Rack}
		})
		for _, h := range holders {
			if h.key == uuid.Nil() {
				continue
			}
			c := chassis.Chassis{
				Key:          h.key,
				Rack:         h.rack,
				Name:         h.key.String(),
				ResourceName: h.key.String(),
				Model:        "cDAQ-9178",
			}
			Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
				return chassisSvc.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
		}
		for _, d := range v.Records {
			Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &d)
			})).To(Succeed())
		}
	})

	vectors.DescribeCases(
		v,
		device.MatchWhere,
		func() device.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return whereDB },
	)

	It("Should return a path error for an invalid regex", func() {
		var w device.Where
		Expect(json.Unmarshal(
			[]byte(`{"or":[{"key":{"in":[]}},{"serial":{"regex":"(a"}}]}`),
			&w,
		)).To(Succeed())
		Expect(device.MatchWhere(w)).Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(
				"or.1.serial.regex: error parsing regexp: missing closing ): `(a`: "+
					"validation error",
			),
		))
	})

	It("Should reject a line that sets no operator", func() {
		Expect(device.MatchWhere(device.Where{Model: &filter.String{}})).
			Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(filter.ErrNoOperator),
		))
	})
})
