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
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// matchInvalid matches an error with the mark of validate.ErrValidation.
func matchInvalid() types.GomegaMatcher {
	return MatchError(func(err error) bool {
		return errors.Is(err, validate.ErrValidation)
	}, "is a validation error")
}

var _ = Describe("Parse", func() {
	DescribeTable("Should refuse a change that is not in the list",
		func(name, value, message string) {
			Expect(setting.Parse(name, value)).Error().To(And(
				matchInvalid(),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("another setting", "password", "9091", "the setting is not known"),
		Entry("no setting", "", "9091", "the setting is not known"),
		Entry("no value", "port", "", "from 1 to 65535"),
		Entry("port 0", "port", "0", "from 1 to 65535"),
		Entry("a port that is too large", "port", "65536", "from 1 to 65535"),
		Entry("a negative port", "port", "-1", "from 1 to 65535"),
		Entry("an address", "port", "localhost:9091", "from 1 to 65535"),
	)
})

var _ = Describe("Change", func() {
	var (
		path string
		cfg  setting.Config
		// restarts holds the content of the config file at each restart.
		restarts []string
		// failures holds the error of each restart, in order.
		failures []error
	)
	freePort := func() uint16 {
		GinkgoHelper()
		held := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
		addr, ok := held.Addr().(*net.TCPAddr)
		Expect(ok).To(BeTrue())
		Expect(held.Close()).To(Succeed())
		return uint16(addr.Port)
	}
	read := func() string {
		GinkgoHelper()
		return string(MustSucceed(os.ReadFile(filepath.Clean(path))))
	}
	write := func(content string) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
	}
	set := func(ctx SpecContext, port uint16) error {
		GinkgoHelper()
		change := MustSucceed(setting.Parse("port", strconv.Itoa(int(port))))
		return change.Apply(ctx, cfg)
	}
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "config.yaml")
		restarts, failures = nil, nil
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
		}
	})

	It(
		"Should change only the port, and restart the Core with it",
		func(ctx SpecContext) {
			const config = "# Ask Ana before a change.\ndata: /data\n" +
				"listen: %s:%d # the test cell\ninsecure: true\n"
			write(fmt.Sprintf(config, "test-cell-2", 9090))
			port := freePort()
			Expect(set(ctx, port)).To(Succeed())
			Expect(read()).To(Equal(fmt.Sprintf(config, "test-cell-2", port)))
			Expect(restarts).To(Equal([]string{read()}))
		},
	)

	DescribeTable("Should change the port of each form of an address",
		func(ctx SpecContext, config string) {
			write(fmt.Sprintf(config, 9090))
			port := freePort()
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
			Expect(set(ctx, freePort())).To(MatchError(ContainSubstring(message)))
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
		Entry("a loopback that is no boolean",
			"listen:\n  - address: a:9090\n    loopback: 7\n", "cannot unmarshal"),
		Entry("no content", "", "the file is empty"),
		Entry("a list", "- listen\n", "has no listen address"),
		Entry("text that is not YAML", "listen: [\n", "failed to read "),
	)

	It("Should return an error when there is no file", func(ctx SpecContext) {
		Expect(set(ctx, freePort())).To(MatchError(os.ErrNotExist))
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
			set(ctx, freePort()),
		).To(MatchError(ContainSubstring("the disk is full")))
		Expect(restarts).To(BeEmpty())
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
				port := freePort()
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
				Expect(set(ctx, freePort())).To(MatchError(And(
					HavePrefix(
						"port 9090 is back, but the Core does not start with it: "+
							"port 9090 is in use. ",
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
			Expect(set(ctx, freePort())).To(MatchError(And(
				HavePrefix(
					"failed to put port 9090 back in "+path+": the disk is full. ",
				),
				HaveSuffix(": no license"),
			)))
			Expect(restarts).To(HaveLen(1))
		})
	})
})
