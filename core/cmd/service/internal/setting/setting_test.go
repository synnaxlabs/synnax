// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package setting_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// matchInvalid matches an error with the mark of validate.ErrValidation.
func matchInvalid() types.GomegaMatcher {
	return MatchError(func(err error) bool {
		return errors.Is(err, validate.ErrValidation)
	}, "is a validation error")
}

var _ = Describe("WithData", func() {
	const listen = "listen: localhost:9090\ninsecure: true\n"
	DescribeTable("Should change only the data folder",
		func(before, after string) {
			Expect(string(MustSucceed(setting.WithData([]byte(before), "/new disk")))).
				To(Equal(after))
		},
		Entry("of a config that names one",
			"# Set by hand\ndata: /old # here\n"+listen,
			"# Set by hand\ndata: /new disk # here\n"+listen),
		Entry("of a config that names none", listen, listen+"data: /new disk\n"),
	)

	It("Should quote a disk name that YAML would cut", func() {
		data := MustSucceed(setting.WithData([]byte(listen), "/Volumes/Data #1"))
		Expect(string(data)).To(HaveSuffix("data: '/Volumes/Data #1'\n"))
	})

	It("Should fail on a config that the Core cannot use", func() {
		Expect(setting.WithData(nil, "/new")).Error().
			To(MatchError("the file is empty"))
	})
})

var _ = Describe("Parse", func() {
	DescribeTable("Should refuse what is not in the list",
		func(message string, words ...string) {
			Expect(setting.Parse(words)).Error().To(And(
				matchInvalid(),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("nothing", "no setting is given"),
		Entry("another setting", "the setting is not known", "password", "9091"),
		Entry("no name", "the setting is not known", "", "9091"),
		Entry("a name with no value", "a setting has no value",
			"port", "9091", "driver"),
		Entry("a setting that is there twice", "the setting port is there twice",
			"port", "9091", "driver", "on", "port", "9092"),
		Entry("an empty port", "from 1 to 65535", "port", ""),
		Entry("port 0", "from 1 to 65535", "port", "0"),
		Entry("a port that is too large", "from 1 to 65535", "port", "65536"),
		Entry("a negative port", "from 1 to 65535", "port", "-1"),
		Entry("an address", "from 1 to 65535", "port", "localhost:9091"),
		Entry("a port that browsers block", "web browsers block port 6000,",
			"port", "6000"),
		Entry("encryption that is true", "encryption is on or off",
			"encryption", "true"),
		Entry("empty encryption", "encryption is on or off", "encryption", ""),
		Entry("networks that are on", "networks is none, all, or one network",
			"networks", "on"),
		Entry("an address in place of a network",
			"networks is none, all, or one network", "networks", "192.168.1.20"),
		Entry("two networks", "networks is none, all, or one network",
			"networks", "192.168.1.0/24,10.0.0.0/8"),
		Entry("a negative reserve", "disk-reserve is a number of megabytes",
			"disk-reserve", "-1"),
		Entry("a reserve with a unit", "disk-reserve is a number of megabytes",
			"disk-reserve", "2GB"),
		Entry("a reserve that is too large", "disk-reserve is a number of megabytes",
			"disk-reserve", "4294967296"),
		Entry("compression that is true", "compression is on or off",
			"compression", "true"),
		Entry("a background rate of 0",
			"background-disk-rate is a number of megabytes from 1, or default",
			"background-disk-rate", "0"),
		Entry("a background rate with a unit",
			"background-disk-rate is a number of megabytes",
			"background-disk-rate", "20MB"),
		Entry("a Driver in capital letters", "driver is on or off", "driver", "ON"),
		Entry("a log that is true", "verbose is on or off", "verbose", "true"),
		Entry("updates from the Console that are true",
			"console-updates is on or off", "console-updates", "true"),
	)

	DescribeTable("Should know which changes need a restart",
		func(restarts bool, words ...string) {
			Expect(MustSucceed(setting.Parse(words)).Restarts()).To(Equal(restarts))
		},
		Entry("the port", true, "port", "9091"),
		Entry("encryption", true, "encryption", "on"),
		Entry("the networks", true, "networks", "none"),
		Entry("the reserve", true, "disk-reserve", "2000"),
		Entry("compression", true, "compression", "off"),
		Entry("the background rate", true, "background-disk-rate", "20"),
		Entry("the Driver", true, "driver", "off"),
		Entry("the log", true, "verbose", "on"),
		Entry("updates from the Console", false, "console-updates", "on"),
		Entry("updates from the Console and the port", true,
			"console-updates", "on", "port", "9091"),
	)

	It("Should name each setting with its new value", func() {
		Expect(MustSucceed(setting.Parse([]string{
			"port", "09091", "networks", "192.168.1.20/24", "disk-reserve", "02000",
		})).String()).To(Equal(
			"port 9091, networks 192.168.1.0/24, disk-reserve 2000",
		))
	})
})

var _ = Describe("The contract with the management tool", func() {
	It("Should hold only changes that the Core can parse", func() {
		var contract struct {
			MacOS struct {
				Requests []string `json:"requests"`
			} `json:"macos"`
			Windows struct {
				Commands []string `json:"commands"`
			} `json:"windows"`
		}
		Expect(json.Unmarshal(
			MustSucceed(os.ReadFile("../../../../testdata/manager/requests.json")),
			&contract,
		)).To(Succeed())
		changes := func(lines []string, prefix string) (found []string) {
			for _, line := range lines {
				if words, ok := strings.CutPrefix(line, prefix); ok {
					found = append(found, words)
				}
			}
			return found
		}
		lines := changes(contract.MacOS.Requests, "set ")
		Expect(lines).ToNot(BeEmpty())
		Expect(changes(contract.Windows.Commands, "service set ")).To(Equal(lines))
		for _, line := range lines {
			parsed := MustSucceed(setting.Parse(strings.Fields(line)))
			Expect(strings.ReplaceAll(parsed.String(), ",", "")).To(Equal(line))
		}
	})

	It("Should refuse the same blocked ports, and no other", func() {
		var blocked []int
		Expect(json.Unmarshal(
			MustSucceed(os.ReadFile("../../../../testdata/manager/blocked_ports.json")),
			&blocked,
		)).To(Succeed())
		var refused []int
		for port := 1; port <= math.MaxUint16; port++ {
			words := []string{"port", strconv.Itoa(port)}
			if _, err := setting.Parse(words); err != nil {
				refused = append(refused, port)
			}
		}
		Expect(refused).To(Equal(blocked))
	})
})

var _ = Describe("Read", func() {
	read := func(config string) (installation.Settings, error) {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(path, []byte(config), 0o600)).To(Succeed())
		return setting.Read(path)
	}

	DescribeTable("Should return the settings in the file",
		func(config string, want installation.Settings) {
			Expect(read(config)).To(Equal(want))
		},
		Entry("only an address", "listen: localhost:9090\n", installation.Settings{
			Listener: &installation.ListenerSettings{
				Port: 9090, Networks: "all", Encrypted: true,
			},
			Driver: true,
		}),
		Entry("switches as text",
			"listen: localhost:9090\ninsecure: \"true\"\nno-driver: \"true\"\n"+
				"verbose: \"true\"\n",
			installation.Settings{
				Listener: &installation.ListenerSettings{Port: 9090, Networks: "all"},
				Verbose:  true,
			}),
		Entry("each setting",
			"listen:\n  - address: localhost:9091\n    loopback: true\n"+
				"insecure: true\nno-driver: true\nverbose: true\ndisk-reserve: 2000\n",
			installation.Settings{
				Listener: &installation.ListenerSettings{
					Port: 9091, Networks: "none",
				},
				DiskReserve: new(2 * telem.Gigabyte),
				Verbose:     true,
			}),
		Entry("a reserve in quotes",
			"listen: localhost:9090\ndisk-reserve: \"2000\"\n",
			installation.Settings{
				Listener: &installation.ListenerSettings{
					Port: 9090, Networks: "all", Encrypted: true,
				},
				DiskReserve: new(2 * telem.Gigabyte),
				Driver:      true,
			}),
		Entry("one network",
			"listen:\n  - address: localhost:9090\n    networks: [192.168.1.20/24]\n",
			installation.Settings{
				Listener: &installation.ListenerSettings{
					Port: 9090, Networks: "192.168.1.0/24", Encrypted: true,
				},
				Driver: true,
			}),
		Entry("several networks",
			"listen:\n  - address: localhost:9090\n"+
				"    networks: [192.168.1.0/24, 10.0.0.0/8]\n",
			installation.Settings{Driver: true}),
		Entry("several listeners",
			"listen:\n  - address: a:9090\n  - address: b:9091\nverbose: true\n",
			installation.Settings{Driver: true, Verbose: true}),
	)

	DescribeTable("Should return an error for a file that the Core cannot use",
		func(config, message string) {
			Expect(read(config)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("text that is not YAML", "listen: [\n", "did not find expected node"),
		Entry("no content", "", "the file is empty"),
		Entry("no listen address", "verbose: true\n", "has no listen address"),
		Entry("a network that is none",
			"listen:\n  - address: localhost:9090\n    networks: [home]\n",
			"\"home\" is not a network"),
		Entry("networks that are no list",
			"listen:\n  - address: localhost:9090\n    networks: 7\n",
			"cannot unmarshal"),
		Entry("a Driver that is no boolean",
			"listen: localhost:9090\nno-driver: yes\n", `"yes" is not true or false`),
		Entry("a log that is no boolean",
			"listen: localhost:9090\nverbose: yes\n", `"yes" is not true or false`),
		Entry("an insecure that is no boolean",
			"listen: localhost:9090\ninsecure: yes\n", `"yes" is not true or false`),
		Entry("a reserve that is no number",
			"listen: localhost:9090\ndisk-reserve: much\n",
			"disk-reserve is not a number"),
	)

	It("Should return an error when there is no file", func() {
		Expect(setting.Read(filepath.Join(GinkgoT().TempDir(), "config.yaml"))).
			Error().To(MatchError(os.ErrNotExist))
	})
})

var _ = Describe("Encrypt", func() {
	It("Should serve TLS, and only to programs on this computer", func() {
		Expect(setting.Encrypt([]byte(
			"auto-cert: false\ninsecure: false\nlisten: localhost:9090\n",
		))).To(MatchYAML(
			"auto-cert: false\ninsecure: false\nlisten:\n" +
				"  - address: localhost:9090\n    cert:\n      source: auto\n" +
				"    plain-loopback: true\n    loopback: true\n",
		))
	})

	DescribeTable("Should refuse what does not fit",
		func(config, message string) {
			Expect(setting.Encrypt([]byte(config))).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry("another host", "listen: core.example.com:9090\n",
			"a loopback listener must use the host localhost or 127.0.0.1"),
		Entry("a certificate of a person",
			"listen: localhost:9090\nnode-cert: mine.crt\n",
			"[--node-cert] cannot be combined with a listen list"),
		Entry("no address", "data: /data\n", "has no listen address"),
		Entry("no content", "", "the file is empty"),
	)
})

var _ = Describe("Changes", func() {
	var (
		path string
		cfg  setting.Config
		// restarts holds the content of the config file at each restart.
		restarts []string
		// failures holds the error of each restart, in order.
		failures []error
		// follows holds the content of the config file at each call of Follow.
		follows []string
	)
	read := func() string {
		GinkgoHelper()
		return string(MustSucceed(os.ReadFile(filepath.Clean(path))))
	}
	write := func(content string) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
	}
	apply := func(ctx SpecContext, words ...string) error {
		GinkgoHelper()
		return MustSucceed(setting.Parse(words)).Apply(ctx, cfg)
	}
	set := func(ctx SpecContext, port uint16) error {
		GinkgoHelper()
		return apply(ctx, "port", strconv.Itoa(int(port)))
	}
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "config.yaml")
		restarts, failures, follows = nil, nil, nil
		cfg = setting.Config{
			Path: path,
			Save: func(data []byte) error { return os.WriteFile(path, data, 0o600) },
			Restart: func() error {
				restarts = append(restarts, read())
				if len(failures) < len(restarts) {
					return nil
				}
				return failures[len(restarts)-1]
			},
			Follow: func() error { follows = append(follows, read()); return nil },
		}
	})

	It(
		"Should change only the port, and restart the Core with it",
		func(ctx SpecContext) {
			const config = "# Ask Ana before a change.\ndata: /data\n" +
				"listen: %s:%d # the test cell\ninsecure: true\n"
			write(fmt.Sprintf(config, "test-cell-2", 9090))
			port := FreePort()
			Expect(set(ctx, port)).To(Succeed())
			Expect(read()).To(Equal(fmt.Sprintf(config, "test-cell-2", port)))
			Expect(restarts).To(Equal([]string{read()}))
		},
	)

	DescribeTable("Should change the port of each form of an address",
		func(ctx SpecContext, config string) {
			write(fmt.Sprintf(config, 9090))
			port := FreePort()
			Expect(set(ctx, port)).To(Succeed())
			Expect(read()).To(MatchYAML(fmt.Sprintf(config, port)))
		},
		Entry("a host", "listen: localhost:%d\n"),
		Entry("an IPv6 host", "listen: \"[::1]:%d\"\n"),
		Entry("a key in capital letters", "Listen: localhost:%d\n"),
		Entry("a file with a byte order mark", "\ufefflisten: localhost:%d\n"),
		Entry("a list with one listener",
			"listen:\n  - address: localhost:%d\n    loopback: true\n    cert:\n"+
				"      source: file\n"),
	)

	DescribeTable("Should change nothing in a file with no single port",
		func(ctx SpecContext, config, message string) {
			write(config)
			Expect(set(ctx, FreePort())).To(MatchError(ContainSubstring(message)))
			Expect(read()).To(Equal(config))
			Expect(restarts).To(BeEmpty())
		},
		Entry("two listeners",
			"listen:\n  - address: a:9090\n  - address: b:9091\n",
			"the file has 2 listeners"),
		Entry("no listen address", "data: /data\n", "has no listen address"),
		Entry("a listener with no address",
			"listen:\n  - name: a\n", "has no listen address"),
		Entry("no port", "listen: localhost\n", "has no port"),
		Entry("a port that is no number", "listen: localhost:a\n", "invalid port"),
		Entry(
			"a loopback that is no boolean",
			"listen:\n  - address: a:9090\n    loopback: yes\n",
			`"yes" is not true or false`,
		),
		Entry("no content", "", "the file is empty"),
		Entry("a list", "- listen\n", "has no listen address"),
		Entry("text that is not YAML", "listen: [\n", "failed to read "),
	)

	It("Should return an error when there is no file", func(ctx SpecContext) {
		Expect(set(ctx, FreePort())).To(MatchError(os.ErrNotExist))
		Expect(restarts).To(BeEmpty())
	})

	It("Should refuse the port that the Core has", func(ctx SpecContext) {
		write("listen: localhost:9090\n")
		Expect(set(ctx, 9090)).To(And(
			matchInvalid(),
			MatchError(ContainSubstring("has port 9090 already")),
		))
		Expect(restarts).To(BeEmpty())
	})

	It("Should refuse a port in use before it saves", func(ctx SpecContext) {
		const config = "listen: localhost:9090\n"
		write(config)
		held := DeferClose(MustSucceed(net.ListenTCP("tcp", nil)))
		addr, ok := held.Addr().(*net.TCPAddr)
		Expect(ok).To(BeTrue())
		cfg.Save = func([]byte) error {
			Fail("the port must be free before the save")
			return nil
		}
		inUse := MustBeOK(
			errors.AsType[*server.PortInUseError](set(ctx, uint16(addr.Port))),
		)
		Expect(inUse.Port).To(BeEquivalentTo(addr.Port))
		Expect(inUse.Program).ToNot(BeEmpty())
		Expect(read()).To(Equal(config))
		Expect(restarts).To(BeEmpty())
	})

	It("Should not restart the Core when the save fails", func(ctx SpecContext) {
		write("listen: localhost:9090\n")
		cfg.Save = func([]byte) error { return errors.New("the disk is full") }
		Expect(
			set(ctx, FreePort()),
		).To(MatchError(ContainSubstring("the disk is full")))
		Expect(restarts).To(BeEmpty())
	})

	Describe("Updates from the Console", func() {
		const config = "# Ask Ana before a change.\nlisten: localhost:9090\n"

		DescribeTable("Should change only the setting, with no restart",
			func(ctx SpecContext, value, before, after string) {
				write(config + before)
				Expect(apply(ctx, "console-updates", value)).To(Succeed())
				Expect(read()).To(Equal(config + after))
				Expect(restarts).To(BeEmpty())
				Expect(follows).To(Equal([]string{read()}))
			},
			Entry("on in a file with no such key",
				"on", "", "console-updates: true\n"),
			Entry("on after off", "on",
				"console-updates: false # no\n", "console-updates: true # no\n"),
			Entry("off", "off", "console-updates: true\n", "console-updates: false\n"),
			Entry("off with a key in capital letters", "off",
				"Console-Updates: True\n", "Console-Updates: false\n"),
			Entry("on in place of a value that is not a boolean", "on",
				"console-updates: \"true\"\n", "console-updates: true\n"),
			Entry("on in place of a word", "on",
				"console-updates: yes\n", "console-updates: true\n"),
		)

		DescribeTable("Should refuse the value that the Core has",
			func(ctx SpecContext, value, before string) {
				write(config + before)
				Expect(apply(ctx, "console-updates", value)).To(And(
					matchInvalid(),
					MatchError("the Core has console-updates "+value+" already"),
				))
				Expect(read()).To(Equal(config + before))
				Expect(follows).To(BeEmpty())
			},
			Entry("on", "on", "console-updates: true\n"),
			Entry("off", "off", "console-updates: false\n"),
			Entry("off with no key", "off", ""),
			Entry("off with a value that the Core counts as off", "off",
				"console-updates: yes\n"),
		)

		It("Should change a file with two listeners", func(ctx SpecContext) {
			write("listen:\n    - address: a:9090\n    - address: b:9091\n")
			Expect(apply(ctx, "console-updates", "on")).To(Succeed())
			Expect(read()).To(HaveSuffix("- address: b:9091\nconsole-updates: true\n"))
		})

		It("Should return why the save failed", func(ctx SpecContext) {
			write(config)
			cfg.Save = func([]byte) error { return errors.New("the disk is full") }
			Expect(apply(ctx, "console-updates", "on")).To(MatchError(
				"failed to save console-updates on: the disk is full",
			))
			Expect(follows).To(BeEmpty())
		})
	})

	Describe("The Driver, the log, and the reserve", func() {
		const config = "# Ask Ana before a change.\nlisten: localhost:9090\n"

		DescribeTable("Should change only the setting, and restart the Core",
			func(ctx SpecContext, name, value, before, after string) {
				write(config + before)
				Expect(apply(ctx, name, value)).To(Succeed())
				Expect(read()).To(Equal(config + after))
				Expect(restarts).To(Equal([]string{read()}))
			},
			Entry("no Driver", "driver", "off", "", "no-driver: true\n"),
			Entry("the Driver", "driver", "on",
				"no-driver: true # The rig has its own.\n",
				"no-driver: false # The rig has its own.\n"),
			Entry("a detailed log", "verbose", "on",
				"verbose: false\n", "verbose: true\n"),
			Entry("a short log", "verbose", "off",
				"Verbose: true\n", "Verbose: false\n"),
			Entry("a reserve", "disk-reserve", "2000", "", "disk-reserve: 2000\n"),
			Entry("no reserve", "disk-reserve", "0",
				"disk-reserve: \"500\"\n", "disk-reserve: 0\n"),
			Entry("the reserve that the Core picks", "disk-reserve", "default",
				"disk-reserve: 500\n", ""),
			Entry("no compression", "compression", "off", "", "no-compression: true\n"),
			Entry("compression", "compression", "on",
				"no-compression: true\n", "no-compression: false\n"),
			Entry("a background rate", "background-disk-rate", "20",
				"background-disk-rate: 64\n", "background-disk-rate: 20\n"),
			Entry("the background rate that the Core picks", "background-disk-rate",
				"default", "background-disk-rate: 20\n", ""),
		)

		It("Should say when only the last state has the old value", func(
			ctx SpecContext,
		) {
			write(config)
			cfg.Follow = func() error { return errors.New("the disk is full") }
			Expect(apply(ctx, "console-updates", "on")).To(MatchError(
				"saved console-updates on, but the last state of the Core has the old " +
					"value: the disk is full",
			))
			Expect(read()).To(ContainSubstring("console-updates: true"))
			Expect(restarts).To(BeEmpty())
		})

		DescribeTable("Should refuse the value that the setting has",
			func(ctx SpecContext, name, value, before string) {
				write(config + before)
				Expect(apply(ctx, name, value)).To(And(
					matchInvalid(),
					MatchError("the Core has "+name+" "+value+" already"),
				))
				Expect(restarts).To(BeEmpty())
			},
			Entry("the Driver", "driver", "on", ""),
			Entry("a short log", "verbose", "off", ""),
			Entry("a reserve", "disk-reserve", "500", "disk-reserve: 500\n"),
			Entry("the reserve that the Core picks", "disk-reserve", "default", ""),
			Entry("compression", "compression", "on", ""),
			Entry("the background rate that the Core picks",
				"background-disk-rate", "default", ""),
		)

		It("Should name the reserve that the Core picks after a failed start", func(
			ctx SpecContext,
		) {
			write(config)
			failures = []error{errors.New("no license")}
			Expect(apply(ctx, "disk-reserve", "2000")).To(MatchError(
				"the Core has disk-reserve default again: the restart with " +
					"disk-reserve 2000 failed: no license",
			))
		})
	})

	Describe("A start that fails with the new port", func() {
		const config = "listen:   localhost:9090   # keep\n"
		BeforeEach(func() {
			write(config)
			failures = []error{errors.New("no license")}
		})

		It(
			"Should put the old file back and restart the Core with it",
			func(ctx SpecContext) {
				port := FreePort()
				Expect(set(ctx, port)).To(MatchError(fmt.Sprintf(
					"the Core has port 9090 again: the restart with port %d failed: "+
						"no license",
					port,
				)))
				Expect(read()).To(Equal(config))
				Expect(restarts).To(HaveExactElements(
					ContainSubstring("localhost:%d", port),
					config,
				))
			},
		)

		It(
			"Should say when the Core does not start with the old port either",
			func(ctx SpecContext) {
				failures = append(failures, errors.New("port 9090 is in use"))
				Expect(set(ctx, FreePort())).To(MatchError(And(
					HavePrefix(
						"the config file has port 9090 again, but the Core does not "+
							"start with it: port 9090 is in use. ",
					),
					HaveSuffix(": no license"),
				)))
				Expect(read()).To(Equal(config))
			},
		)

		It("Should say when it cannot put the old file back", func(ctx SpecContext) {
			save := cfg.Save
			cfg.Save = func(data []byte) error {
				if len(restarts) > 0 {
					return errors.New("the disk is full")
				}
				return save(data)
			}
			Expect(set(ctx, FreePort())).To(MatchError(And(
				HavePrefix(
					"failed to put port 9090 back in "+path+": the disk is full. ",
				),
				HaveSuffix(": no license"),
			)))
			Expect(restarts).To(HaveLen(1))
		})
	})

	Describe("Encryption and networks", func() {
		// firewall holds whether the firewall is open, after each change of it.
		var (
			firewall []bool
			certs    string
		)
		BeforeEach(func() {
			firewall, certs = nil, GinkgoT().TempDir()
			cfg.OpenFirewall = func(
				_ context.Context,
				open bool,
			) (func() error, error) {
				firewall = append(firewall, open)
				return func() error {
					firewall = append(firewall, !open)
					return nil
				}, nil
			}
		})
		// installed returns a config file as the installer of Core 0.62 writes it.
		installed := func() string {
			return "auto-cert: false\nca-cert: ca.crt\nca-key: ca.key\ncerts-dir: '" +
				certs + "'\ninsecure: true # The station has no TLS.\n" +
				"key-size: 2048\nlisten: localhost:9090 # All computers\n" +
				"node-cert: node.crt\nnode-key: node.key\n"
		}
		// list returns the listen list that the settings write.
		list := func(more string) string {
			return "listen:\n    - address: localhost:9090 # All computers\n" +
				"      cert:\n        source: auto\n" + more
		}
		const plain = "      plain-loopback: true\n"

		It("Should turn on encryption, and change nothing else", func(
			ctx SpecContext,
		) {
			write(installed())
			Expect(apply(ctx, "encryption", "on")).To(Succeed())
			want := strings.Replace(installed(), "insecure: true", "insecure: false", 1)
			Expect(read()).To(Equal(strings.Replace(
				want, "listen: localhost:9090 # All computers\n", list(plain), 1,
			)))
			Expect(restarts).To(Equal([]string{read()}))
			Expect(firewall).To(BeEmpty())
		})

		It("Should turn off encryption and turn it on again", func(ctx SpecContext) {
			write(installed())
			Expect(apply(ctx, "encryption", "on")).To(Succeed())
			encrypted := read()
			Expect(apply(ctx, "encryption", "off")).To(Succeed())
			Expect(read()).To(Equal(strings.Replace(
				encrypted, "insecure: false", "insecure: true", 1,
			)))
			Expect(apply(ctx, "encryption", "on")).To(Succeed())
			Expect(read()).To(Equal(encrypted))
		})

		It("Should keep the certificate that a listener has", func(ctx SpecContext) {
			write("certs-dir: '" + certs + "'\ninsecure: true\nlisten:\n" +
				"    - address: core.example.com:9090\n      cert:\n" +
				"        source: tailscale\n      plain-loopback: false\n")
			Expect(apply(ctx, "encryption", "on")).To(Succeed())
			Expect(read()).To(MatchYAML("certs-dir: '" + certs +
				"'\ninsecure: false\nlisten:\n" +
				"    - address: core.example.com:9090\n      cert:\n" +
				"        source: tailscale\n      plain-loopback: false\n"))
		})

		It("Should leave what Core 0.62 needs to start after an undo", func(
			ctx SpecContext,
		) {
			write(installed())
			Expect(apply(ctx, "encryption", "on")).To(Succeed())
			v := viper.New()
			v.SetConfigFile(path)
			Expect(v.ReadInConfig()).To(Succeed())
			// Core 0.62 loads the node certificate with each source. With the source
			// file,
			// it also refuses one that the CA did not sign or that has another host.
			loader := MustSucceed(cert.NewLoader(
				cmdcert.BuildLoaderConfig(v, alamos.Instrumentation{}),
			))
			node, _ := MustSucceed2(loader.LoadNodePair())
			ca, _ := MustSucceed2(loader.LoadCAPair())
			// The file holds the CA too. Core 0.62 sends it only with the source file:
			// its source auto sends no CA, and names only the host of the listener.
			Expect(MustSucceed(loader.LoadNodeTLS()).Certificate).
				To(Equal([][]byte{node.Raw, ca.Raw}))
			Expect(node.CheckSignatureFrom(ca)).To(Succeed())
			Expect(node.VerifyHostname("localhost")).To(Succeed())
			// It does not know plain-loopback, and reads the rest as this Core does.
			listeners := MustSucceed(listener.Parse(v))
			Expect(listeners).To(HaveLen(1))
			listeners[0].PlainLoopback = false
			Expect(listeners).To(Equal(listener.Configs{{
				Address: MustSucceed(xnet.Parse("localhost:9090")),
				Cert:    listener.CertConfig{Source: "auto"},
			}}))
		})

		// foreign writes a node pair that another CA signed.
		foreign := func() { testutil.WriteForeignNodePair(certs) }
		// otherHost writes a CA pair, and a node pair that has no localhost.
		otherHost := func() {
			GinkgoHelper()
			Expect(MustSucceed(cert.NewFactory(cert.FactoryConfig{
				CertsDir: certs,
				Hosts:    []string{"core.example.com"},
				KeySize:  testutil.SmallKeySize,
			})).CreateAll()).To(Succeed())
		}
		DescribeTable("Should keep each certificate and key of the operator",
			func(ctx SpecContext, prepare func(), starts bool) {
				prepare()
				before := testutil.ReadDir(certs)
				write(installed())
				if starts {
					Expect(apply(ctx, "encryption", "on")).To(Succeed())
				} else {
					failures = []error{errors.New("the port is taken")}
					Expect(apply(ctx, "encryption", "on")).To(MatchError(
						ContainSubstring("the Core has encryption off again"),
					))
				}
				after := testutil.ReadDir(certs)
				for name, content := range before {
					Expect(after).To(HaveKeyWithValue(name, content))
				}
				Expect(after).To(HaveLen(4))
			},
			Entry("from another CA", foreign, true),
			Entry("from another CA, when the Core does not start", foreign, false),
			Entry("for another host", otherHost, true),
			Entry("for another host, when the Core does not start", otherHost, false),
		)

		DescribeTable("Should change nothing when a pair has only one file",
			func(ctx SpecContext, gone, left string) {
				otherHost()
				Expect(os.Remove(filepath.Join(certs, gone))).To(Succeed())
				before := testutil.ReadDir(certs)
				write(installed())
				Expect(apply(ctx, "encryption", "on")).
					To(MatchError(ContainSubstring("has " + left + " but not " + gone)))
				Expect(testutil.ReadDir(certs)).To(Equal(before))
				Expect(read()).To(Equal(installed()))
				Expect(restarts).To(BeEmpty())
			},
			Entry("the CA certificate", "ca.key", "ca.crt"),
			Entry("the CA key", "ca.crt", "ca.key"),
			Entry("the node certificate", "node.key", "node.crt"),
			Entry("the node key", "node.crt", "node.key"),
		)

		It("Should make nothing for a Core that serves the pair of the operator", func(
			ctx SpecContext,
		) {
			otherHost()
			// The key of a company CA is not on the computer.
			Expect(os.Remove(filepath.Join(certs, "ca.key"))).To(Succeed())
			before := testutil.ReadDir(certs)
			write("certs-dir: '" + certs + "'\ninsecure: true\nlisten:\n" +
				"  - address: core.example.com:9090\n    cert: {source: file}\n")
			Expect(apply(ctx, "encryption", "on")).To(Succeed())
			Expect(testutil.ReadDir(certs)).To(Equal(before))
		})

		DescribeTable("Should let in only programs on this computer",
			func(ctx SpecContext, before, after string) {
				write(before)
				Expect(apply(ctx, "networks", "none")).To(Succeed())
				Expect(read()).To(MatchYAML(after))
				Expect(firewall).To(Equal([]bool{false}))
				Expect(restarts).To(HaveLen(1))
			},
			Entry("without TLS",
				"insecure: true\nlisten: localhost:9090\n",
				"insecure: true\nlisten:\n  - address: localhost:9090\n"+
					"    cert: {source: auto}\n    loopback: true\n"),
			Entry("with the certificate that the Core makes",
				"auto-cert: true\nlisten: localhost:9090\n",
				"auto-cert: false\nlisten:\n  - address: localhost:9090\n"+
					"    cert: {source: auto}\n    loopback: true\n"),
			Entry("with a certificate from a person",
				"listen: 127.0.0.1:9090\n",
				"listen:\n  - address: 127.0.0.1:9090\n"+
					"    cert: {source: file}\n    loopback: true\n"),
			Entry("with a listener in a list",
				"listen:\n  - address: localhost:9090\n    loopback: false\n"+
					"    cert: {source: file}\n",
				"listen:\n  - address: localhost:9090\n    loopback: true\n"+
					"    cert: {source: file}\n"),
		)

		It("Should let in other computers", func(ctx SpecContext) {
			write(list(plain + "      loopback: true\n"))
			Expect(apply(ctx, "networks", "all")).To(Succeed())
			Expect(read()).To(Equal(list(plain)))
			Expect(firewall).To(Equal([]bool{true}))
			Expect(restarts).To(HaveLen(1))
		})

		It("Should open only the firewall for a Core that lets them in", func(
			ctx SpecContext,
		) {
			write(installed())
			Expect(apply(ctx, "networks", "all")).To(Succeed())
			Expect(read()).To(Equal(installed()))
			Expect(firewall).To(Equal([]bool{true}))
			Expect(restarts).To(BeEmpty())
		})

		DescribeTable("Should let in only the clients on one network",
			func(ctx SpecContext, before, after string) {
				write(before)
				Expect(apply(ctx, "networks", "192.168.1.20/24")).To(Succeed())
				Expect(read()).To(MatchYAML(after))
				Expect(firewall).To(Equal([]bool{true}))
				Expect(restarts).To(HaveLen(1))
				Expect(apply(ctx, "networks", "none")).To(Succeed())
				Expect(read()).ToNot(ContainSubstring("networks"))
				Expect(read()).To(ContainSubstring("loopback: true"))
			},
			Entry("after all networks",
				"insecure: true\nlisten: localhost:9090\n",
				"insecure: true\nlisten:\n  - address: localhost:9090\n"+
					"    cert: {source: auto}\n    networks: [192.168.1.0/24]\n"),
			Entry("after no networks",
				"listen:\n  - address: localhost:9090\n    loopback: true\n",
				"listen:\n  - address: localhost:9090\n"+
					"    networks: [192.168.1.0/24]\n"),
			Entry("after another network",
				"listen:\n  - address: localhost:9090\n    networks: [10.0.0.0/8]\n",
				"listen:\n  - address: localhost:9090\n"+
					"    networks: [192.168.1.0/24]\n"),
		)

		It("Should let in the clients on each network again", func(ctx SpecContext) {
			write(list("      networks:\n        - 192.168.1.0/24\n"))
			Expect(apply(ctx, "networks", "all")).To(Succeed())
			Expect(read()).To(Equal(list("")))
			Expect(firewall).To(Equal([]bool{true}))
		})

		It("Should give the Core a file that it can read", func(ctx SpecContext) {
			write(installed())
			Expect(apply(ctx, "networks", "192.168.1.0/24", "encryption", "on")).
				To(Succeed())
			v := viper.New()
			v.SetConfigFile(path)
			Expect(v.ReadInConfig()).To(Succeed())
			Expect(MustSucceed(listener.Parse(v))).To(Equal(listener.Configs{{
				Address:       MustSucceed(xnet.Parse("localhost:9090")),
				Cert:          listener.CertConfig{Source: "auto"},
				PlainLoopback: true,
				Networks: []netip.Prefix{
					MustSucceed(listener.ParseNetwork("192.168.1.0/24")),
				},
			}}))
		})

		It("Should save several changes at once, with one restart", func(
			ctx SpecContext,
		) {
			write(installed())
			port := strconv.Itoa(int(FreePort()))
			Expect(apply(ctx,
				"port", port, "encryption", "on", "networks", "none",
				"driver", "off", "verbose", "on", "disk-reserve", "2000",
				"console-updates", "on",
			)).To(Succeed())
			Expect(restarts).To(Equal([]string{read()}))
			Expect(follows).To(BeEmpty())
			Expect(firewall).To(Equal([]bool{false}))
			Expect(setting.Read(path)).To(Equal(installation.Settings{
				Listener: &installation.ListenerSettings{
					Port:      uint16(MustSucceed(strconv.ParseUint(port, 10, 16))),
					Networks:  "none",
					Encrypted: true,
				},
				DiskReserve: new(2 * telem.Gigabyte),
				Verbose:     true,
			}))
			Expect(installation.ConsoleUpdates(path)).To(BeTrue())
		})

		It("Should leave out the settings that have their value", func(
			ctx SpecContext,
		) {
			write(installed())
			failures = []error{errors.New("no license")}
			Expect(apply(ctx, "port", "9090", "driver", "off", "networks", "all")).
				To(MatchError(
					"the Core has driver on again: the restart with driver off " +
						"failed: no license",
				))
			Expect(read()).To(Equal(installed()))
			Expect(apply(ctx, "port", "9090", "console-updates", "on")).To(Succeed())
			Expect(restarts).To(HaveLen(2))
			Expect(follows).To(HaveLen(1))
		})

		It("Should save nothing when one of the changes fails", func(
			ctx SpecContext,
		) {
			config := installed() + "verbose: yes\n"
			write(config)
			Expect(apply(ctx, "encryption", "on", "verbose", "on")).
				To(MatchError(ContainSubstring("the setting verbose: ")))
			Expect(read()).To(Equal(config))
			Expect(restarts).To(BeEmpty())
		})

		DescribeTable("Should refuse the value that the setting has",
			func(ctx SpecContext, config, name, value string) {
				cfg.OpenFirewall = nil
				write(config)
				Expect(apply(ctx, name, value)).To(And(
					matchInvalid(),
					MatchError(
						ContainSubstring("the Core has "+name+" "+value+" already"),
					),
				))
				Expect(read()).To(Equal(config))
				Expect(restarts).To(BeEmpty())
			},
			Entry("encryption on", "listen: localhost:9090\n", "encryption", "on"),
			Entry("encryption off",
				"insecure: true\nlisten: localhost:9090\n", "encryption", "off"),
			Entry("all networks",
				"listen: localhost:9090\n", "networks", "all"),
			Entry("no networks",
				"listen:\n  - address: localhost:9090\n    loopback: true\n",
				"networks", "none"),
		)

		DescribeTable("Should change nothing in a file that it cannot change",
			func(ctx SpecContext, name, value, config, message string) {
				write(config)
				cfg.Save = func([]byte) error {
					Fail("the setting must refuse the file before the save")
					return nil
				}
				Expect(apply(ctx, name, value)).To(MatchError(And(
					ContainSubstring(message),
					ContainSubstring(path),
				)))
				Expect(read()).To(Equal(config))
				Expect(firewall).To(BeEmpty())
				Expect(restarts).To(BeEmpty())
			},
			Entry("encryption on with two listeners", "encryption", "on",
				"insecure: true\nlisten:\n  - address: a:9090\n  - address: b:9091\n",
				"the file has 2 listeners"),
			Entry("encryption off with two listeners", "encryption", "off",
				"listen:\n  - address: a:9090\n  - address: b:9091\n",
				"the file has 2 listeners"),
			Entry("the networks with two listeners", "networks", "none",
				"listen:\n  - address: a:9090\n  - address: b:9091\n",
				"the file has 2 listeners"),
			Entry("encryption on with a certificate of a person", "encryption", "on",
				"insecure: true\nlisten: localhost:9090\nnode-cert: mine.crt\n",
				"[--node-cert] cannot be combined with a listen list"),
			Entry("encryption on with a key of a person", "encryption", "on",
				"insecure: true\nlisten: localhost:9090\nnode-key: mine.key\n",
				"[--node-key] cannot be combined with a listen list"),
			Entry("no networks with a host name", "networks", "none",
				"insecure: true\nlisten: core.example.com:9090\n",
				"must use the host localhost or 127.0.0.1, not \"core.example.com\""),
			Entry(
				"an insecure that is no boolean",
				"encryption",
				"on",
				"insecure: yes\nlisten: localhost:9090\n",
				`"yes" is not true or false`,
			),
		)

		It("Should refuse a file with several networks", func(ctx SpecContext) {
			config := list("      networks: [192.168.1.0/24, 10.0.0.0/8]\n")
			write(config)
			Expect(apply(ctx, "networks", "all")).
				To(MatchError(ContainSubstring("the file has 2 networks")))
			Expect(read()).To(Equal(config))
		})

		It("Should change nothing when it cannot make the certificates", func(
			ctx SpecContext,
		) {
			// A file is in the place of the folder.
			certs = filepath.Join(certs, "certs")
			Expect(os.WriteFile(certs, nil, 0o600)).To(Succeed())
			write(installed())
			Expect(apply(ctx, "encryption", "on")).
				To(MatchError(ContainSubstring("failed to make the certificates")))
			Expect(read()).To(Equal(installed()))
			Expect(restarts).To(BeEmpty())
		})

		It("Should change nothing when it cannot change the firewall", func(
			ctx SpecContext,
		) {
			cfg.OpenFirewall = func(context.Context, bool) (func() error, error) {
				return nil, errors.New("a policy owns the firewall")
			}
			config := list(plain + "      loopback: true\n")
			write(config)
			Expect(apply(ctx, "networks", "all")).To(MatchError(
				"failed to change the firewall: a policy owns the firewall",
			))
			Expect(read()).To(Equal(config))
			Expect(restarts).To(BeEmpty())
		})

		It("Should put the firewall back when the save fails", func(ctx SpecContext) {
			write(list(plain + "      loopback: true\n"))
			cfg.Save = func([]byte) error { return errors.New("the disk is full") }
			Expect(apply(ctx, "networks", "all")).
				To(MatchError(ContainSubstring("the disk is full")))
			Expect(firewall).To(Equal([]bool{true, false}))
		})

		It("Should put all back when the Core does not start", func(ctx SpecContext) {
			config := list(plain + "      loopback: true\n")
			write(config)
			failures = []error{
				errors.New("a Desktop license works on this computer only"),
			}
			Expect(apply(ctx, "networks", "all")).To(MatchError(
				"the Core has networks none again: the restart with networks all " +
					"failed: a Desktop license works on this computer only",
			))
			Expect(read()).To(Equal(config))
			Expect(firewall).To(Equal([]bool{true, false}))
			Expect(restarts).To(HaveLen(2))
		})
	})
})
