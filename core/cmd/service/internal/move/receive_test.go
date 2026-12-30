// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package move_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/move"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/setup"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var errTest = errors.New("the test failed the call")

var _ = Describe("Receive", func() {
	secretsKey := base64.StdEncoding.EncodeToString(
		[]byte("0123456789abcdef0123456789abcdef"),
	)
	var (
		c   *core
		cfg move.ReceiveConfig
		// older is the folder of the older Core, and settings are what comes with it.
		older    string
		settings *setting.Portable
		// opened are the calls that open or close the firewall.
		opened []string
		// to and certs are the new folders.
		to, certs string
	)
	BeforeEach(func() {
		c = newCore()
		to = filepath.Join(filepath.Dir(c.from), "data 2")
		certs = filepath.Join(filepath.Dir(c.ConfigPath), "certs 2")
		older = GinkgoT().TempDir()
		for _, store := range []string{"cesium", "kv"} {
			Expect(os.Mkdir(filepath.Join(older, store), 0o700)).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(older, store, "1.domain"), []byte("older "+store), 0o600,
			)).To(Succeed())
		}
		settings = &setting.Portable{
			Listen: "localhost:9095", Username: "admin", Insecure: true,
		}
		opened = nil
		cfg = move.ReceiveConfig{
			Config: c.Config,
			From:   c.from,
			OpenFirewall: func(_ context.Context, open bool) (func() error, error) {
				opened = append(
					opened,
					map[bool]string{true: "open", false: "close"}[open],
				)
				return func() error {
					opened = append(opened, "undo")
					return nil
				}, nil
			},
		}
	})
	// send returns the whole stream with the data of the older Core.
	send := func(ctx context.Context) []byte {
		GinkgoHelper()
		source := MustSucceed(storage.OpenSource(older))
		var note []byte
		if settings != nil {
			note = MustSucceed(json.Marshal(settings))
		}
		var stream bytes.Buffer
		Expect(source.Send(ctx, &stream, note)).To(Succeed())
		Expect(source.Close()).To(Succeed())
		return stream.Bytes()
	}
	receive := func(ctx context.Context) error {
		GinkgoHelper()
		stream := send(ctx)
		cfg.Open = func(context.Context) io.Reader { return bytes.NewReader(stream) }
		return move.Receive(ctx, cfg)
	}
	// expectUnchanged expects that the Core uses its own folder and settings, with
	// nothing left of the new ones.
	expectUnchanged := func(config string) {
		GinkgoHelper()
		Expect(c.config()).To(Equal(config))
		Expect(to).ToNot(BeAnExistingFile())
		Expect(certs).ToNot(BeAnExistingFile())
		Expect(filepath.Join(c.from, "kv")).To(haveContent("names"))
	}
	haveFailed := func(text string) OmegaMatcher {
		return And(
			HaveField("Phase", installation.MovePhaseFailed),
			HaveField("Older", BeTrue()),
			HaveField("Error", HaveValue(ContainSubstring(text))),
		)
	}

	It("Should start the Core with the data and the settings of the older one", func(
		ctx SpecContext,
	) {
		Expect(receive(ctx)).To(Succeed())
		Expect(c.calls).To(HaveExactElements("stop", "save", "start"))
		Expect(testutil.ReadDir(filepath.Join(to, "kv"))).
			To(Equal(map[string]string{"1.domain": "older kv"}))
		Expect(c.config()).To(MatchYAML(
			"data: '" + to + "'\ndisk-reserve: 0\nlisten: localhost:9095\n" +
				"insecure: true\nauto-cert: false\nno-driver: false\nusername: admin\n",
		))
		Expect(c.config()).To(HavePrefix("# Set by hand\n"))
		Expect(opened).To(HaveExactElements("open"))
		Expect(certs).ToNot(BeAnExistingFile())
		Expect(filepath.Join(to, "MOVING")).ToNot(BeAnExistingFile())
		Expect(c.last()).To(And(
			HaveField("From", c.from),
			HaveField("To", to),
			HaveField("Older", BeTrue()),
			HaveField("Phase", installation.MovePhaseDone),
			HaveField("Error", BeNil()),
			HaveField("Copied", c.last().Total),
			HaveField(
				"Total",
				BeNumerically("==", len("older kv")+len("older cesium")),
			),
		))
		By("Leaving both other folders as they were")
		Expect(filepath.Join(c.from, "kv")).To(haveContent("names"))
		Expect(filepath.Join(older, "kv", "1.domain")).To(haveContent("older kv"))
	})

	It("Should let the Core ask for another password than the shared one", func(
		ctx SpecContext,
	) {
		Expect(receive(ctx)).To(Succeed())
		Expect(filepath.Join(to, "root-password")).
			To(haveContent(setup.SharedPassword))
		By("Keeping a password that the older Core made")
		Expect(
			os.WriteFile(filepath.Join(older, "root-password"), []byte("MADE"), 0o600),
		).
			To(Succeed())
		Expect(receive(ctx)).To(Succeed())
		Expect(filepath.Join(filepath.Dir(to), "data 3", "root-password")).
			To(haveContent("MADE"))
	})

	It("Should keep its own settings when nobody knows the older ones", func(
		ctx SpecContext,
	) {
		settings = nil
		Expect(receive(ctx)).To(Succeed())
		Expect(c.config()).To(MatchYAML(
			"data: '" + to + "'\ndisk-reserve: 0\nlisten: localhost:9090\n" +
				"insecure: true\n",
		))
		Expect(opened).To(BeEmpty())
	})

	It("Should give the Core the certificates and the key of the older one", func(
		ctx SpecContext,
	) {
		dir := GinkgoT().TempDir()
		factory := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			CertsDir: dir,
			Hosts:    []string{"localhost"},
		}))
		Expect(factory.CreateAll()).To(Succeed())
		files := testutil.ReadDir(dir)
		settings.Insecure = false
		settings.CACert, settings.CAKey = []byte(
			files["ca.crt"],
		), []byte(
			files["ca.key"],
		)
		settings.NodeCert = []byte(files["node.crt"])
		settings.NodeKey = []byte(files["node.key"])
		settings.SecretsKey = secretsKey
		Expect(receive(ctx)).To(Succeed())
		Expect(testutil.ReadDir(certs)).To(Equal(files))
		Expect(c.config()).To(ContainSubstring("certs-dir: " + certs + "\n"))
		Expect(c.config()).ToNot(ContainSubstring(secretsKey))
		Expect(filepath.Join(to, "secrets.key")).To(haveContent(secretsKey))
	})

	It("Should close the firewall for a Core of this computer only", func(
		ctx SpecContext,
	) {
		settings.Listen = ""
		settings.Listeners = []setting.PortableListener{{
			Address: "localhost:9095", Loopback: true,
		}}
		Expect(receive(ctx)).To(Succeed())
		Expect(opened).To(HaveExactElements("close"))
	})

	It("Should go back when the Core does not start with the data", func(
		ctx SpecContext,
	) {
		before := c.config()
		settings.Listeners = []setting.PortableListener{{
			Address: "localhost:9095", Source: "file",
			Cert: []byte("the certificate"), Key: []byte("the key"),
		}}
		starts := 0
		c.onStart = func() error {
			if starts++; starts == 1 {
				Expect(testutil.ReadDir(certs)).To(HaveLen(2))
				return errTest
			}
			return nil
		}
		Expect(receive(ctx)).To(MatchError(errTest))
		Expect(c.calls).To(HaveExactElements(
			"stop", "save", "start", "stop", "save", "start",
		))
		Expect(opened).To(HaveExactElements("open", "undo"))
		expectUnchanged(before)
		Expect(
			c.last(),
		).To(haveFailed("the Core cannot use the data of the older Core: the test failed"))
	})

	It("Should go back when the firewall does not change", func(ctx SpecContext) {
		before := c.config()
		cfg.OpenFirewall = func(context.Context, bool) (func() error, error) {
			return nil, errTest
		}
		Expect(receive(ctx)).To(MatchError(errTest))
		expectUnchanged(before)
		Expect(c.calls).To(HaveExactElements("stop", "stop", "start"))
	})

	It("Should not start a Core that an administrator holds", func(ctx SpecContext) {
		c.off = true
		cfg.Off = c.Off
		Expect(receive(ctx)).To(Succeed())
		Expect(c.calls).To(HaveExactElements("stop", "save"))
	})

	DescribeTable("Should not stop the Core for data that it cannot use",
		func(ctx SpecContext, change func(stream []byte) []byte, text string) {
			stream := change(send(ctx))
			before := c.config()
			cfg.Open = func(context.Context) io.Reader { return bytes.NewReader(stream) }
			Expect(move.Receive(ctx, cfg)).To(MatchError(ContainSubstring(text)))
			Expect(c.calls).To(BeEmpty())
			expectUnchanged(before)
			Expect(c.last()).To(haveFailed(text))
		},
		Entry("a stream that ends too soon", func(stream []byte) []byte {
			return stream[:len(stream)-1024]
		}, "EOF"),
		Entry("too much data for the disk", func(stream []byte) []byte {
			c.configure("disk-reserve: 9000000000")
			return stream
		}, "free"),
		Entry("settings that are not valid", func([]byte) []byte {
			settings.TaskOpTimeout = new("soon")
			return send(context.Background())
		}, "the Core cannot use the settings of the older Core: invalid"),
		Entry("settings of another kind", func(stream []byte) []byte {
			return bytes.Replace(stream, []byte(`"admin"`), []byte(`1234567`), 1)
		}, "failed to read the settings of the older Core"),
	)

	It("Should leave no record of a sender that sent nothing", func(ctx SpecContext) {
		before := c.config()
		cfg.Open = func(context.Context) io.Reader { return bytes.NewReader(nil) }
		Expect(move.Receive(ctx, cfg)).To(MatchError(io.ErrUnexpectedEOF))
		Expect(c.calls).To(BeEmpty())
		expectUnchanged(before)
		Expect(installation.ReadMove(c.StateDir)).To(BeNil())
	})

	It("Should record why the sender failed", func(ctx SpecContext) {
		reader, writer := io.Pipe()
		Expect(writer.CloseWithError(errTest)).To(Succeed())
		cfg.Open = func(context.Context) io.Reader { return reader }
		Expect(move.Receive(ctx, cfg)).To(MatchError(errTest))
		Expect(c.last()).To(haveFailed(errTest.Error()))
	})

	Describe("Cancel", func() {
		// receiveSlowly starts Receive with a stream that ends after some bytes and
		// only with its context, and waits until Receive read them.
		receiveSlowly := func(ctx context.Context, bytesRead int) <-chan error {
			GinkgoHelper()
			reader, writer := io.Pipe()
			stream := send(ctx)[:bytesRead]
			cfg.Open = func(ctx context.Context) io.Reader {
				context.AfterFunc(ctx, func() {
					Expect(writer.CloseWithError(context.Cause(ctx))).To(Succeed())
				})
				return reader
			}
			received := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				received <- move.Receive(ctx, cfg)
			}()
			if bytesRead > 0 {
				Expect(writer.Write(stream)).To(Equal(bytesRead))
			}
			return received
		}

		DescribeTable("Should leave only the record",
			func(ctx SpecContext, bytesRead int, phase installation.MovePhase) {
				before := c.config()
				received := receiveSlowly(ctx, bytesRead)
				Eventually(installation.ReadMove).WithArguments(c.StateDir).
					Should(HaveValue(And(
						HaveField("Phase", phase), HaveField("Older", BeTrue()),
					)))
				// After a power cut, the next change removes a folder with this file.
				Expect(filepath.Join(to, "MOVING")).To(BeAnExistingFile())
				Expect(move.Cancel(ctx, c.Config)).To(Succeed())
				Eventually(received).
					Should(Receive(MatchError("an administrator canceled it")))
				expectUnchanged(before)
				Expect(c.calls).To(BeEmpty())
				// The record tells the person that the older Core is stopped.
				Expect(installation.ReadMove(c.StateDir)).To(HaveValue(And(
					HaveField("Phase", installation.MovePhaseFailed),
					HaveField("Older", BeTrue()),
					HaveField("Error", BeNil()),
				)))
				Expect(filepath.Join(c.StateDir, "move-cancel")).
					ToNot(BeAnExistingFile())
			},
			Entry("while the older Core stops", 0, installation.MovePhaseWaiting),
			Entry("during the copy", 4096, installation.MovePhaseCopying),
		)

		It("Should refuse another change of the Core", func(ctx SpecContext) {
			received := receiveSlowly(ctx, 0)
			Eventually(installation.ReadMove).WithArguments(c.StateDir).
				ShouldNot(BeNil())
			Expect(move.Receive(ctx, cfg)).To(MatchError(
				ContainSubstring("another change of the Core is in progress"),
			))
			Expect(move.Request(c.Config, c.from, c.to)).To(MatchError(
				ContainSubstring("another change of the Core is in progress"),
			))
			Expect(move.Cancel(ctx, c.Config)).To(Succeed())
			Eventually(received).WithTimeout(5 * time.Second).Should(Receive())
		})
	})

	It("Should remove what a power cut left", func(ctx SpecContext) {
		for _, dir := range []string{to, certs} {
			Expect(os.Mkdir(dir, 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "MOVING"), nil, 0o600)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "left"), nil, 0o600)).To(Succeed())
		}
		// A folder without the marker belongs to somebody else.
		other := filepath.Join(filepath.Dir(certs), "certs 3")
		Expect(os.Mkdir(other, 0o700)).To(Succeed())
		Expect(installation.WriteMove(c.StateDir, installation.Move{
			From: c.from, To: to, Older: true, Phase: installation.MovePhaseWaiting,
		})).To(Succeed())
		c.abandon(installation.MovePhaseSwitching)
		Expect(receive(ctx)).To(Succeed())
		Expect(c.last().To).To(Equal(to))
		Expect(filepath.Join(to, "left")).ToNot(BeAnExistingFile())
		Expect(certs).ToNot(BeAnExistingFile())
		Expect(other).To(BeADirectory())
	})

	DescribeTable("Should need each required input",
		func(ctx SpecContext, remove func(), field string) {
			cfg.Open = func(context.Context) io.Reader { return &bytes.Buffer{} }
			remove()
			err := move.Receive(ctx, cfg)
			Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
			Expect(err).To(MatchError(ContainSubstring(field)))
		},
		Entry("from", func() { cfg.From = "" }, "from"),
		Entry("open", func() { cfg.Open = nil }, "open"),
	)
})
