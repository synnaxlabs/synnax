// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package listener_test

import (
	"crypto/tls"
	"crypto/x509"
	"io/fs"
	"net/netip"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/cert/tailscale"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func addr(host string, port uint16) net.Address {
	return net.Address{Host: host, Port: &port}
}

func listenerObj(address, source string) map[string]any {
	return map[string]any{
		"address": address,
		"cert":    map[string]any{"source": source},
	}
}

var _ = Describe("Listener", func() {
	BeforeEach(func() {
		viper.Reset()
		viper.SetDefault(listener.FlagListen, "localhost:9090")
	})

	Describe("Parse", func() {
		It("Should parse a scalar address into a single file-source listener", func() {
			viper.Set(listener.FlagListen, "localhost:9091")
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs).To(HaveLen(1))
			Expect(configs[0].Address).To(Equal(addr("localhost", 9091)))
			Expect(configs[0].Advertise).To(BeTrue())
			Expect(configs[0].Cert.Source).To(Equal(file.SourceType))
			Expect(configs[0].Cert.Cert).To(BeEmpty())
			Expect(configs[0].Cert.Key).To(BeEmpty())
		})

		It("Should parse an unset flag as an empty address", func() {
			viper.Reset()
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs).To(HaveLen(1))
			Expect(configs[0].Address).To(Equal(net.Address{}))
		})

		It("Should parse a bracketed IPv6 address", func() {
			viper.Set(listener.FlagListen, "[::1]:9091")
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs[0].Address).To(Equal(addr("::1", 9091)))
		})

		It("Should parse an address with no port that Validate rejects", func() {
			viper.Set(listener.FlagListen, "localhost")
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs.Validate()).
				To(MatchError(ContainSubstring("a listener requires a port")))
		})

		DescribeTable("Should reject a bad port",
			func(listen any, msg string) {
				viper.Set(listener.FlagListen, listen)
				Expect(
					listener.Parse(viper.GetViper()),
				).Error().
					To(MatchError(ContainSubstring(msg)))
			},
			Entry("scalar", "localhost:abc", `invalid --listen: invalid port "abc"`),
			Entry(
				"list",
				[]any{listenerObj("localhost:65536", "auto")},
				`invalid listen[0].address: invalid port "65536"`,
			),
		)

		It("Should parse a list of listener objects", func() {
			viper.Set(listener.FlagListen, []any{
				map[string]any{
					"address": "core01:9090",
					"cert": map[string]any{
						"source": "file",
						"cert":   "d.crt",
						"key":    "d.key",
					},
					"advertise": true,
				},
				listenerObj("node01:9091", "tailscale"),
			})
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs).To(HaveLen(2))
			Expect(configs[0].Address).To(Equal(addr("core01", 9090)))
			Expect(configs[0].Cert.Cert).To(Equal("d.crt"))
			Expect(configs[0].Advertise).To(BeTrue())
			Expect(configs[1].Cert.Source).To(Equal(tailscale.SourceType))
			Expect(configs[1].Advertise).To(BeFalse())
		})

		DescribeTable("Should parse a boolean field, false when absent",
			func(key string, value any, field func(listener.Config) bool) {
				set := listenerObj("localhost:9090", "file")
				set[key] = value
				viper.Set(listener.FlagListen, []any{
					set,
					listenerObj("node01:9091", "file"),
				})
				configs := MustSucceed(listener.Parse(viper.GetViper()))
				Expect(field(configs[0])).To(BeTrue())
				Expect(field(configs[1])).To(BeFalse())
			},
			Entry("advertise as text", "advertise", "true",
				func(c listener.Config) bool { return c.Advertise }),
			Entry("loopback", "loopback", true,
				func(c listener.Config) bool { return c.Loopback }),
			Entry("loopback as text", "loopback", "true",
				func(c listener.Config) bool { return c.Loopback }),
			Entry("plain-loopback", "plain-loopback", true,
				func(c listener.Config) bool { return c.PlainLoopback }),
			Entry("plain-loopback as text", "plain-loopback", "true",
				func(c listener.Config) bool { return c.PlainLoopback }),
		)

		DescribeTable("Should refuse a value that is not a boolean",
			func(key string, value any, message string) {
				l := listenerObj("localhost:9090", "file")
				l[key] = value
				viper.Set(listener.FlagListen, []any{l})
				Expect(listener.Parse(viper.GetViper())).
					Error().
					To(MatchError("invalid listen[0]." + message))
			},
			Entry("advertise", "advertise", "yes",
				`advertise: "yes" is not true or false`),
			Entry("loopback", "loopback", "plenty",
				`loopback: "plenty" is not true or false`),
			Entry("plain-loopback", "plain-loopback", []any{true},
				`plain-loopback: "[true]" is not true or false`),
		)

		It("Should parse the networks of a listener", func() {
			limited := listenerObj("localhost:9090", "auto")
			limited["networks"] = []any{"192.168.1.20/24", "fd00::/8"}
			viper.Set(listener.FlagListen, []any{
				limited,
				listenerObj("node01:9091", "file"),
			})
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs[0].Networks).To(Equal([]netip.Prefix{
				netip.MustParsePrefix("192.168.1.0/24"),
				netip.MustParsePrefix("fd00::/8"),
			}))
			Expect(configs[1].Networks).To(BeNil())
		})

		DescribeTable(
			"Should refuse networks that it cannot read",
			func(value any, message string) {
				limited := listenerObj("localhost:9090", "auto")
				limited["networks"] = value
				viper.Set(listener.FlagListen, []any{limited})
				Expect(listener.Parse(viper.GetViper())).
					Error().
					To(MatchError(ContainSubstring(
						"invalid listen[0].networks: " + message,
					)))
			},
			Entry(
				"one network with no list",
				"192.168.1.0/24",
				"the value is not a list",
			),
			Entry(
				"an address",
				[]any{"192.168.1.0/24", "192.168.2.1"},
				`"192.168.2.1" is not a network such as 192.168.1.0/24`,
			),
			Entry("no value in the list", []any{nil}, `"<nil>" is not a network`),
			Entry("a number", []any{10}, `"10" is not a network`),
		)

		It("Should ignore a key of a newer Core", func() {
			known := listenerObj("localhost:9090", "auto")
			viper.Set(listener.FlagListen, []any{known})
			want := MustSucceed(listener.Parse(viper.GetViper()))
			newer := listenerObj("localhost:9090", "auto")
			newer["key-of-a-newer-core"] = true
			viper.Set(listener.FlagListen, []any{newer})
			Expect(listener.Parse(viper.GetViper())).To(Equal(want))
		})

		It("Should reject a list combined with --auto-cert", func() {
			viper.Set(cmdcert.FlagAutoCert, true)
			viper.Set(listener.FlagListen, []any{listenerObj("core01:9090", "auto")})
			Expect(listener.Parse(viper.GetViper())).
				Error().
				To(MatchError(ContainSubstring("cannot be combined with a listen list")))
		})

		DescribeTable("Should reject a list combined with a non-default node cert flag",
			func(flag string) {
				viper.Set(flag, "custom.pem")
				viper.Set(
					listener.FlagListen,
					[]any{listenerObj("core01:9090", "auto")},
				)
				Expect(listener.Parse(viper.GetViper())).
					Error().
					To(MatchError(ContainSubstring("cannot be combined with a listen list")))
			},
			Entry("node-cert", cmdcert.FlagNodeCert),
			Entry("node-key", cmdcert.FlagNodeKey),
		)

		It("Should accept a list when the node cert flags hold their defaults", func() {
			viper.SetDefault(
				cmdcert.FlagNodeCert,
				cert.DefaultLoaderConfig.NodeCertPath,
			)
			viper.SetDefault(cmdcert.FlagNodeKey, cert.DefaultLoaderConfig.NodeKeyPath)
			viper.Set(listener.FlagListen, []any{listenerObj("core01:9090", "auto")})
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs).To(HaveLen(1))
		})

		It("Should accept a list when the node cert flags are cleared", func() {
			viper.SetDefault(
				cmdcert.FlagNodeCert,
				cert.DefaultLoaderConfig.NodeCertPath,
			)
			viper.Set(cmdcert.FlagNodeCert, "")
			viper.Set(cmdcert.FlagNodeKey, "")
			viper.Set(listener.FlagListen, []any{listenerObj("core01:9090", "auto")})
			configs := MustSucceed(listener.Parse(viper.GetViper()))
			Expect(configs).To(HaveLen(1))
		})

		It(
			"Should parse a corporate-plus-tailnet deployment with default node cert flags",
			func() {
				viper.SetDefault(
					cmdcert.FlagNodeCert,
					cert.DefaultLoaderConfig.NodeCertPath,
				)
				viper.SetDefault(
					cmdcert.FlagNodeKey,
					cert.DefaultLoaderConfig.NodeKeyPath,
				)
				viper.Set(listener.FlagListen, []any{
					map[string]any{
						"address":   "localhost:9091",
						"cert":      map[string]any{"source": "auto"},
						"advertise": true,
					},
					map[string]any{
						"address": "0.0.0.0:9090",
						"cert": map[string]any{
							"source": "file",
							"cert":   "/etc/acm/server.crt",
							"key":    "/etc/acm/server.key",
						},
					},
					listenerObj("core01.example-tailnet.ts.net:9089", "tailscale"),
				})
				configs := MustSucceed(listener.Parse(viper.GetViper()))
				Expect(configs).To(HaveLen(3))
				Expect(configs.Validate()).To(Succeed())
				Expect(
					configs.AdvertiseAddress(),
				).To(Equal(addr("localhost", 9091)))
			},
		)
	})

	Describe("ParseBool", func() {
		DescribeTable("Should convert",
			func(value any, expected bool) {
				Expect(listener.ParseBool(value)).To(Equal(expected))
			},
			Entry("a boolean", true, true),
			Entry("true as text", "true", true),
			Entry("false as text", "false", false),
			Entry("a number", 1, true),
			Entry("empty text", "", false),
			Entry("no value", nil, false),
		)
		DescribeTable("Should refuse",
			func(value any, message string) {
				Expect(listener.ParseBool(value)).Error().To(MatchError(message))
			},
			Entry("other text", "yes", `"yes" is not true or false`),
			Entry("a list", []any{true}, `"[true]" is not true or false`),
		)
	})

	Describe("ParseNetwork", func() {
		DescribeTable("Should give the network",
			func(s, want string) {
				Expect(listener.ParseNetwork(s)).To(Equal(netip.MustParsePrefix(want)))
			},
			Entry("of IPv4", "192.168.1.0/24", "192.168.1.0/24"),
			Entry("of an address in it", "192.168.1.20/24", "192.168.1.0/24"),
			Entry("of IPv6", "fd00::1/64", "fd00::/64"),
		)
		DescribeTable("Should refuse",
			func(s string) {
				Expect(listener.ParseNetwork(s)).Error().To(MatchError(
					`"` + s + `" is not a network such as 192.168.1.0/24`,
				))
			},
			Entry("an address", "192.168.1.0"),
			Entry("a name", "lab"),
			Entry("nothing", ""),
			Entry("a zone", "fe80::1%eth0/64"),
			Entry("IPv4 in the form of IPv6", "::ffff:192.168.1.0/120"),
		)
	})

	Describe("Validate", func() {
		It("Should accept a valid configuration", func() {
			Expect(listener.Configs{
				{Address: addr("a", 9090)},
				{Address: addr("b", 9091)},
			}.Validate()).To(Succeed())
		})

		It("Should require at least one listener", func() {
			Expect(listener.Configs(nil).Validate()).
				To(MatchError(ContainSubstring("at least one listener is required")))
		})

		It("Should reject an empty address", func() {
			Expect(listener.Configs{{}}.Validate()).
				To(MatchError(ContainSubstring("address")))
		})

		DescribeTable("Should accept a loopback listener on a loopback host",
			func(a net.Address) {
				Expect(listener.Configs{{Address: a, Loopback: true}}.Validate()).
					To(Succeed())
			},
			Entry("localhost", addr("localhost", 9090)),
			Entry("127.0.0.1", addr("127.0.0.1", 9090)),
		)

		DescribeTable("Should reject networks that serve no one",
			func(networks any, loopback bool, message string) {
				limited := listenerObj("localhost:9090", "auto")
				limited["networks"] = networks
				limited["loopback"] = loopback
				viper.Reset()
				viper.Set(listener.FlagListen, []any{limited})
				Expect(MustSucceed(listener.Parse(viper.GetViper())).Validate()).To(
					SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					),
				)
			},
			Entry("an empty list", []any{}, false, "the list has no network"),
			Entry("a key with no value", nil, false, "the list has no network"),
			Entry(
				"a loopback listener",
				[]any{"192.168.1.0/24"},
				true,
				"a loopback listener serves no network",
			),
		)

		It("Should accept a listener with networks", func() {
			Expect(listener.Configs{{
				Address:  addr("localhost", 9090),
				Cert:     listener.CertConfig{Source: auto.SourceType},
				Networks: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")},
			}}.Validate()).To(Succeed())
		})

		It("Should reject a loopback listener on any other host", func() {
			Expect(
				listener.Configs{
					{Address: addr("core01", 9090), Loopback: true},
				}.Validate(),
			).
				To(MatchError(ContainSubstring(
					`a loopback listener must use the host localhost or 127.0.0.1, not "core01"`,
				)))
		})

		It("Should reject more than one advertised listener", func() {
			Expect(listener.Configs{
				{Address: addr("a", 9090), Advertise: true},
				{Address: addr("b", 9091), Advertise: true},
			}.Validate()).To(MatchError(ContainSubstring("at most one listener may advertise")))
		})

		It("Should reject duplicate addresses", func() {
			Expect(listener.Configs{
				{Address: addr("a", 9090)},
				{Address: addr("a", 9090)},
			}.Validate()).To(MatchError(ContainSubstring("duplicate listener address")))
		})

		DescribeTable("Should reject a cert or key path on a source that ignores them",
			func(source, certPath, keyPath string) {
				Expect(listener.Configs{
					{
						Address: addr("a", 9090),
						Cert: listener.CertConfig{
							Source: source,
							Cert:   certPath,
							Key:    keyPath,
						},
					},
				}.Validate()).To(MatchError(ContainSubstring("does not read a cert or key path")))
			},
			Entry("auto with cert path", auto.SourceType, "n.crt", ""),
			Entry("auto with key path", auto.SourceType, "", "n.key"),
			Entry("tailscale with cert path", tailscale.SourceType, "n.crt", ""),
		)

		It("Should accept a cert and key path on the file source", func() {
			Expect(listener.Configs{
				{
					Address: addr("a", 9090),
					Cert: listener.CertConfig{
						Source: file.SourceType,
						Cert:   "n.crt",
						Key:    "n.key",
					},
				},
			}.Validate()).To(Succeed())
		})
	})

	Describe("ValidateAdvertiseSource", func() {
		It("Should reject a tailscale source on the advertised listener", func() {
			Expect(listener.Configs{
				{
					Address:   addr("a", 9090),
					Cert:      listener.CertConfig{Source: tailscale.SourceType},
					Advertise: true,
				},
				{
					Address: addr("b", 9091),
					Cert:    listener.CertConfig{Source: auto.SourceType},
				},
			}.ValidateAdvertiseSource()).
				To(MatchError(ContainSubstring("advertised listener cannot use the Tailscale source")))
		})

		It("Should reject a tailscale source on the implicit first listener", func() {
			Expect(listener.Configs{
				{
					Address: addr("a", 9090),
					Cert:    listener.CertConfig{Source: tailscale.SourceType},
				},
				{
					Address: addr("b", 9091),
					Cert:    listener.CertConfig{Source: auto.SourceType},
				},
			}.ValidateAdvertiseSource()).
				To(MatchError(ContainSubstring("advertised listener cannot use the Tailscale source")))
		})

		It("Should accept a tailscale source on a non-advertised listener", func() {
			Expect(listener.Configs{
				{
					Address:   addr("a", 9090),
					Cert:      listener.CertConfig{Source: auto.SourceType},
					Advertise: true,
				},
				{
					Address: addr("b", 9091),
					Cert:    listener.CertConfig{Source: tailscale.SourceType},
				},
			}.ValidateAdvertiseSource()).To(Succeed())
		})
	})

	Describe("AdvertiseAddress", func() {
		It("Should return the first listener when none advertise", func() {
			Expect(listener.Configs{
				{Address: addr("a", 1)},
				{Address: addr("b", 2)},
			}.AdvertiseAddress()).To(Equal(addr("a", 1)))
		})

		It("Should return the advertised listener", func() {
			Expect(listener.Configs{
				{Address: addr("a", 1)},
				{Address: addr("b", 2), Advertise: true},
			}.AdvertiseAddress()).To(Equal(addr("b", 2)))
		})
	})

	Describe("AdvertiseIndex", func() {
		It("Should return 0 when no listener advertises", func() {
			Expect(listener.Configs{
				{Address: addr("a", 1)},
				{Address: addr("b", 2)},
			}.AdvertiseIndex()).To(Equal(0))
		})

		It("Should return the index of the advertised listener", func() {
			Expect(listener.Configs{
				{Address: addr("a", 1)},
				{Address: addr("b", 2)},
				{Address: addr("c", 3), Advertise: true},
			}.AdvertiseIndex()).To(Equal(2))
		})
	})

	Describe("Loopback", func() {
		It("Should be true when every listener is loopback", func() {
			Expect(listener.Configs{
				{Address: addr("localhost", 1), Loopback: true},
				{Address: addr("127.0.0.1", 2), Loopback: true},
			}.Loopback()).To(BeTrue())
		})

		It("Should be false when any listener is not loopback", func() {
			Expect(listener.Configs{
				{Address: addr("localhost", 1), Loopback: true},
				{Address: addr("localhost", 2)},
			}.Loopback()).To(BeFalse())
		})
	})

	Describe("DriverConnection", func() {
		var (
			bound = addr("localhost", 9191)
			lc    cert.LoaderConfig
		)
		BeforeEach(func() {
			lc = cert.LoaderConfig{FS: xfs.NewMem()}
			testutil.GenerateCerts(lc.FS)
		})

		DescribeTable("Should connect without TLS, at 127.0.0.1",
			func(host string, loopback bool) {
				Expect(listener.Configs{{
					Address:       addr(host, 0),
					Loopback:      loopback,
					PlainLoopback: true,
				}}.DriverConnection(
					addr(host, 9191),
					false,
					// It reads no certificate.
					cert.LoaderConfig{FS: xfs.NewMem()},
				)).To(Equal(listener.DriverConnection{
					Address:  addr("127.0.0.1", 9191),
					Insecure: true,
				}))
			},
			Entry("to a listener on this computer", "localhost", true),
			Entry("to a listener on every interface", "localhost", false),
			Entry("to a listener on every IPv4 interface", "0.0.0.0", false),
		)

		DescribeTable("Should verify the certificate of the Core",
			func(host string, plain bool) {
				connection := MustSucceed(listener.Configs{{
					Address:       addr(host, 9191),
					PlainLoopback: plain,
				}}.DriverConnection(addr(host, 9191), false, lc))
				Expect(connection.Address).To(Equal(addr(host, 9191)))
				Expect(connection.Insecure).To(BeFalse())
				loader := MustSucceed(cert.NewLoader(lc))
				Expect(connection.TrustAnchorsPEM).
					To(Equal(MustSucceed(loader.TrustAnchorsPEM())))
			},
			Entry("with no plain loopback", "localhost", false),
			// On macOS and Windows, another program can answer at 127.0.0.1.
			Entry("on one address of a network", "192.0.2.10", true),
			Entry("on a name of a network", "test-cell-2", true),
		)

		It("Should connect to the advertised listener", func() {
			connection := MustSucceed(listener.Configs{
				{Address: addr("localhost", 9090), PlainLoopback: true},
				{Address: bound, Advertise: true},
			}.DriverConnection(bound, false, lc))
			Expect(connection.Address).To(Equal(bound))
			Expect(connection.Insecure).To(BeFalse())
		})

		It("Should connect to the address of a Core without TLS", func() {
			Expect(listener.Configs{{
				Address:       addr("0.0.0.0", 9191),
				PlainLoopback: true,
			}}.DriverConnection(addr("0.0.0.0", 9191), true, cert.LoaderConfig{})).
				To(Equal(listener.DriverConnection{
					Address:  addr("0.0.0.0", 9191),
					Insecure: true,
				}))
		})

		It("Should fail when it needs a certificate and finds none", func() {
			Expect(listener.Configs{{Address: bound}}.DriverConnection(
				bound,
				false,
				cert.LoaderConfig{FS: xfs.NewMem()},
			)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Resolve", func() {
		var (
			prov      security.Provider
			coreFC    cert.FactoryConfig
			foreignFC cert.FactoryConfig
		)
		BeforeEach(func() {
			coreFS := xfs.NewMem()
			testutil.GenerateCerts(coreFS)
			prov = MustSucceed(security.NewProvider(security.ProviderConfig{
				FS:       coreFS,
				Insecure: new(false),
			}))
			coreFC = cert.FactoryConfig{
				FS:      coreFS,
				KeySize: testutil.SmallKeySize,
			}
			foreignFS := xfs.NewMem()
			testutil.GenerateCerts(foreignFS)
			foreignFC = cert.FactoryConfig{
				FS:      foreignFS,
				KeySize: testutil.SmallKeySize,
			}
		})

		It("Should carry the plain loopback field to a secure server listener", func() {
			configs := listener.Configs{
				{
					Address:       addr("localhost", 9090),
					Cert:          listener.CertConfig{Source: auto.SourceType},
					PlainLoopback: true,
				},
				{
					Address: addr("localhost", 9091),
					Cert:    listener.CertConfig{Source: auto.SourceType},
				},
			}
			listeners := MustSucceed(configs.Resolve(prov, coreFC, false, false))
			Expect(listeners[0].PlainLoopback).To(BeTrue())
			Expect(listeners[1].PlainLoopback).To(BeFalse())
		})

		Describe("With no node certificate on the disk", func() {
			var (
				emptyFC   cert.FactoryConfig
				emptyProv security.Provider
			)
			BeforeEach(func() {
				emptyFC = cert.FactoryConfig{
					FS:      xfs.NewMem(),
					KeySize: testutil.SmallKeySize,
				}
				emptyProv = MustSucceed(security.NewProvider(security.ProviderConfig{
					LoaderConfig: emptyFC.LoaderConfig,
					Insecure:     new(false),
				}))
			})
			It(
				"Should serve a listener that signs its own, also to the Driver",
				func() {
					listeners := MustSucceed(listener.Configs{{
						Address:   addr("localhost", 9090),
						Cert:      listener.CertConfig{Source: auto.SourceType},
						Advertise: true,
					}}.Resolve(emptyProv, emptyFC, false, true))
					Expect(listeners[0].TLS).ToNot(BeNil())
				},
			)
			It("Should refuse a listener that serves it", func() {
				Expect(listener.Configs{{
					Address: addr("localhost", 9090),
					Cert:    listener.CertConfig{Source: file.SourceType},
				}}.Resolve(emptyProv, emptyFC, false, false)).Error().To(And(
					MatchError(ContainSubstring("node certificate not found")),
					MatchError(func(err error) bool {
						return errors.Is(err, cert.ErrInvalid) &&
							errors.Is(err, validate.ErrValidation)
					}, "an invalid certificate that a person must fix"),
				))
			})
		})

		DescribeTable("Should carry the loopback field to the server listener",
			func(insecure bool) {
				listeners := MustSucceed(listener.Configs{
					{
						Address:  addr("localhost", 9090),
						Cert:     listener.CertConfig{Source: file.SourceType},
						Loopback: true,
					},
					{
						Address: addr("localhost", 9091),
						Cert:    listener.CertConfig{Source: file.SourceType},
					},
				}.Resolve(prov, coreFC, insecure, false))
				Expect(listeners[0].Loopback).To(BeTrue())
				Expect(listeners[1].Loopback).To(BeFalse())
			},
			Entry("secure", false),
			Entry("insecure", true),
		)

		DescribeTable("Should carry the networks to the server listener",
			func(insecure bool) {
				networks := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
				listeners := MustSucceed(listener.Configs{{
					Address:  addr("localhost", 9090),
					Cert:     listener.CertConfig{Source: file.SourceType},
					Networks: networks,
				}}.Resolve(prov, coreFC, insecure, false))
				Expect(listeners[0].Networks).To(Equal(networks))
			},
			Entry("secure", false),
			Entry("insecure", true),
		)

		It("Should give the certificate source of each secure listener", func() {
			listeners := MustSucceed(listener.Configs{
				{
					Address: addr("localhost", 9090),
					Cert:    listener.CertConfig{Source: file.SourceType},
				},
			}.Resolve(prov, coreFC, false, false))
			c := MustSucceed(listeners[0].Source.GetCertificate(&tls.ClientHelloInfo{}))
			Expect(MustSucceed(x509.ParseCertificate(c.Certificate[0])).DNSNames).
				To(ContainElement("localhost"))
		})

		It("Should give no certificate source in insecure mode", func() {
			listeners := MustSucceed(listener.Configs{
				{
					Address: addr("localhost", 9090),
					Cert:    listener.CertConfig{Source: file.SourceType},
				},
			}.Resolve(prov, coreFC, true, false))
			Expect(listeners[0].Source).To(BeNil())
			Expect(listeners[0].TLS).To(BeNil())
		})

		DescribeTable("Should reject a missing or unknown certificate source",
			func(source, message string) {
				Expect(listener.Configs{
					{
						Address: addr("localhost", 9090),
						Cert:    listener.CertConfig{Source: file.SourceType},
					},
					{
						Address: addr("localhost", 9091),
						Cert:    listener.CertConfig{Source: source},
					},
				}.Resolve(prov, coreFC, false, false)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("listeners_1.cert.source")),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("an unknown source", "bogus", "unknown certificate source"),
			Entry("no source", "", "a certificate source is required"),
		)

		It(
			"Should accept an advertised certificate covering the advertised host",
			func() {
				listeners := MustSucceed(listener.Configs{
					{
						Address:   addr("localhost", 9090),
						Cert:      listener.CertConfig{Source: file.SourceType},
						Advertise: true,
					},
				}.Resolve(prov, coreFC, false, false))
				Expect(listeners).To(HaveLen(1))
				Expect(listeners[0].TLS).ToNot(BeNil())
			},
		)

		It(
			"Should accept an advertised certificate an unrelated CA signed when the Driver is off",
			func() {
				listeners := MustSucceed(listener.Configs{
					{
						Address:   addr("localhost", 9090),
						Cert:      listener.CertConfig{Source: file.SourceType},
						Advertise: true,
					},
				}.Resolve(prov, foreignFC, false, false))
				Expect(listeners).To(HaveLen(1))
				Expect(listeners[0].TLS).ToNot(BeNil())
			},
		)

		It(
			"Should check the advertised host when the Driver is off",
			func() {
				Expect(listener.Configs{
					{
						Address:   addr("0.0.0.0", 9090),
						Cert:      listener.CertConfig{Source: file.SourceType},
						Advertise: true,
					},
				}.Resolve(prov, foreignFC, false, false)).
					Error().
					To(MatchError(ContainSubstring("does not cover that host")))
			},
		)

		It(
			"Should reject an advertised certificate missing the advertised host",
			func() {
				Expect(listener.Configs{
					{
						Address:   addr("0.0.0.0", 9090),
						Cert:      listener.CertConfig{Source: file.SourceType},
						Advertise: true,
					},
				}.Resolve(prov, coreFC, false, false)).
					Error().
					To(MatchError(ContainSubstring("does not cover that host")))
			},
		)

		It(
			"Should not contact tailscaled for an advertised Tailscale listener",
			func() {
				listeners := MustSucceed(listener.Configs{
					{
						Address:   addr("node01.example-tailnet.ts.net", 9090),
						Cert:      listener.CertConfig{Source: tailscale.SourceType},
						Advertise: true,
					},
				}.Resolve(prov, coreFC, false, false))
				Expect(listeners).To(HaveLen(1))
			},
		)

		It("Should sign an auto certificate for an advertised IPv6 host", func() {
			listeners := MustSucceed(listener.Configs{
				{
					Address:   addr("::1", 9090),
					Cert:      listener.CertConfig{Source: auto.SourceType},
					Advertise: true,
				},
			}.Resolve(prov, coreFC, false, true))
			c := MustSucceed(listeners[0].Source.GetCertificate(&tls.ClientHelloInfo{}))
			leaf := MustSucceed(x509.ParseCertificate(c.Certificate[0]))
			Expect(leaf.VerifyHostname("::1")).To(Succeed())
		})

		It("Should not check a listener that is not advertised", func() {
			listeners := MustSucceed(listener.Configs{
				{
					Address:   addr("localhost", 9090),
					Cert:      listener.CertConfig{Source: file.SourceType},
					Advertise: true,
				},
				{
					Address: addr("0.0.0.0", 9091),
					Cert:    listener.CertConfig{Source: file.SourceType},
				},
			}.Resolve(prov, coreFC, false, false))
			Expect(listeners).To(HaveLen(2))
		})

		It(
			"Should accept an externally issued node certificate when only the Driver dials",
			func() {
				lc := foreignFC.LoaderConfig
				lc.CACertPath = "absent.crt"
				extProv := MustSucceed(security.NewProvider(security.ProviderConfig{
					LoaderConfig: lc,
					Insecure:     new(false),
				}))
				extFC := foreignFC
				extFC.LoaderConfig = lc
				listeners := MustSucceed(listener.Configs{
					{
						Address:   addr("localhost", 9090),
						Cert:      listener.CertConfig{Source: file.SourceType},
						Advertise: true,
					},
				}.Resolve(extProv, extFC, false, true))
				Expect(listeners).To(HaveLen(1))
				Expect(listeners[0].TLS).ToNot(BeNil())
			},
		)

		It(
			"Should reject a certificate outside the trust anchors when only the Driver dials",
			func() {
				Expect(listener.Configs{
					{
						Address:   addr("localhost", 9090),
						Cert:      listener.CertConfig{Source: file.SourceType},
						Advertise: true,
					},
				}.Resolve(prov, foreignFC, false, true)).
					Error().
					To(MatchError(ContainSubstring("the embedded Driver cannot verify it")))
			},
		)

		Describe("A CA outside its dates", func() {
			const year = 365 * 24 * time.Hour
			// resolve resolves c, which the embedded Driver connects to, with a CA that
			// was made age ago.
			resolve := func(
				age time.Duration,
				c listener.Config,
			) ([]listener.Listener, error) {
				GinkgoHelper()
				fc := cert.FactoryConfig{
					FS:      xfs.NewMem(),
					KeySize: testutil.SmallKeySize,
				}
				made := cert.FactoryConfig{
					Now: func() time.Time { return time.Now().Add(-age) },
				}
				Expect(MustSucceed(cert.NewFactory(fc, made)).CreateCAPair()).
					To(Succeed())
				p := MustSucceed(security.NewProvider(security.ProviderConfig{
					LoaderConfig: fc.LoaderConfig,
					Insecure:     new(false),
				}))
				c.Cert.Source = auto.SourceType
				return listener.Configs{c}.Resolve(p, fc, false, true)
			}
			DescribeTable("Should serve a listener that the Driver needs no CA for",
				func(age time.Duration, host string, loopback bool) {
					listeners := MustSucceed(resolve(age, listener.Config{
						Address:       addr(host, 9090),
						Loopback:      loopback,
						PlainLoopback: true,
					}))
					Expect(listeners[0].TLS).ToNot(BeNil())
				},
				Entry("from the future, on this computer", -year, "localhost", true),
				Entry("from the future, on every interface", -year, "localhost", false),
				Entry("that ended, on this computer", 21*year, "localhost", true),
				Entry("that ended, on every interface", 21*year, "localhost", false),
			)
			DescribeTable(
				"Should refuse a listener that the Driver verifies",
				func(age time.Duration, host string, plain bool) {
					Expect(resolve(age, listener.Config{
						Address:       addr(host, 9090),
						PlainLoopback: plain,
					})).Error().To(MatchError(And(
						ContainSubstring("the embedded Driver cannot verify it"),
						ContainSubstring("certificate has expired or is not yet valid"),
					)))
				},
				Entry(
					"from the future, with no plain loopback",
					-year,
					"localhost",
					false,
				),
				Entry(
					"from the future, on a network address",
					-year,
					"192.0.2.10",
					true,
				),
				Entry(
					"that ended, with no plain loopback",
					21*year,
					"localhost",
					false,
				),
				Entry("that ended, on a network address", 21*year, "192.0.2.10", true),
			)
		})

		It("Should refuse a CA with no key", func() {
			fc := cert.FactoryConfig{
				FS:      xfs.NewMem(),
				KeySize: testutil.SmallKeySize,
			}
			f := MustSucceed(cert.NewFactory(fc))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(fc.FS.Remove(f.Config().AbsoluteCAKeyPath())).To(Succeed())
			p := MustSucceed(security.NewProvider(security.ProviderConfig{
				LoaderConfig: fc.LoaderConfig,
				Insecure:     new(false),
			}))
			Expect(listener.Configs{{
				Address:       addr("localhost", 9090),
				Cert:          listener.CertConfig{Source: auto.SourceType},
				PlainLoopback: true,
			}}.Resolve(p, fc, false, true)).Error().To(MatchError(fs.ErrNotExist))
		})

		Describe("ML-DSA certificates", func() {
			var mldsaFS xfs.FS
			BeforeEach(func() {
				mldsaFS = xfs.NewMem()
				f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
					FS:           mldsaFS,
					Hosts:        []string{"localhost"},
					KeyAlgorithm: cert.KeyAlgorithmMLDSA65,
				}))
				Expect(f.CreateCAPair()).To(Succeed())
				Expect(f.CreateNodePair()).To(Succeed())
			})

			resolve := func(lc cert.LoaderConfig) error {
				GinkgoHelper()
				lc.FS = mldsaFS
				p := MustSucceed(security.NewProvider(security.ProviderConfig{
					LoaderConfig: lc,
					Insecure:     new(false),
				}))
				_, err := listener.Configs{
					{
						Address:   addr("localhost", 9090),
						Cert:      listener.CertConfig{Source: file.SourceType},
						Advertise: true,
					},
				}.Resolve(p, cert.FactoryConfig{LoaderConfig: lc}, false, true)
				return err
			}

			It(
				"Should accept ML-DSA files made by synnax cert while the Driver dials",
				func() {
					Expect(resolve(cert.LoaderConfig{})).To(Succeed())
				},
			)

			It(
				"Should accept a supplied ML-DSA certificate while the Driver dials",
				func() {
					Expect(resolve(cert.LoaderConfig{CACertPath: "absent.crt"})).
						To(Succeed())
				},
			)
		})
	})
})
