// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/validate"
)

var _ = DescribeTable("Noun", func(t resource.Type, noun string) {
	Expect(resource.Noun(t)).To(Equal(noun))
},
	Entry("a CAN bus", resource.TypeCANBus, "CAN bus"),
	Entry("an EtherCAT master", resource.TypeEtherCATMaster, "EtherCAT master"),
	Entry("an EtherCAT slave", resource.TypeEtherCATSlave, "EtherCAT slave"),
	Entry("an HTTP server", resource.TypeHTTPServer, "HTTP server"),
	Entry("an ICD", resource.TypeICD, "ICD"),
	Entry("a Kafka cluster", resource.TypeKafkaCluster, "Kafka cluster"),
	Entry("a LabJack device", resource.TypeLabjackDevice, "LabJack device"),
	Entry("a line plot", resource.TypeLineplot, "line plot"),
	Entry("a Logix controller", resource.TypeLogixController, "Logix controller"),
	Entry("a Modbus server", resource.TypeModbusServer, "Modbus server"),
	Entry("an MQTT broker", resource.TypeMqttBroker, "MQTT broker"),
	Entry("an NI chassis", resource.TypeNIChassis, "NI chassis"),
	Entry("an NI device", resource.TypeNIDevice, "NI device"),
	Entry("an OPC UA server", resource.TypeOPCUAServer, "OPC UA server"),
	Entry("an RTSP camera", resource.TypeRTSPCamera, "RTSP camera"),
	Entry("a Sift environment", resource.TypeSiftEnvironment, "Sift environment"),
	Entry("a TCP server", resource.TypeTCPServer, "TCP server"),
	Entry("a UDP socket", resource.TypeUDPSocket, "UDP socket"),
	Entry("a WebSocket server", resource.TypeWebsocketServer, "WebSocket server"),
	Entry("a type of one word", resource.TypeLog, "log"),
	Entry("a type with an underscore", resource.Type("a_b"), "a b"),
)

var _ = Describe("ID", func() {
	Describe("ParseUUIDKey", func() {
		It("Should parse the key of an ID as a UUID", func() {
			key := uuid.New()
			Expect(resource.ParseUUIDKey(resource.ID{
				Type: resource.TypeLog,
				Key:  key.String(),
			})).To(Equal(key))
		})

		It("Should return a validation error for a malformed key", func() {
			Expect(resource.ParseUUIDKey(resource.ID{
				Type: resource.TypeLog,
				Key:  "pump",
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`invalid log key "pump"`)),
			))
		})
	})

	Describe("ParseID", func() {
		It("Should parse an ID from a string", func() {
			Expect(resource.ParseID("channel:bar")).To(Equal(resource.ID{
				Type: resource.TypeChannel,
				Key:  "bar",
			}))
		})
		It("Should return an error if the ID has an invalid structure", func() {
			Expect(resource.ParseID("foo")).Error().
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring(
							"[resource] - failed to parse id: foo",
						),
					),
				))
		})
		It("Should return an error if the ID is an empty string", func() {
			Expect(resource.ParseID("")).Error().
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("[resource] - failed to parse id: "),
					),
				))
		})
		It(
			"Should return an error if the ID has an empty type (leading colon)",
			func() {
				Expect(resource.ParseID(":bar")).Error().
					To(And(
						MatchError(validate.ErrValidation),
						MatchError(
							ContainSubstring(
								"[resource] - failed to parse id: :bar (empty type)",
							),
						),
					))
			},
		)
		It(
			"Should return an error if the ID has an empty type with colons in key",
			func() {
				Expect(resource.ParseID(":word1:word2")).Error().
					To(And(
						MatchError(validate.ErrValidation),
						MatchError(
							ContainSubstring(
								"[resource] - failed to parse id: :word1:word2 (empty type)",
							),
						),
					))
			},
		)
		It(
			"Should return an error if the ID has an empty type and key starts with colon",
			func() {
				Expect(resource.ParseID("::word1")).Error().
					To(And(
						MatchError(validate.ErrValidation),
						MatchError(
							ContainSubstring(
								"[resource] - failed to parse id: ::word1 (empty type)",
							),
						),
					))
			},
		)
		It("Should parse an ID with empty key (trailing colon)", func() {
			Expect(resource.ParseID("channel:")).
				To(Equal(resource.ID{Type: "channel", Key: ""}))
		})
		It("Should ignore subsequent colons in the key", func() {
			Expect(resource.ParseID("channel:bar:baz")).
				To(Equal(resource.ID{Type: "channel", Key: "bar:baz"}))
		})
	})
})
