// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// The scan of v0.62.1 stored each mapped object, also one that the slave maps with a
// length of 0 bits. Tasks on the other entries worked.
var _ = It("Check: the move keeps a slave that maps an entry of 0 bits", func(
	ctx SpecContext,
) {
	cdb := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(cdb.Run)
	env := racktestutil.OpenServicesOn(ctx, cdb, 1)
	devices := MustOpen(device.OpenService(ctx, device.ServiceConfig{
		DB:     cdb,
		Status: env.Status,
	}))
	entry := func(index, bits int) map[string]any {
		return map[string]any{
			"name":       "Value",
			"pdo_index":  0x1A00,
			"index":      index,
			"sub_index":  1,
			"bit_length": bits,
			"data_type":  "int16",
		}
	}
	Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
		return gorp.WrapWriter[device.Key, *device.Device](
			tx,
		).Set(ctx, &device.Device{
			Key:      "slave",
			Rack:     env.Rack.EmbeddedKey,
			Location: "eth0",
			Make:     "ethercat",
			Model:    "slave",
			Name:     "EL3104",
			Properties: map[string]any{
				"network": "eth0",
				"pdos": map[string]any{
					"inputs": []any{entry(0x6000, 16), entry(0x6010, 0)},
				},
			},
		})
	})).To(Succeed())
	svc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
		DB:      cdb,
		Status:  env.Status,
		Legacy:  devices,
		Channel: openChannels(ctx, cdb, env.Status, env.Group),
		Scale:   MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: cdb})),
	}))
	var moved []slave.Slave
	Expect(svc.Slaves.NewRetrieve().Entries(&moved).Exec(ctx, cdb)).To(Succeed())
	Expect(moved).To(HaveLen(1))
	Expect(moved[0].PDOs.Inputs).To(ConsistOf(HaveField("Index", uint16(0x6000))))
})
