// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Discover", func() {
	Describe("Handshake", func() {
		noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

		// handshake dials server and runs a handshake with cfg on the connection.
		handshake := func(
			ctx context.Context,
			server *httptest.Server,
			cfg *tls.Config,
		) error {
			GinkgoHelper()
			addr := server.Listener.Addr().String()
			conn := MustSucceed(net.Dial("tcp", addr))
			DeferCleanup(conn.Close)
			return driver.Handshake(ctx, conn, addr, cfg)
		}

		// trusting returns a TLS config that trusts the certificate of server.
		trusting := func(server *httptest.Server) *tls.Config {
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
		}

		// critical returns a TLS server whose self-signed certificate has a critical
		// extension that no verifier handles.
		critical := func() *httptest.Server {
			GinkgoHelper()
			key := MustSucceed(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			tmpl := &x509.Certificate{
				SerialNumber:          big.NewInt(1),
				NotBefore:             time.Now().Add(-time.Hour),
				NotAfter:              time.Now().Add(time.Hour),
				KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
				ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
				BasicConstraintsValid: true,
				IsCA:                  true,
				IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
				ExtraExtensions: []pkix.Extension{{
					Id:       asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1},
					Critical: true,
					Value:    []byte{0x05, 0x00},
				}},
			}
			der := MustSucceed(
				x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key),
			)
			s := httptest.NewUnstartedServer(noop)
			s.TLS = &tls.Config{Certificates: []tls.Certificate{
				{Certificate: [][]byte{der}, PrivateKey: key},
			}}
			s.StartTLS()
			DeferCleanup(s.Close)
			return s
		}

		// expectFailure expects err to be a driver.Failure with message and a
		// description that gives advice.
		expectFailure := func(err error, message, advice string) {
			GinkgoHelper()
			f := MustBeOk(errors.AsType[driver.Failure](err))
			Expect(f.Message).To(Equal(message))
			Expect(f.Description).To(ContainSubstring(advice))
		}

		var server *httptest.Server

		BeforeEach(func() {
			server = httptest.NewTLSServer(noop)
			DeferCleanup(server.Close)
		})

		It("Should secure a connection to a server that the roots trust",
			func(ctx SpecContext) {
				Expect(handshake(ctx, server, trusting(server))).To(Succeed())
			},
		)

		It("Should not trust a certificate that the roots do not sign",
			func(ctx SpecContext) {
				// Roots other than the system pool keep the platform verifier out.
				cfg := &tls.Config{
					MinVersion: tls.VersionTLS12,
					RootCAs:    x509.NewCertPool(),
				}
				expectFailure(
					handshake(ctx, server, cfg),
					"Certificate not trusted",
					"Set the CA certificate that signed the certificate of the server.",
				)
			},
		)

		It("Should not trust a certificate with an unhandled critical extension",
			func(ctx SpecContext) {
				server := critical()
				expectFailure(
					handshake(ctx, server, trusting(server)),
					"Certificate not trusted",
					"Check the certificate of the server, or set the CA certificate "+
						"that signed it.",
				)
			},
		)

		It("Should reject a certificate that does not name the host",
			func(ctx SpecContext) {
				cfg := trusting(server)
				cfg.ServerName = "other.test"
				expectFailure(
					handshake(ctx, server, cfg),
					"Certificate does not match the address",
					"Connect with a host name that the certificate names.",
				)
			},
		)

		It("Should offer a hybrid post-quantum key exchange with no config",
			func(ctx SpecContext) {
				server := httptest.NewUnstartedServer(noop)
				server.Config.ErrorLog = log.New(io.Discard, "", 0)
				server.TLS = &tls.Config{}
				curves := RecordCurves(server.TLS)
				server.StartTLS()
				DeferCleanup(server.Close)
				f := MustBeOk(
					errors.AsType[driver.Failure](handshake(ctx, server, nil)),
				)
				Expect(f.Message).To(Equal("Certificate not trusted"))
				Eventually(curves).Should(Equal([]tls.CurveID{tls.X25519MLKEM768}))
			},
		)

		It("Should report a server that does not use TLS", func(ctx SpecContext) {
			plain := httptest.NewServer(noop)
			DeferCleanup(plain.Close)
			expectFailure(
				handshake(ctx, plain, nil),
				"Server does not use TLS",
				"Turn off TLS, or connect to the TLS port of the server.",
			)
		})
	})

	DescribeTable(
		"FormatOf",
		func(data []byte, format payload.Format) {
			Expect(driver.FormatOf(data)).To(Equal(format))
		},
		Entry("a JSON object", []byte(`{"v":1}`), payload.FormatJSON),
		Entry("a JSON number", []byte("12.5"), payload.FormatJSON),
		Entry("text that is not JSON", []byte("ON"), payload.FormatText),
		Entry(
			"bytes that are not text",
			[]byte{0xff, 0xfe, 0x01},
			payload.FormatBinary,
		),
	)

	DescribeTable(
		"Display",
		func(
			data []byte,
			format payload.Format,
			limit int,
			shown string,
			truncated bool,
		) {
			s, t := driver.Display(data, format, limit)
			Expect(s).To(Equal(shown))
			Expect(t).To(Equal(truncated))
		},
		Entry(
			"JSON as text",
			[]byte(`{"v":1}`),
			payload.FormatJSON,
			16,
			`{"v":1}`,
			false,
		),
		Entry(
			"text at the limit",
			[]byte("abcd"),
			payload.FormatText,
			4,
			"abcd",
			false,
		),
		Entry(
			"the start of text",
			[]byte("abcdef"),
			payload.FormatText,
			4,
			"abcd",
			true,
		),
		Entry(
			"text cut at a rune boundary",
			[]byte("ééé"),
			payload.FormatText,
			5,
			"éé",
			true,
		),
		Entry(
			"binary as hex",
			[]byte{0xff, 0xfe, 0x01},
			payload.FormatBinary,
			16,
			"fffe01",
			false,
		),
		Entry(
			"the start of binary",
			[]byte{0xff, 0xfe, 0x01},
			payload.FormatBinary,
			2,
			"fffe",
			true,
		),
	)

	DescribeTable("CutText",
		func(text string, limit int, cut string) {
			Expect(driver.CutText([]byte(text), limit)).To(Equal(cut))
		},
		Entry("text that fits", "abc", 3, "abc"),
		Entry("the start of long text", "abcdef", 4, "abcd"),
		Entry("text cut at a rune boundary", "ééé", 5, "éé"),
		Entry("a rune longer than the limit", "é", 1, ""),
	)

	Describe("Infer", func() {
		It("Should return the shapes of the JSON documents and each document", func() {
			shapes, samples := driver.Infer([]json.Document{
				{Data: []byte(`{"pressure":12.5}`)},
				{Data: []byte("ON")},
			}, driver.FormatOf)
			Expect(shapes).To(HaveLen(1))
			Expect(shapes[0].Fields).To(HaveLen(1))
			Expect(shapes[0].Fields[0].Pointer).To(Equal("/pressure"))
			Expect(samples).To(Equal([]driver.Sample{
				{Format: payload.FormatJSON, Payload: `{"pressure":12.5}`},
				{Format: payload.FormatText, Payload: "ON"},
			}))
		})

		It("Should give a document that is not JSON the format of formatOf", func() {
			_, samples := driver.Infer(
				[]json.Document{{Data: []byte("ON")}, {Data: []byte(`{"v":1}`)}},
				func([]byte) payload.Format { return payload.FormatBinary },
			)
			Expect(samples).To(Equal([]driver.Sample{
				{Format: payload.FormatBinary, Payload: "4f4e"},
				{Format: payload.FormatJSON, Payload: `{"v":1}`},
			}))
		})

		It("Should cut a document that is longer than the display limit", func() {
			data := []byte(strings.Repeat("a", driver.DisplayLimit+1))
			_, samples := driver.Infer([]json.Document{{Data: data}}, driver.FormatOf)
			Expect(samples).To(HaveLen(1))
			Expect(samples[0].Truncated).To(BeTrue())
			Expect(samples[0].Payload).To(HaveLen(driver.DisplayLimit))
		})
	})
})
