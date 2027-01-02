// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package udp_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/udp"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		svc *udp.Service
		ic  icd.ICD
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(udp.OpenService(ctx, udp.ServiceConfig{
			DB:      services.DB,
			Channel: services.Channel,
			ICD:     services.ICD,
			Status:  services.Status,
		}))
		ic = icd.ICD{Name: "Pump"}
		Expect(services.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return icdtestutil.Create(ctx, tx, services.ICD, &ic)
		})).To(Succeed())
	})

	It("Should store the configs of UDP read, write, and scan tasks", func() {
		Expect(svc.Read.Type()).To(Equal("udp_read"))
		Expect(svc.Write.Type()).To(Equal("udp_write"))
		Expect(svc.Scan.Type()).To(Equal("udp_scan"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write, svc.Scan))
	})

	It("Should reference the ICD of each read entry and write target", func() {
		Expect(services.DB.References("icd")).To(ContainElements(
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_read_config", Name: "entries.icd",
			}),
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_write_config", Name: "targets.icd",
			}),
		))
	})

	It("Should reference the socket of each read and write task", func() {
		Expect(services.DB.References("udp_socket")).To(ContainElements(
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_read_config", Name: "device",
			}),
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_write_config", Name: "device",
			}),
		))
	})

	It("Should check each entry of a read task config against its ICD", func(
		ctx SpecContext,
	) {
		gone := uuid.New()
		Expect(
			svc.Read.Prepare(ctx, services.DB, uuid.New(), "Pump", msgpack.EncodedJSON{
				"entries": []any{map[string]any{
					"icd":      ic.Key,
					"messages": []any{map[string]any{"message": gone}},
				}},
			}),
		).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("entries.0.messages.0.message: the ICD Pump does not have "+
					"the message"),
			))
	})

	It("Should check each target of a write task config against its ICD", func(
		ctx SpecContext,
	) {
		gone := uuid.New()
		Expect(
			svc.Write.Prepare(ctx, services.DB, uuid.New(), "Pump", msgpack.EncodedJSON{
				"targets": []any{map[string]any{
					"icd":     ic.Key,
					"message": map[string]any{"message": gone},
				}},
			}),
		).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"targets.0.message.message: the ICD Pump does not have the message",
				),
			))
	})
})

// openDevices opens a service on the services of the suite. Its read store comes first,
// then its write store.
func openDevices(ctx context.Context) bustestutil.Devices {
	GinkgoHelper()
	svc := MustOpen(udp.OpenService(ctx, udp.ServiceConfig{
		DB:      services.DB,
		Channel: services.Channel,
		ICD:     services.ICD,
		Status:  services.Status,
	}))
	return bustestutil.Devices{
		Services: services,
		Stores:   []config.Store{svc.Read, svc.Write},
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			rack rack.Key,
		) error {
			d := socket.Socket{
				Key:   key,
				Rack:  rack,
				Name:  "Sensor " + key.String(),
				Local: net.BindAddress{Port: new(uint16(4000))},
			}
			return svc.Sockets.NewWriter(tx).Create(ctx, &d)
		},
		Set: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			set patch.Set,
		) error {
			act := socket.NewSetAction(socket.SetPayload(set))
			return svc.Sockets.NewWriter(tx).Apply(ctx, key, act)
		},
	}
}

var _ = bustestutil.DescribeDeviceEdits(
	openDevices,
	patch.Set{Path: []string{"local", "port"}, Value: 4001},
)

var _ = bustestutil.DescribePoints(openDevices, socket.ResourceID)

var _ = bustestutil.DescribeSlots(openDevices)
