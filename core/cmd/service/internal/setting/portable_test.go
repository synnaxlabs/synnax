// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package setting_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var secretsKey = base64.StdEncoding.EncodeToString(
	[]byte("0123456789abcdef0123456789abcdef"),
)

var _ = Describe("Portable", func() {
	var (
		// dir is the working folder of the older Core, and certs has its certificates.
		dir, certs string
		resolve    func(string) (string, error)
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		certs = filepath.Join(dir, "certs")
		resolve = func(path string) (string, error) {
			if filepath.IsAbs(path) {
				return path, nil
			}
			return filepath.Join(dir, path), nil
		}
	})
	certify := func(hosts ...string) {
		GinkgoHelper()
		factory := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			CertsDir: certs,
			Hosts:    hosts,
		}))
		Expect(factory.CreateAll()).To(Succeed())
	}
	write := func(name, content string) {
		GinkgoHelper()
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)).
			To(Succeed())
	}
	// settings returns the settings of a Core with the lines in its config file.
	settings := func(lines string) *viper.Viper {
		GinkgoHelper()
		v := viper.New()
		v.SetConfigType("yaml")
		for key, value := range map[string]string{
			"listen": "localhost:9090", "username": "synnax", "certs-dir": "certs",
			"ca-cert": "ca.crt", "ca-key": "ca.key",
			"node-cert": "node.crt", "node-key": "node.key",
		} {
			v.SetDefault(key, value)
		}
		Expect(v.ReadConfig(strings.NewReader(lines))).To(Succeed())
		return v
	}
	collect := func(lines string) *setting.Portable {
		GinkgoHelper()
		return new(MustSucceed(setting.Collect(settings(lines), resolve)))
	}
	// adopt returns the settings of an installed Core with the config data that adopted
	// p.
	adopt := func(data string, p *setting.Portable) *viper.Viper {
		GinkgoHelper()
		v := viper.New()
		v.SetConfigType("yaml")
		Expect(v.ReadConfig(strings.NewReader(string(MustSucceed(
			setting.Adopt([]byte(data), "/core/data 2", p, "/core/certs 2"),
		))))).To(Succeed())
		return v
	}
	// installed is the config file of a new Core.
	const installed = "# Set by the installer\nauto-cert: false\n" +
		"certs-dir: /core/certs\ndata: /core/data\ninsecure: false # Ask IT first\n" +
		"# Where it listens\nlisten:\n    - address: localhost:9090\n      cert:\n" +
		"        source: auto\n      loopback: true\n      plain-loopback: true\n" +
		"task-op-timeout: 1m\n"

	Describe("Collect", func() {
		It("Should take the content of each file", func() {
			certify("localhost")
			write("license.txt", "\ufeffthe license\n")
			write("key.txt", secretsKey+"\n")
			p := collect("license-file: license.txt\nsecrets-key-file: key.txt\n")
			Expect(p.LicenseKey).To(Equal("the license"))
			Expect(p.SecretsKey).To(Equal(secretsKey))
			Expect(p.Certificates()).To(HaveLen(4))
			for name, content := range testutil.ReadDir(certs) {
				Expect(p.Certificates()).To(HaveKeyWithValue(name, []byte(content)))
			}
		})

		It("Should take the settings that the file has", func() {
			p := collect("listen: 0.0.0.0:9091\ninsecure: true\nusername: admin\n" +
				"license-key: the license\nsecrets-key: " + secretsKey + "\n" +
				"license-file: none.txt\nsecrets-key-file: none.txt\n" +
				"no-driver: true\nenable-integrations: [ni, opc]\n" +
				"task-op-timeout: 2m\ntask-worker-count: 8\n")
			Expect(p).To(Equal(&setting.Portable{
				Listen:             "0.0.0.0:9091",
				Insecure:           true,
				LicenseKey:         "the license",
				Username:           "admin",
				SecretsKey:         secretsKey,
				NoDriver:           true,
				EnableIntegrations: []string{"ni", "opc"},
				TaskOpTimeout:      new("2m"),
				TaskWorkerCount:    new("8"),
			}))
		})

		It("Should take no certificate of a Core without TLS", func() {
			certify("localhost")
			Expect(collect("insecure: true\n").Certificates()).To(BeEmpty())
		})

		It("Should take the certificate of each listener", func() {
			certify("localhost")
			write("lab.crt", "the certificate")
			write("lab.key", "the key")
			p := collect("listen:\n" +
				"  - address: localhost:9090\n    advertise: true\n" +
				"    cert: {source: auto}\n" +
				"  - address: lab:9091\n    name: lab\n    networks: [10.0.0.0/8]\n" +
				"    cert: {source: file, cert: lab.crt, key: lab.key}\n")
			Expect(p.Listen).To(BeEmpty())
			Expect(p.Listeners).To(HaveExactElements(
				setting.PortableListener{
					Address: "localhost:9090", Advertise: true, Source: "auto",
					Networks: []string{},
				},
				setting.PortableListener{
					Address: "lab:9091", Name: "lab", Source: "file",
					Networks: []string{"10.0.0.0/8"},
					Cert:     []byte("the certificate"), Key: []byte("the key"),
				},
			))
			Expect(p.Certificates()).To(And(
				HaveKeyWithValue("listener-2.crt", []byte("the certificate")),
				HaveKeyWithValue("listener-2.key", []byte("the key")),
			))
		})

		DescribeTable("Should fail for a file that is not there",
			func(lines string) {
				Expect(setting.Collect(settings(lines), resolve)).Error().
					To(MatchError(os.ErrNotExist))
			},
			Entry("the license", "license-file: none.txt\n"),
			Entry("the key of the secrets", "secrets-key-file: none.txt\n"),
			Entry("the certificate of a listener",
				"listen:\n  - address: lab:9091\n"+
					"    cert: {source: file, cert: none.crt, key: none.key}\n"),
		)

		It("Should fail for an address that is not valid", func() {
			Expect(setting.Collect(settings("listen: 'a:b:c'\n"), resolve)).Error().
				To(MatchError(ContainSubstring("invalid --listen")))
		})

		It("Should return the error of a path that nobody can resolve", func() {
			fails := func(string) (string, error) { return "", os.ErrInvalid }
			Expect(setting.Collect(settings("license-file: a.txt\n"), fails)).Error().
				To(MatchError(os.ErrInvalid))
		})
	})

	Describe("Check", func() {
		It("Should accept a Core with its own certificates", func() {
			certify("localhost")
			Expect(collect("").Check()).To(Succeed())
		})

		It("Should accept a Core that makes its certificates", func() {
			certify("localhost")
			Expect(collect("auto-cert: true\n").Check()).To(Succeed())
		})

		DescribeTable("Should refuse what a Core cannot start with",
			func(lines, text string) {
				certify("lab")
				Expect(collect(lines).Check()).
					To(MatchError(ContainSubstring(text)))
			},
			Entry("a certificate for another host", "listen: core:9090\n",
				"serves a certificate that does not cover that host"),
			Entry("no certificate", "listen: lab:9090\ncerts-dir: none\n",
				"open certs/node.crt: file does not exist"),
			Entry("a key that is not valid",
				"insecure: true\nsecrets-key: short\n",
				"the key of the stored secrets is not valid"),
			Entry("an integration that does not exist",
				"insecure: true\nenable-integrations: [none]\n",
				`unknown integration "none"`),
			Entry("a time that is not one", "insecure: true\ntask-op-timeout: soon\n",
				"invalid --task-op-timeout"),
			Entry("too many workers", "insecure: true\ntask-worker-count: 300\n",
				"--task-worker-count 300 is out of range"),
		)
	})

	Describe("Adopt", func() {
		It("Should keep the settings of the Core when nobody knows the older ones",
			func() {
				v := adopt(installed+"password: mine\nsecrets-key: "+secretsKey+
					"\nsecrets-key-file: /core/key\nusername: admin\n", nil)
				Expect(v.GetString("data")).To(Equal("/core/data 2"))
				Expect(v.GetString("certs-dir")).To(Equal("/core/certs"))
				Expect(v.GetString("username")).To(Equal("admin"))
				Expect(MustSucceed(listener.Parse(v)).Loopback()).To(BeTrue())
				for _, key := range []string{
					"password", "secrets-key", "secrets-key-file",
				} {
					Expect(v.InConfig(key)).To(BeFalse(), key)
				}
			},
		)

		It("Should serve each network, as the older Core did", func() {
			certify("localhost")
			v := adopt(installed, collect(""))
			Expect(v.Get("listen")).To(Equal("localhost:9090"))
			listeners := MustSucceed(listener.Parse(v))
			Expect(listeners.Loopback()).To(BeFalse())
			Expect(listeners[0].Networks).To(BeNil())
			Expect(v.GetString("certs-dir")).To(Equal("/core/certs 2"))
		})

		It("Should keep its comments and what the older Core does not name", func() {
			data := string(MustSucceed(setting.Adopt(
				[]byte(installed), "/core/data 2", collect("insecure: true\n"),
				"/core/certs 2",
			)))
			Expect(data).To(And(
				HavePrefix("# Set by the installer\n"),
				ContainSubstring("# Where it listens\nlisten: localhost:9090\n"),
				ContainSubstring("insecure: true # Ask IT first\n"),
				ContainSubstring("task-op-timeout: 1m\n"),
				ContainSubstring("certs-dir: /core/certs\n"),
			))
		})

		It("Should use each setting of the older Core", func() {
			v := adopt(
				installed+"license-file: /core/license\nenable-integrations: [opc]\n"+
					"node-cert: other.crt\n",
				collect("listen: lab:9091\ninsecure: true\nusername: '12'\n"+
					"license-key: the license\nno-driver: true\n"+
					"disable-integrations: [ni]\ntask-op-timeout: 2m\n"+
					"task-poll-interval: 2s\ntask-shutdown-timeout: 3s\n"+
					"task-worker-count: 8\nsecrets-key: "+secretsKey+"\n"),
			)
			Expect(v.GetString("listen")).To(Equal("lab:9091"))
			Expect(v.GetBool("insecure")).To(BeTrue())
			Expect(v.GetBool("auto-cert")).To(BeFalse())
			Expect(v.GetString("username")).To(Equal("12"))
			Expect(v.GetString("license-key")).To(Equal("the license"))
			Expect(v.InConfig("license-file")).To(BeFalse())
			Expect(v.GetBool("no-driver")).To(BeTrue())
			Expect(v.InConfig("enable-integrations")).To(BeFalse())
			Expect(v.GetStringSlice("disable-integrations")).To(Equal([]string{"ni"}))
			Expect(v.GetString("task-op-timeout")).To(Equal("2m"))
			Expect(v.GetString("task-poll-interval")).To(Equal("2s"))
			Expect(v.GetString("task-shutdown-timeout")).To(Equal("3s"))
			Expect(v.GetInt("task-worker-count")).To(Equal(8))
			// The key goes in a file of the data folder, and never in the config file.
			Expect(v.InConfig("secrets-key")).To(BeFalse())
		})

		It("Should use the listeners of the older Core with their files", func() {
			certify("localhost")
			for _, ext := range []string{"crt", "key"} {
				write("lab."+ext, testutil.ReadDir(certs)["node."+ext])
			}
			v := adopt(installed, collect("listen:\n"+
				"  - address: localhost:9090\n    advertise: true\n"+
				"    plain-loopback: true\n    cert: {source: auto}\n"+
				"  - address: lab:9091\n    name: lab\n    networks: [10.0.0.0/8]\n"+
				"    cert: {source: file, cert: lab.crt, key: lab.key}\n"))
			listeners := MustSucceed(listener.Parse(v))
			Expect(listeners).To(HaveLen(2))
			Expect(listeners[0].Advertise).To(BeTrue())
			Expect(listeners[0].PlainLoopback).To(BeTrue())
			Expect(listeners[1].Name).To(Equal("lab"))
			Expect(listeners[1].Networks).To(HaveLen(1))
			Expect(listeners[1].Cert).To(Equal(listener.CertConfig{
				Source: "file",
				Cert:   "/core/certs 2/listener-2.crt",
				Key:    "/core/certs 2/listener-2.key",
			}))
		})

		It("Should refuse settings that a Core cannot start with", func() {
			Expect(setting.Adopt(
				[]byte(installed), "/core/data 2",
				&setting.Portable{Listen: "localhost:9090", Username: "synnax"},
				"/core/certs 2",
			)).Error().To(MatchError(ContainSubstring("node.crt")))
		})

		It("Should fail for an empty config file", func() {
			Expect(setting.Adopt(nil, "/core/data 2", nil, "/core/certs 2")).Error().
				To(MatchError("the file is empty"))
		})
	})

	DescribeTable("IsLoopback should tell whether other computers can connect",
		func(listen string, loopback bool) {
			Expect(setting.IsLoopback([]byte("listen: " + listen + "\n"))).
				To(Equal(loopback))
		},
		Entry("an address alone", "localhost:9090", false),
		Entry("a listener for this computer",
			"[{address: 'localhost:9090', loopback: true}]", true),
		Entry("one of two listeners",
			"[{address: 'localhost:9090', loopback: true}, {address: 'lab:9091'}]",
			false),
	)

	DescribeTable("IsLoopback should fail for data that no Core can read",
		func(data, text string) {
			Expect(setting.IsLoopback([]byte(data))).Error().
				To(MatchError(ContainSubstring(text)))
		},
		Entry("no YAML", "listen: [", "yaml"),
		Entry("no address", "listen: 'a:b:c'", "invalid --listen"),
	)

	Describe("WriteCertificates", func() {
		It("Should write each certificate to the folder", func() {
			certify("localhost")
			to := GinkgoT().TempDir()
			Expect(collect("").WriteCertificates(xfs.Default, to)).To(Succeed())
			Expect(testutil.ReadDir(to)).To(Equal(testutil.ReadDir(certs)))
		})

		It("Should replace no file", func() {
			certify("localhost")
			Expect(collect("").WriteCertificates(xfs.Default, certs)).
				To(MatchError(os.ErrExist))
		})
	})
})
