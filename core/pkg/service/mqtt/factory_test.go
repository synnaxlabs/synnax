// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Factory", func() {
	Describe("OpenFactory", func() {
		It("Should reject a configuration with no broker service", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
			})).Error().To(MatchError("brokers: must be non-nil"))
		})

		It("Should default the operation timeout to 10 seconds", func() {
			Expect(mqtt.DefaultFactoryConfig.OperationTimeout).
				To(Equal(10 * time.Second))
		})

		It("Should default the reconnect interval to 1 second", func() {
			Expect(mqtt.DefaultFactoryConfig.ReconnectInterval).To(Equal(time.Second))
		})

		It("Should reject a negative reconnect interval", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				ReconnectInterval: -time.Second,
			})).Error().To(MatchError(ContainSubstring(
				"reconnect_interval: must be positive",
			)))
		})

		It("Should reject a reconnect interval above the cap of the backoff", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				ReconnectInterval: time.Minute,
			})).Error().To(MatchError(ContainSubstring(
				"reconnect_interval: must be at most 30s",
			)))
		})

		It("Should reject a negative operation timeout", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				OperationTimeout: -time.Second,
			})).Error().To(MatchError(ContainSubstring(
				"operation_timeout: must be positive",
			)))
		})

		It("Should reject a configuration with no ICD service", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc,
			})).Error().To(MatchError("icd: must be non-nil"))
		})

		It("Should default the skip hold to driver.SkipHold", func() {
			Expect(mqtt.DefaultFactoryConfig.SkipHold).To(Equal(driver.SkipHold))
		})

		It("Should reject a negative skip hold", func() {
			Expect(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
				SkipHold: -time.Second,
			})).Error().To(MatchError(ContainSubstring("skip_hold")))
		})
	})

	Describe("Close", func() {
		It("Should stop following the edits of brokers", func() {
			f := MustSucceed(mqtt.OpenFactory(mqtt.FactoryConfig{
				Brokers:     mqttSvc.Brokers,
				Secret:      secretSvc,
				Certificate: certSvc,
				Channel:     channelSvc,
				Framer:      framerSvc,
				DB:          db, Status: statusSvc, ICD: icdSvc,
			}))
			Expect(f.Close()).To(Succeed())
		})
	})
})
