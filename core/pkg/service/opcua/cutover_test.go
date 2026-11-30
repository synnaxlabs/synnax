// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Cutover", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })

	open := func(ctx SpecContext) *opcua.Service {
		GinkgoHelper()
		return MustOpen(opcua.OpenService(ctx, opcua.ServiceConfig{
			DB:          e.db,
			Status:      e.statuses,
			Secret:      e.secrets,
			Certificate: e.certs,
			Legacy:      e.devices,
		}))
	}

	move := func(ctx SpecContext, conn map[string]any) (device.Device, server.Server) {
		GinkgoHelper()
		dev := e.create(ctx, opcMake, conn)
		var s server.Server
		Expect(open(ctx).Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, e.db)).To(Succeed())
		Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		return dev, s
	}

	secured := func(s server.Server) server.SecuredChannel {
		GinkgoHelper()
		switch v := s.Connection.Security.Variant.(type) {
		case server.SignSecurity:
			return v.SecuredChannel
		case server.SignAndEncryptSecurity:
			return v.SecuredChannel
		}
		Fail("the connection is not secured")
		return server.SecuredChannel{}
	}

	It("Should move the endpoint and timeouts of a device", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint":                   "localhost:4840",
			"client_timeout_ms":          50,
			"secure_channel_lifetime_ms": 0,
			"session_timeout_ms":         30000,
		})
		Expect(s.Name).To(Equal("Pump PLC"))
		Expect(s.Rack).To(Equal(e.racks.EmbeddedKey))
		Expect(s.Connection.Endpoint).To(Equal("opc.tcp://localhost:4840"))
		Expect(s.Connection.ClientTimeout).To(Equal(100 * telem.Millisecond))
		Expect(s.Connection.SecureChannelLifetime).To(Equal(10 * telem.Minute))
		Expect(s.Connection.SessionTimeout).To(Equal(30 * telem.Second))
		Expect(s.Connection.ReadNodeTimeout).To(BeNil())
		Expect(s.Connection.Auth.Variant).To(Equal(server.AnonymousAuth{}))
		Expect(s.Connection.Security.Variant).To(Equal(server.NoneSecurity{}))
	})

	It("Should move a user name and password into a secret", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
			"username": "operator",
			"password": "hunter2",
		})
		auth, ok := s.Connection.Auth.Variant.(server.UsernameAuth)
		Expect(ok).To(BeTrue())
		Expect(auth.Username).To(Equal("operator"))
		Expect(auth.Password).ToNot(BeNil())
		Expect(e.secrets.Reveal(ctx, e.db, *auth.Password)).
			To(HaveKeyWithValue(*auth.Password, []byte("hunter2")))
	})

	It("Should drop a password that has no user name", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
			"password": "hunter2",
		})
		Expect(s.Connection.Auth.Variant).To(Equal(server.AnonymousAuth{}))
		Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should sign a connection with no mode and a policy", func(ctx SpecContext) {
		_, s := move(ctx, map[string]any{
			"endpoint":        "opc.tcp://localhost:4840",
			"security_mode":   "None",
			"security_policy": "Basic256",
		})
		_, ok := s.Connection.Security.Variant.(server.SignSecurity)
		Expect(ok).To(BeTrue())
		Expect(secured(s).Policy).To(Equal(server.SecurityPolicyBasic256))
		Expect(secured(s).ServerTrust.Variant).To(Equal(server.FirstUseServerTrust{}))
	})

	It("Should give a secured connection with no policy Basic256Sha256", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":                        "opc.tcp://localhost:4840",
			"security_mode":                   "SignAndEncrypt",
			"security_policy":                 "None",
			"certificate_validation_disabled": true,
		})
		_, ok := s.Connection.Security.Variant.(server.SignAndEncryptSecurity)
		Expect(ok).To(BeTrue())
		Expect(secured(s).Policy).To(Equal(server.SecurityPolicyBasic256Sha256))
		Expect(secured(s).ServerTrust.Variant).
			To(Equal(server.ValidationDisabledServerTrust{}))
	})

	It("Should pin the stored server certificate", func(ctx SpecContext) {
		pem, _ := certtestutil.NewPair()
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"server_certificate": pem,
		})
		pinned, ok := secured(s).ServerTrust.Variant.(server.PinnedServerTrust)
		Expect(ok).To(BeTrue())
		var c certificate.Certificate
		Expect(e.certs.NewRetrieve().
			Where(certificate.MatchKeys(pinned.Certificate)).
			Entry(&c).
			Exec(ctx, e.db)).To(Succeed())
		Expect(c.Base().Name).To(Equal("Pump PLC server certificate"))
	})

	It("Should trust the first certificate when the stored one does not parse", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":        "opc.tcp://localhost:4840",
			"security_mode":   "Sign",
			"security_policy": "Basic256Sha256",
			"server_certificate": "-----BEGIN CERTIFICATE-----\nAAAA\n" +
				"-----END CERTIFICATE-----\n",
		})
		Expect(secured(s).ServerTrust.Variant).To(Equal(server.FirstUseServerTrust{}))
		Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should move a client certificate and key into a file certificate", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"security_mode":      "SignAndEncrypt",
			"security_policy":    "Basic256Sha256",
			"client_certificate": "/pki/own/certs/client.der",
			"client_private_key": "/pki/own/private/private.pem",
		})
		key := secured(s).ClientCertificate
		Expect(key).ToNot(BeNil())
		var c certificate.Certificate
		Expect(e.certs.NewRetrieve().
			Where(certificate.MatchKeys(*key)).
			Entry(&c).
			Exec(ctx, e.db)).To(Succeed())
		file, ok := c.Variant.(certificate.FileCertificate)
		Expect(ok).To(BeTrue())
		Expect(file.CertificatePath).To(Equal("/pki/own/certs/client.der"))
		Expect(file.PrivateKeyFile).ToNot(BeNil())
	})

	It("Should use the Driver certificate when the private key is missing", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"client_certificate": "/pki/own/certs/client.der",
		})
		Expect(secured(s).ClientCertificate).To(BeNil())
		Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should carry the status of a device", func(ctx SpecContext) {
		dev := e.create(ctx, opcMake, map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
		})
		prev := device.Status{
			Owner:   new(dev.ResourceID()),
			Name:    dev.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.statuses.NewWriter(tx).Set(ctx, &prev)
		})).To(Succeed())
		open(ctx)
		var got server.Status
		Expect(e.statuses.NewRetrieve[server.StatusDetails]().
			Where(status.MatchOwners[server.StatusDetails](
				server.ResourceID(device.TypedKey(dev.Key)),
			)).
			Entry(&got).
			Exec(ctx, e.db)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	It("Should shorten a client timeout that reaches the session timeout", func(
		ctx SpecContext,
	) {
		_, s := move(ctx, map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"client_timeout_ms":  60000,
			"session_timeout_ms": 30000,
		})
		Expect(s.Connection.SessionTimeout).To(Equal(30 * telem.Second))
		Expect(s.Connection.ClientTimeout).
			To(Equal(30*telem.Second - telem.Millisecond))
	})

	It("Should match the make without regard to case and skip other makes", func(
		ctx SpecContext,
	) {
		opc := e.create(ctx, "OPC", map[string]any{
			"endpoint": "opc.tcp://localhost:4840",
		})
		other := e.create(ctx, "NI", map[string]any{})
		svc := open(ctx)
		Expect(svc.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(opc.Key))).
			Exists(ctx, e.db)).To(BeTrue())
		Expect(e.devices.NewRetrieve().
			Where(device.MatchKeys(other.Key)).
			Exists(ctx, e.db)).To(BeTrue())
	})

	It("Should quarantine a device whose properties do not decode", func(
		ctx SpecContext,
	) {
		dev := device.Device{
			Key:        "bad",
			Location:   "opc.tcp://localhost:4840",
			Rack:       e.racks.EmbeddedKey,
			Make:       opcMake,
			Model:      "OPC UA",
			Name:       "Pump PLC",
			Properties: msgpack.EncodedJSON{"connection": 5},
		}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		svc := open(ctx)
		b, closer := MustSucceed2(e.db.Get([]byte("sy_device_quarantine/bad")))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring("bad"))
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should quarantine a device whose endpoint is not OPC UA", func(
		ctx SpecContext,
	) {
		dev := e.create(ctx, opcMake, map[string]any{
			"endpoint": "http://localhost:4840",
			"username": "operator",
			"password": "hunter2",
		})
		svc := open(ctx)
		b, closer := MustSucceed2(e.db.Get([]byte("sy_device_quarantine/" + dev.Key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(dev.Key))
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	})

	It("Should delete the certificates of a secured device it quarantines", func(
		ctx SpecContext,
	) {
		pem, _ := certtestutil.NewPair()
		dev := e.create(ctx, opcMake, map[string]any{
			"endpoint":           "http://localhost:4840",
			"security_mode":      "Sign",
			"security_policy":    "Basic256Sha256",
			"server_certificate": pem,
			"client_certificate": "/pki/own/certs/client.der",
			"client_private_key": "/pki/own/private/private.pem",
		})
		svc := open(ctx)
		b, closer := MustSucceed2(e.db.Get([]byte("sy_device_quarantine/" + dev.Key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(dev.Key))
		Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
		var statuses []status.Status[any]
		Expect(e.statuses.NewRetrieve[any]().
			Entries(&statuses).
			Exec(ctx, e.db)).To(Succeed())
		Expect(statuses).ToNot(ContainElement(
			HaveField("Message", "Private key file renamed"),
		))
	})
})
