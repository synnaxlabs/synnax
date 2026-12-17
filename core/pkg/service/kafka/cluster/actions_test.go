// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base cluster.Cluster
	BeforeEach(func() {
		base = cluster.Cluster{
			Key:       uuid.New(),
			Rack:      1,
			Name:      "Plant Cluster",
			Brokers:   []net.Address{{Host: "kafka.example.com"}},
			Transport: cluster.Transport{Variant: cluster.PlaintextTransport{}},
			Auth:      cluster.Auth{Variant: cluster.NoneAuth{}},
			Reads: []cluster.Read{{
				Topic:   "plant/temp",
				Message: uuid.New(),
				Index:   3,
				Channel: 4,
			}},
		}
	})
	set := func(path []string, value any) cluster.Action {
		return cluster.NewSetAction(cluster.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(cluster.Reduce(
			base,
			cluster.NewCreateAction(cluster.CreatePayload{Cluster: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches a Kafka cluster create",
			)),
		))
	})

	It("Should set the name and keep the other fields", func() {
		res := MustSucceed(cluster.Reduce(base, set([]string{"name"}, "Mixer Cluster")))
		Expect(res.Name).To(Equal("Mixer Cluster"))
		Expect(res.Brokers).To(Equal(base.Brokers))
		Expect(res.Reads).To(Equal(base.Reads))
	})

	It("Should replace the brokers and keep the reads", func() {
		res := MustSucceed(cluster.Reduce(base, set(
			[]string{"brokers"},
			[]map[string]any{
				{"host": "kafka-1.example.com"},
				{"host": "kafka-2.example.com", "port": 9093},
			},
		)))
		Expect(res.Brokers).To(Equal([]net.Address{
			{Host: "kafka-1.example.com"},
			{Host: "kafka-2.example.com", Port: new(uint16(9093))},
		}))
		Expect(res.Reads).To(Equal(base.Reads))
	})

	It("Should change the auth by its mechanism", func() {
		password := uuid.New()
		res := MustSucceed(cluster.Reduce(base, set(
			[]string{"auth"},
			map[string]any{
				"mechanism": "plain",
				"username":  "op",
				"password":  password.String(),
			},
		)))
		Expect(res.Auth.Variant).To(Equal(cluster.PlainAuth{
			Username: "op", Password: password,
		}))
	})

	It("Should ignore a set guarded for another mechanism", func() {
		res := MustSucceed(cluster.Reduce(base, cluster.NewSetAction(
			cluster.SetPayload{
				Path:  []string{"auth", "username"},
				Value: "op",
				Guards: []patch.Guard{
					{Path: []string{"auth", "mechanism"}, Value: "plain"},
				},
			},
		)))
		Expect(res).To(Equal(base))
	})

	It("Should change the transport to TLS with a certificate authority", func() {
		ca := uuid.New()
		res := MustSucceed(cluster.Reduce(base, set(
			[]string{"transport"},
			map[string]any{
				"type": "tls",
				"server_trust": map[string]any{
					"type":        "certificate_authority",
					"certificate": ca.String(),
				},
			},
		)))
		Expect(res.Transport.Variant).To(Equal(cluster.TLSTransport{
			ServerTrust: tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
			},
		}))
	})

	It("Should set the certificate of a certificate authority", func() {
		base.Transport = cluster.Transport{Variant: cluster.TLSTransport{TLS: tls.TLS{
			ServerTrust: tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{Certificate: uuid.New()},
			},
		}}}
		ca := uuid.New()
		res := MustSucceed(cluster.Reduce(base, set(
			[]string{"transport", "server_trust", "certificate"},
			ca.String(),
		)))
		Expect(res.Transport.Variant).To(Equal(cluster.TLSTransport{
			ServerTrust: tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
			},
		}))
	})

	It("Should set the client certificate of a TLS transport", func() {
		base.Transport = cluster.Transport{Variant: cluster.TLSTransport{TLS: tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
		}}}
		client := uuid.New()
		res := MustSucceed(cluster.Reduce(base, set(
			[]string{"transport", "client_certificate"},
			client.String(),
		)))
		Expect(res.Transport.Variant).To(Equal(cluster.TLSTransport{
			ServerTrust:       tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			ClientCertificate: &client,
		}))
	})

	It("Should change the mechanism and keep the credentials", func() {
		password := uuid.New()
		base.Auth = cluster.Auth{Variant: cluster.PlainAuth{
			Username: "op", Password: password,
		}}
		res := MustSucceed(cluster.Reduce(
			base,
			set([]string{"auth", "mechanism"}, "scram_sha_256"),
		))
		Expect(res.Auth.Variant).To(Equal(cluster.ScramSha256Auth{
			Username: "op", Password: password,
		}))
	})

	It("Should reject a transport type that drops the server trust", func() {
		base.Transport = cluster.Transport{Variant: cluster.TLSTransport{TLS: tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
		}}}
		Expect(cluster.Reduce(
			base,
			set([]string{"transport", "type"}, "plaintext"),
		)).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should remove the client certificate of a TLS transport", func() {
		base.Transport = cluster.Transport{Variant: cluster.TLSTransport{TLS: tls.TLS{
			ServerTrust:       tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			ClientCertificate: new(uuid.New()),
		}}}
		res := MustSucceed(cluster.Reduce(base, cluster.NewRemoveAction(
			cluster.RemovePayload{
				Path: []string{"transport"},
				Key:  "client_certificate",
			},
		)))
		Expect(res.Transport.Variant).To(Equal(cluster.TLSTransport{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
		}))
	})

	It("Should reject a remove of the name", func() {
		Expect(cluster.Reduce(
			base,
			cluster.NewRemoveAction(cluster.RemovePayload{Key: "name"}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("[name]: the document requires a value")),
		))
	})

	It("Should replace the reads and keep the brokers", func() {
		message := uuid.New()
		res := MustSucceed(cluster.Reduce(base, set(
			[]string{"reads"},
			[]map[string]any{{
				"topic":   "plant/pressure",
				"message": message.String(),
				"pointer": "/value",
				"index":   5,
				"channel": 6,
			}},
		)))
		Expect(res.Reads).To(Equal([]cluster.Read{{
			Topic:   "plant/pressure",
			Message: message,
			Pointer: "/value",
			Index:   5,
			Channel: 6,
		}}))
		Expect(res.Brokers).To(Equal(base.Brokers))
	})

	DescribeTable("Should reject a list edit",
		func(act cluster.Action) {
			Expect(cluster.Reduce(base, act)).Error().
				To(MatchError(validate.ErrValidation))
		},
		Entry("an insert into the reads", cluster.NewInsertAction(cluster.InsertPayload{
			Path:  []string{"reads"},
			Value: map[string]any{"topic": "plant/flow", "index": 1, "channel": 3},
		})),
		Entry("a move in the brokers", cluster.NewMoveAction(cluster.MovePayload{
			Path: []string{"brokers"},
			Key:  "0",
		})),
	)

	It("Should reject a path past the rack", func() {
		Expect(cluster.Reduce(base, set([]string{"rack", "key"}, 2))).Error().
			To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(cluster.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
