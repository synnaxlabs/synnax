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
	"io"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/tls/versions/v0"
	"github.com/synnaxlabs/x/encoding/msgpack"
	msgpacktestutil "github.com/synnaxlabs/x/encoding/msgpack/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("TLS", func() {
	It("Should default to the system roots", func() {
		var t v0.TLS
		t.SetDefaults()
		Expect(t).To(Equal(v0.TLS{
			ServerTrust: v0.ServerTrust{Variant: v0.SystemRootsServerTrust{}},
		}))
	})

	DescribeTable("Should round trip a TLS configuration",
		func(t v0.TLS) {
			var fromJSON v0.TLS
			Expect(json.Unmarshal(MustSucceed(json.Marshal(t)), &fromJSON)).
				To(Succeed())
			Expect(fromJSON).To(Equal(t))
			var fromMsgpack v0.TLS
			Expect(
				msgpack.Unmarshal(
					MustSucceed(msgpacktestutil.Marshal(t)),
					&fromMsgpack,
				),
			).
				To(Succeed())
			Expect(fromMsgpack).To(Equal(t))
		},
		Entry("with the system roots", v0.TLS{
			ServerTrust: v0.ServerTrust{Variant: v0.SystemRootsServerTrust{}},
		}),
		Entry("with a certificate authority and a client certificate", v0.TLS{
			ServerTrust: v0.ServerTrust{Variant: v0.CertificateAuthorityServerTrust{
				Certificate: uuid.New(),
			}},
			ClientCertificate: new(uuid.New()),
		}),
		Entry("with validation disabled", v0.TLS{
			ServerTrust: v0.ServerTrust{Variant: v0.ValidationDisabledServerTrust{}},
		}),
	)

	It("Should refuse an unknown server trust type in msgpack", func() {
		data := MustSucceed(
			msgpacktestutil.Marshal(map[string]string{"type": "pinned"}),
		)
		var trust v0.ServerTrust
		Expect(msgpack.Unmarshal(data, &trust)).To(MatchError(validate.ErrValidation))
	})

	It("Should clear the server trust on a msgpack nil", func() {
		trust := v0.ServerTrust{Variant: v0.SystemRootsServerTrust{}}
		Expect(msgpack.Unmarshal(MustSucceed(msgpacktestutil.Marshal(nil)), &trust)).
			To(Succeed())
		Expect(trust.Variant).To(BeNil())
	})
})

var _ = Describe("Transport", func() {
	It("Should fill the TLS defaults of a TLS transport", func() {
		var t v0.Transport
		Expect(json.Unmarshal([]byte(`{"type":"tls"}`), &t)).To(Succeed())
		Expect(t).To(Equal(v0.Transport{Variant: v0.TLSTransport{TLS: v0.TLS{
			ServerTrust: v0.ServerTrust{Variant: v0.SystemRootsServerTrust{}},
		}}}))
	})

	It("Should decode null as no variant", func() {
		var t v0.Transport
		Expect(json.Unmarshal([]byte(`null`), &t)).To(Succeed())
		Expect(t.Variant).To(BeNil())
	})

	It("Should refuse an unknown transport type", func() {
		var t v0.Transport
		Expect(json.Unmarshal([]byte(`{"type":"quic"}`), &t)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("quic")),
		))
	})

	DescribeTable("Should reject an invalid transport",
		func(t v0.Transport, path string) {
			Expect(t.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("no variant", v0.Transport{}, "type"),
		Entry("a TLS variant with no server trust", v0.Transport{
			Variant: v0.TLSTransport{},
		}, "server_trust"),
	)

	It("Should accept a plain text transport", func() {
		Expect(v0.Transport{Variant: v0.PlaintextTransport{}}.Validate()).To(Succeed())
		Expect(v0.Transport{Variant: v0.PlaintextTransport{}}.Type()).
			To(Equal(v0.PlaintextTransportType))
	})

	DescribeTable("Should round trip a transport",
		func(t v0.Transport) {
			var fromJSON v0.Transport
			Expect(json.Unmarshal(MustSucceed(json.Marshal(t)), &fromJSON)).
				To(Succeed())
			Expect(fromJSON).To(Equal(t))
			var fromMsgpack v0.Transport
			Expect(
				msgpack.Unmarshal(
					MustSucceed(msgpacktestutil.Marshal(t)),
					&fromMsgpack,
				),
			).
				To(Succeed())
			Expect(fromMsgpack).To(Equal(t))
		},
		Entry("in plain text", v0.Transport{Variant: v0.PlaintextTransport{}}),
		Entry("over TLS", v0.Transport{Variant: v0.TLSTransport{TLS: v0.TLS{
			ServerTrust: v0.ServerTrust{Variant: v0.ValidationDisabledServerTrust{}},
		}}}),
		Entry("with a certificate authority and a client certificate", v0.Transport{
			Variant: v0.TLSTransport{TLS: v0.TLS{
				ServerTrust: v0.ServerTrust{Variant: v0.CertificateAuthorityServerTrust{
					Certificate: uuid.New(),
				}},
				ClientCertificate: new(uuid.New()),
			}},
		}),
	)

	It("Should fill the TLS defaults of a TLS transport in msgpack", func() {
		data := MustSucceed(msgpacktestutil.Marshal(map[string]string{"type": "tls"}))
		var t v0.Transport
		Expect(msgpack.Unmarshal(data, &t)).To(Succeed())
		Expect(t).To(Equal(v0.Transport{Variant: v0.TLSTransport{TLS: v0.TLS{
			ServerTrust: v0.ServerTrust{Variant: v0.SystemRootsServerTrust{}},
		}}}))
	})

	It("Should refuse an unknown transport type in msgpack", func() {
		data := MustSucceed(msgpacktestutil.Marshal(map[string]string{"type": "quic"}))
		var t v0.Transport
		Expect(msgpack.Unmarshal(data, &t)).To(MatchError(validate.ErrValidation))
	})

	It("Should clear the transport on a msgpack nil", func() {
		t := v0.Transport{Variant: v0.PlaintextTransport{}}
		Expect(msgpack.Unmarshal(MustSucceed(msgpacktestutil.Marshal(nil)), &t)).
			To(Succeed())
		Expect(t.Variant).To(BeNil())
	})

	It("Should reject truncated msgpack input", func() {
		var t v0.Transport
		Expect(msgpack.Unmarshal([]byte{0x81}, &t)).To(MatchError(io.EOF))
	})
})
