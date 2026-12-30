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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

// v0.62.1 gave the PEM to AppendCertsFromPEM, which skips each block that is not a
// certificate and needs one that is.
var _ = DescribeTable("Check: the move keeps a Kafka device whose CA v0.62.1 took",
	func(ctx SpecContext, before, after string) {
		pem, key := certtestutil.NewPair()
		if before == "key" {
			before = key
		}
		r := rack.Rack{
			Name:         "Kafka",
			Integrations: []rack.Integration{kcluster.Integration},
		}
		dev := device.Device{
			Key:      uuid.New().String(),
			Location: "a:9092",
			Make:     "kafka",
			Model:    "cluster",
			Name:     "Plant",
			Properties: map[string]any{
				"brokers":        []any{"a:9092"},
				"secure":         true,
				"ca_certificate": before + pem + after,
			},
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
		Expect(c.Transport.Variant).To(HaveField(
			"ServerTrust.Variant",
			BeAssignableToTypeOf(tls.CertificateAuthorityServerTrust{}),
		))
	},
	Entry("a plain PEM", "", ""),
	Entry("text before the PEM", "subject=CN = Plant CA\n", ""),
	Entry("a private key before the PEM", "key", ""),
	Entry(
		"a parameters block after the PEM",
		"",
		"-----BEGIN EC PARAMETERS-----\nBggqhkjOPQMBBw==\n-----END EC PARAMETERS-----\n",
	),
	Entry("a certificate that does not parse after the PEM", "",
		"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"),
)
