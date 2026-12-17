// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v0 "github.com/synnaxlabs/synnax/pkg/service/sift/environment/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	netv0 "github.com/synnaxlabs/x/net/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Environment", func() {
	apiKey := uuid.MustParse("33333333-3333-4333-8333-333333333333")
	environment := func() v0.Environment {
		return v0.Environment{
			Key:     uuid.MustParse("22222222-2222-4222-8222-222222222222"),
			Rack:    1,
			Name:    "Sift Production",
			Address: netv0.Address{Host: "api.siftstack.com"},
			Transport: v0.Transport{Variant: v0.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			}}},
			APIKey: &apiKey,
		}
	}

	It("Should have a table prefix of its own", func() {
		Expect(types.Name[v0.Environment]()).To(Equal("sift_environment"))
	})

	It("Should identify itself by its key", func() {
		e := environment()
		Expect(e.GorpKey()).To(Equal(e.Key))
		Expect(e.ResourceID()).To(Equal(resource.ID{
			Type: resource.TypeSiftEnvironment,
			Key:  e.Key.String(),
		}))
	})

	It("Should apply the defaults", func() {
		var e v0.Environment
		Expect(json.Unmarshal([]byte(`{
			"key": "22222222-2222-4222-8222-222222222222",
			"rack": 1,
			"name": "Sift Production",
			"address": {"host": "api.siftstack.com"},
			"api_key": "33333333-3333-4333-8333-333333333333"
		}`), &e)).To(Succeed())
		Expect(e).To(Equal(environment()))
		Expect(e.Validate()).To(Succeed())
	})

	DescribeTable("Should round trip an environment through JSON",
		func(change func(*v0.Environment)) {
			e := environment()
			change(&e)
			Expect(e.Validate()).To(Succeed())
			var decoded v0.Environment
			Expect(json.Unmarshal(MustSucceed(json.Marshal(e)), &decoded)).
				To(Succeed())
			Expect(decoded).To(Equal(e))
		},
		Entry("plaintext with a port", func(e *v0.Environment) {
			e.Address = netv0.Address{Host: "127.0.0.1", Port: new(uint16(50051))}
			e.Transport = v0.Transport{Variant: v0.PlaintextTransport{}}
		}),
		Entry("TLS with a CA and a client certificate", func(e *v0.Environment) {
			e.Transport = v0.Transport{Variant: v0.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{
						Certificate: uuid.New(),
					},
				},
				ClientCertificate: new(uuid.New()),
			}}}
		}),
	)

	DescribeTable(
		"Should reject an invalid environment",
		func(change func(*v0.Environment), path string) {
			e := environment()
			change(&e)
			Expect(e.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("no name", func(e *v0.Environment) { e.Name = "" }, "name"),
		Entry("no host", func(e *v0.Environment) {
			e.Address = netv0.Address{}
		}, "host"),
		Entry("a host with a scheme", func(e *v0.Environment) {
			e.Address = netv0.Address{Host: "https://api.siftstack.com"}
		}, "host"),
		Entry("port 0", func(e *v0.Environment) {
			e.Address.Port = new(uint16(0))
		}, "port"),
		Entry(
			"no transport",
			func(e *v0.Environment) { e.Transport = v0.Transport{} },
			"type",
		),
	)

	It("Should accept an environment with no API key", func() {
		e := environment()
		e.APIKey = nil
		Expect(e.Validate()).To(Succeed())
	})
})
