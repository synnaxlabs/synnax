// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
)

// The client of v0.62.1 went on to the next broker when it could not reach one, so a
// device with one good broker worked.
var _ = DescribeTable("Check: the move keeps a Kafka device with one bad broker",
	func(ctx SpecContext, bad string) {
		c := moveDevice(ctx, map[string]any{"brokers": []any{"a:9092", bad}})
		Expect(c.Brokers).To(ConsistOf(HaveField("Host", "a")))
	},
	Entry("a port above 65535", "b:99092"),
	Entry("port 0", "b:0"),
	Entry("a port that is no number", "b:x"),
	Entry("a scheme before the host", "http://b:9092"),
)

// moveDevice stores a Kafka device with props on a new rack, runs the device migration,
// and returns the cluster that it moved the device to.
func moveDevice(ctx context.Context, props map[string]any) kcluster.Cluster {
	GinkgoHelper()
	r := rack.Rack{
		Name:         "Kafka",
		Integrations: []rack.Integration{kcluster.Integration},
	}
	dev := device.Device{
		Key:        uuid.New().String(),
		Location:   "a:9092",
		Make:       "kafka",
		Model:      "cluster",
		Name:       "Plant",
		Properties: props,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := rackSvc.NewWriter(tx).Create(ctx, &r); err != nil {
			return err
		}
		dev.Rack = r.Key
		return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
	})).To(Succeed())
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return kafkaSvc.DeviceMigration(deviceSvc).
			Run(ctx, tx, alamos.Instrumentation{})
	})).To(Succeed())
	var c kcluster.Cluster
	Expect(kafkaSvc.Clusters.NewRetrieve().
		Where(kcluster.MatchKeys(device.TypedKey(dev.Key))).
		Entry(&c).
		Exec(ctx, db)).To(Succeed())
	return c
}
