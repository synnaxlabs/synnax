// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/testutil"
)

// DescribePoints describes the points of the read and write tasks on a device, which
// Devices.Stores holds in that order. deviceID returns the resource ID of the device
// with a key. open runs before each spec, after the suite setup.
func DescribePoints(
	open func(ctx context.Context) Devices,
	deviceID func(key uuid.UUID) resource.ID,
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.It("Should return the device for each channel that a task reads or "+
		"writes", func(ctx ginkgo.SpecContext) {
		t := openDeviceTasks(ctx, open(ctx))
		db := t.Services.DB
		field := icd.UnsignedBinaryField{
			Key:       uuid.New(),
			Name:      "level",
			Scale:     1,
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		}
		reading := icd.Message{
			Key:  uuid.New(),
			Name: "Reading",
			Payload: icd.Payload{Variant: icd.BinaryPayload{
				Fields: []icd.BinaryField{{Variant: field}},
			}},
		}
		ic := icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{reading}}
		gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return t.Services.ICD.NewWriter(tx).Create(ctx, &ic)
		})).To(gomega.Succeed())
		channels := testutil.MustSucceed(
			channeltestutil.CreateVirtual(ctx, db, t.Services.Channel, 2),
		)
		// A make puts its own demands on the messages of what a task does not skip.
		message := func(binding map[string]any) map[string]any {
			binding["field"] = field.Key
			return map[string]any{"message": reading.Key, "bindings": []any{binding}}
		}
		read, write := t.Stores[0], t.Stores[1]
		readKey := testutil.MustSucceed(t.tasks.Create(ctx, read, msgpack.EncodedJSON{
			"device": t.device,
			"entries": []any{map[string]any{
				"icd":      ic.Key,
				"disabled": true,
				"messages": []any{message(map[string]any{"channel": channels[0]})},
			}},
		}))
		writeKey := testutil.MustSucceed(t.tasks.Create(ctx, write, msgpack.EncodedJSON{
			"device": t.device,
			"targets": []any{map[string]any{
				"icd":      ic.Key,
				"disabled": true,
				"message": message(map[string]any{
					"type": "channel", "channel": channels[1],
				}),
			}},
		}))
		id := deviceID(t.device)
		gomega.Expect(read.Points(ctx, db, readKey)).To(gomega.Equal([]config.Point{
			{Channel: channels[0], Device: id, Disabled: true},
		}))
		gomega.Expect(write.Points(ctx, db, writeKey)).To(gomega.Equal([]config.Point{
			{Channel: channels[1], Device: id, Disabled: true},
		}))
	})
}
