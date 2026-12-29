// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package setup_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/types"
	"github.com/spf13/viper"
	. "github.com/synnaxlabs/alamos/testutil"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setup"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	sectestutil "github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svcsetup "github.com/synnaxlabs/synnax/pkg/service/setup"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	thttp "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// matchInvalid matches an error with the mark of validate.ErrValidation.
func matchInvalid() types.GomegaMatcher {
	return MatchError(func(err error) bool {
		return errors.Is(err, validate.ErrValidation)
	}, "is a validation error")
}

var _ = Describe("ReadPassword", func() {
	DescribeTable(
		"Should read the password",
		func(input, password string) {
			Expect(setup.ReadPassword(strings.NewReader(input))).To(Equal(password))
		},
		Entry("with no line break", "a b", "a b"),
		Entry("with a line break", "secret\n", "secret"),
		Entry("with a line break of Windows", "secret\r\n", "secret"),
		Entry("with spaces at its ends", " secret \n", " secret "),
		Entry("with the byte order mark of PowerShell", "\ufeffsecret\r\n", "secret"),
		Entry("with two of these marks", "\ufeff\ufeffsecret\r\n", "secret"),
		Entry(
			"with letters that are not ASCII",
			"p\u00e4ss \u5bc6\r\n",
			"p\u00e4ss \u5bc6",
		),
		Entry("that is empty", "", ""),
		Entry("that is empty, after a mark", "\ufeff\r\n", ""),
		Entry("with 1024 bytes", strings.Repeat("p", 1024)+"\r\n",
			strings.Repeat("p", 1024)),
		Entry("with 1024 bytes after two marks",
			"\ufeff\ufeff"+strings.Repeat("p", 1024)+"\r\n", strings.Repeat("p", 1024)),
	)

	DescribeTable("Should refuse a password that is too long",
		func(input string) {
			Expect(setup.ReadPassword(strings.NewReader(input))).Error().To(SatisfyAll(
				matchInvalid(),
				MatchError(
					ContainSubstring("Choose a password with at most 1024 bytes."),
				),
			))
		},
		Entry("by one byte", strings.Repeat("p", 1025)),
		Entry("by one byte, after a mark", "\ufeff"+strings.Repeat("p", 1025)),
		// A password must not lose its end to the limit.
		Entry("with its marks", strings.Repeat("\ufeff", 4)+strings.Repeat("p", 1024)),
		Entry("by far", strings.Repeat("p", 1<<20)),
	)

	DescribeTable(
		"Should refuse a password that nobody can type in the Console",
		func(input, text string) {
			Expect(setup.ReadPassword(strings.NewReader(input))).Error().To(SatisfyAll(
				matchInvalid(),
				MatchError(ContainSubstring(text)),
				MatchError(Not(ContainSubstring("abc"))),
			))
		},
		Entry("UTF-16", "\xff\xfea\x00b\x00c\x00\r\x00\n\x00", "as UTF-8 text"),
		Entry(
			"UTF-16 with the big end first",
			"\xfe\xff\x00a\x00b\x00c",
			"as UTF-8 text",
		),
		Entry("UTF-16 with no mark", "a\x00b\x00c\x00\r\x00\n\x00", "as UTF-8 text"),
		Entry("UTF-16 after a mark of UTF-8", "\ufeffa\x00b\x00c\x00", "as UTF-8 text"),
		Entry("text of an old code page", "abc\xe4\r\n", "as UTF-8 text"),
		Entry("a tab", "abc\tabc", "no tab or other control character"),
		Entry("two lines", "abc\nabc\n", "a password of one line"),
		Entry("two line breaks at the end", "abc\n\n", "a password of one line"),
		Entry(
			"a control character that is not ASCII",
			"abc\u0085",
			"control character",
		),
	)

	It("Should return the error of the source", func() {
		errSource := errors.New("the pipe is gone")
		r, w := io.Pipe()
		Expect(w.CloseWithError(errSource)).To(Succeed())
		Expect(setup.ReadPassword(r)).Error().To(MatchError(errSource))
	})
})

var _ = Describe("Prompt", func() {
	// lines returns a reader of the terminal that gives lines, and then err.
	lines := func(err error, lines ...string) func() ([]byte, error) {
		return func() ([]byte, error) {
			if len(lines) == 0 {
				return nil, err
			}
			line := lines[0]
			lines = lines[1:]
			return []byte(line), nil
		}
	}

	It("Should ask twice, and never show the password", func() {
		out := gbytes.NewBuffer()
		Expect(setup.Prompt(out, "synnax", lines(nil, "secret", "secret"))).
			To(Equal("secret"))
		Expect(string(out.Contents())).To(Equal(
			"New password for the user synnax: \nThe same password again: \n",
		))
	})

	It("Should refuse two passwords that are not the same", func() {
		Expect(setup.Prompt(io.Discard, "synnax", lines(nil, "secret", "Secret"))).
			Error().To(SatisfyAll(
			matchInvalid(),
			MatchError(ContainSubstring("The two passwords are not the same.")),
			MatchError(Not(ContainSubstring("secret"))),
		))
	})

	It("Should return the error of the terminal", func() {
		Expect(setup.Prompt(io.Discard, "synnax", lines(io.EOF, "secret"))).
			Error().To(MatchError(io.EOF))
	})

	It("Should return the error of the output", func() {
		r, w := io.Pipe()
		Expect(r.Close()).To(Succeed())
		Expect(setup.Prompt(w, "synnax", lines(nil))).
			Error().To(MatchError(io.ErrClosedPipe))
	})
})

var _ = Describe("ReadConfig", func() {
	var data, certs, path string
	// write makes the config file hold lines after the ones of the folders.
	write := func(lines string) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(
			"data: '"+data+"'\ncerts-dir: '"+certs+"'\n"+lines,
		), 0o600)).To(Succeed())
	}
	BeforeEach(func() {
		data, certs = GinkgoT().TempDir(), GinkgoT().TempDir()
		path = filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(filepath.Join(certs, "ca.crt"), []byte("anchor"), 0o600)).
			To(Succeed())
	})

	It("Should take nothing from the environment", func() {
		DeferCleanup(viper.Reset)
		viper.SetEnvPrefix("synnax")
		viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
		viper.AutomaticEnv()
		for _, name := range []string{"DATA", "USERNAME", "CERTS_DIR"} {
			GinkgoT().Setenv("SYNNAX_"+name, "other")
		}
		Expect(viper.GetString(start.FlagData)).To(Equal("other"))
		write("username: root\n")
		cfg := MustSucceed(setup.ReadConfig(path, "state"))
		Expect(cfg.StateDir).To(Equal("state"))
		Expect(cfg.DataDir).To(Equal(data))
		Expect(cfg.Username).To(Equal("root"))
		Expect(cfg.TrustAnchorsPEM()).To(Equal([]byte("anchor")))
	})

	It("Should use the default username when the file has none", func() {
		write("")
		Expect(setup.ReadConfig(path, "state")).
			To(HaveField("Username", start.DefaultUsername))
	})

	It("Should fail without the file", func() {
		Expect(setup.ReadConfig(path, "state")).Error().To(SatisfyAll(
			MatchError(fs.ErrNotExist),
			MatchError(ContainSubstring("failed to read service configuration")),
		))
	})

	It("Should not quote a file that it cannot read", func() {
		write("password: *hunter2\n")
		Expect(setup.ReadConfig(path, "state")).Error().To(MatchError(And(
			ContainSubstring("failed to read service configuration"),
			ContainSubstring("<removed>"),
			Not(ContainSubstring("hunter2")),
		)))
	})
})

// otherCA returns the certificate of a CA that signed nothing.
func otherCA() []byte {
	GinkgoHelper()
	files := xfs.NewMem()
	f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
		FS:      files,
		KeySize: sectestutil.SmallKeySize,
	}))
	Expect(f.CreateCAPair()).To(Succeed())
	return MustSucceed(f.Loader.TrustAnchorsPEM())
}

var _ = Describe("Finish", func() {
	const username = "synnax"
	var (
		cfg      setup.Config
		file     string
		made     string
		core     *service.Layer
		db       *gorp.DB
		router   http.Handler
		reporter *installation.Reporter
		out      *gbytes.Buffer
	)

	// serve makes the state folder say that the Core serves at the address of server.
	serve := func(ctx context.Context, server *httptest.Server, host string) {
		GinkgoHelper()
		DeferCleanup(server.Close)
		u := MustSucceed(url.Parse(server.URL))
		reporter.Running([]installation.Address{{
			Host:          host,
			Port:          MustSucceed(netip.ParseAddrPort(u.Host)).Port(),
			Secure:        u.Scheme == "https",
			PlainLoopback: u.Scheme == "https",
		}})
		// The Reporter syncs the file after Running returns, and a busy disk can take
		// seconds for that.
		Eventually(installation.ReadState).WithContext(ctx).WithArguments(cfg.StateDir).
			Should(HaveField("Phase", installation.PhaseRunning))
	}
	ask := func(password string) func() (string, error) {
		return func() (string, error) { return password, nil }
	}
	never := func() (string, error) {
		return "", errors.New("Finish asked for a password")
	}
	logIn := func(ctx SpecContext, password string) error {
		GinkgoHelper()
		_, _, err := core.Auth.LogIn(ctx, auth.Proof{Variant: auth.PasswordProof{
			Credentials: auth.Credentials{Username: username, Password: password},
		}})
		return err
	}

	BeforeEach(func(ctx SpecContext) {
		cfg = setup.Config{
			StateDir: filepath.Join(GinkgoT().TempDir(), "state"),
			DataDir:  GinkgoT().TempDir(),
			Username: username,
			TrustAnchorsPEM: func() ([]byte, error) {
				return nil, errors.New("this Core has no certificate")
			},
		}
		file = filepath.Join(cfg.DataDir, start.RootPasswordFilename)
		out = gbytes.NewBuffer()
		ins := JSONInstrumentation(out)
		node := testutil.NewNode(ctx)
		db = node.DB
		// A new Core has no license.
		core = MustOpenContext(service.OpenLayer(ctx, service.LayerConfig{
			Instrumentation: ins,
			Distribution:    node.Layer,
			Security: MustSucceed(security.NewProvider(security.ProviderConfig{
				Insecure: new(true),
			})),
			Storage:          node.Storage,
			RootCredentials:  auth.Credentials{Username: username},
			RootPasswordFile: file,
			License: license.ServiceConfig{
				Anchors: svctestutil.NewSigner().Anchors,
			},
			SecretsKey:         secret.NewEncryptionKey(),
			WeakPasswordHashes: new(true),
		}))
		made = string(MustSucceed(os.ReadFile(filepath.Clean(file))))
		errs := api.NewErrorCodec()
		app := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
			Instrumentation: ins,
			Errors:          errs,
		}))
		thttp.Bind(MustSucceed(api.NewLayer(api.LayerConfig{
			Instrumentation: ins,
			Service:         core,
			Distribution:    node.Layer,
			Errors:          errs,
		})), app)
		router = app
		reporter = MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:      cfg.StateDir,
			Version:  "0.64.0",
			Interval: time.Millisecond,
		}))
		DeferCleanup(func() { reporter.Close(nil) })
	})

	It("Should set the password, delete the file, and leave no session", func(
		ctx SpecContext,
	) {
		serve(ctx, httptest.NewServer(router), "")
		Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(Succeed())
		Expect(file).ToNot(BeAnExistingFile())
		var sessions []auth.Session
		Expect(core.Auth.NewRetrieve().Entries(&sessions).
			Exec(ctx, db)).To(Succeed())
		Expect(sessions).To(BeEmpty())
		Expect(logIn(ctx, "my-long-password")).To(Succeed())
		Expect(logIn(ctx, made)).To(MatchError(auth.ErrInvalidCredentials))
	}, SpecTimeout(time.Minute))

	It("Should keep both passwords out of the log and the support file", func(
		ctx SpecContext,
	) {
		const password = "only-the-person-knows-it"
		server := httptest.NewServer(router)
		DeferCleanup(server.Close)
		address := server.Listener.Addr().String()
		reporter.Running([]installation.Address{{
			Port: MustSucceed(netip.ParseAddrPort(address)).Port(),
		}})
		reporter.Setup(&installation.Setup{Username: username})
		// The Reporter syncs the file after Setup returns, and a busy disk can take
		// seconds for that.
		Eventually(installation.ReadState).WithContext(ctx).WithArguments(cfg.StateDir).
			Should(And(
				HaveField("Phase", installation.PhaseRunning),
				HaveField("Setup", Not(BeNil())),
			))
		expectNone := func() {
			GinkgoHelper()
			files := MustSucceed(
				installation.SupportFile(installation.SupportFileConfig{
					ReadLog:  func(int) ([]byte, error) { return out.Contents(), nil },
					StateDir: cfg.StateDir,
					Data:     cfg.DataDir,
				}),
			)
			Expect(files).To(And(
				HaveLen(3),
				HaveKey("summary.json"),
				HaveKey("state/core.json"),
				HaveKeyWithValue("logs/synnax.log",
					ContainSubstring("generated the root password")),
				HaveEach(Not(ContainSubstring(made))),
				HaveEach(Not(ContainSubstring(password))),
			))
		}
		expectNone()
		Expect(setup.Finish(ctx, cfg, ask(password))).To(Succeed())
		expectNone()
		// A login that fails can also say what it got.
		Expect(logIn(ctx, made)).To(MatchError(auth.ErrInvalidCredentials))
		expectNone()
	}, SpecTimeout(time.Minute))

	Describe("The address of the Core", func() {
		// at starts a server of handler that listens only on lis.
		at := func(lis net.Listener, handler http.Handler) *httptest.Server {
			GinkgoHelper()
			server := httptest.NewUnstartedServer(handler)
			Expect(server.Listener.Close()).To(Succeed())
			server.Listener = lis
			server.Start()
			return server
		}
		// listenBoth listens on one port at ip and on the loopback interface. Another
		// program can hold a port on only one of them, so it tries until one port is
		// free on both.
		listenBoth := func(ip string) (net.Listener, net.Listener) {
			GinkgoHelper()
			for range 100 {
				lis, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
				if err != nil {
					Skip("this computer has no address " + ip)
				}
				addr, ok := lis.Addr().(*net.TCPAddr)
				Expect(ok).To(BeTrue())
				loopback, err := net.Listen(
					"tcp",
					net.JoinHostPort("127.0.0.1", strconv.Itoa(addr.Port)),
				)
				if err == nil {
					return lis, loopback
				}
				Expect(lis.Close()).To(Succeed())
			}
			Fail("found no port that is free at " + ip + " and at 127.0.0.1")
			return nil, nil
		}
		// listen starts the API of the Core at ip only, and a program that holds the
		// same port on the loopback interface. It returns whether that program got a
		// request.
		listen := func(ctx context.Context, ip string) *atomic.Bool {
			GinkgoHelper()
			lis, loopback := listenBoth(ip)
			serve(ctx, at(lis, router), ip)
			var asked atomic.Bool
			other := at(
				loopback,
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					asked.Store(true)
				}),
			)
			DeferCleanup(other.Close)
			return &asked
		}
		// network returns an address of this computer on a network.
		network := func() string {
			GinkgoHelper()
			for _, a := range MustSucceed(net.InterfaceAddrs()) {
				own, ok := a.(*net.IPNet)
				if ok && own.IP.To4() != nil && own.IP.IsGlobalUnicast() {
					return own.IP.String()
				}
			}
			Skip("this computer has no network")
			return ""
		}

		DescribeTable(
			"Should set the password at the address of the Core, and send nothing to "+
				"another program with its port",
			func(ctx SpecContext, ip func() string) {
				asked := listen(ctx, ip())
				Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(Succeed())
				Expect(logIn(ctx, "my-long-password")).To(Succeed())
				Expect(asked.Load()).To(BeFalse())
			},
			Entry("on a network", network, SpecTimeout(time.Minute)),
			Entry("on the IPv6 loopback interface", func() string { return "::1" },
				SpecTimeout(time.Minute)),
		)

		DescribeTable("Should set the password on the loopback interface",
			func(ctx SpecContext, host string) {
				serve(ctx, httptest.NewServer(router), host)
				Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(Succeed())
				Expect(logIn(ctx, "my-long-password")).To(Succeed())
			},
			Entry("for the name localhost", "localhost", SpecTimeout(time.Minute)),
			Entry("for its address", "127.0.0.1", SpecTimeout(time.Minute)),
			Entry("for every IPv4 interface", "0.0.0.0", SpecTimeout(time.Minute)),
			Entry("for every IPv6 interface", "::", SpecTimeout(time.Minute)),
		)

		DescribeTable("Should not ask for a password that would leave this computer",
			func(ctx SpecContext, host, cause string) {
				serve(ctx, httptest.NewServer(router), host)
				Expect(setup.Finish(ctx, cfg, never)).To(MatchError(SatisfyAll(
					HavePrefix(
						"The address of the Core, %s, does not lead to this computer: ",
						host,
					),
					ContainSubstring(cause),
					ContainSubstring("the password in "+file),
				)))
				Expect(logIn(ctx, made)).To(Succeed())
			},
			// RFC 5737 and RFC 3849 keep these addresses for documents.
			Entry("an IPv4 address of another computer",
				"192.0.2.1", "no network interface has it", SpecTimeout(time.Minute)),
			Entry("an IPv6 address of another computer",
				"2001:db8::1", "no network interface has it", SpecTimeout(time.Minute)),
			Entry("a name with no address", "core.invalid", "core.invalid",
				SpecTimeout(time.Minute)),
		)
	})

	Describe("TLS", func() {
		var server *httptest.Server
		BeforeEach(func() { server = httptest.NewTLSServer(router) })

		It("Should trust the certificates of the Core", func(ctx SpecContext) {
			cfg.TrustAnchorsPEM = func() ([]byte, error) {
				return pem.EncodeToMemory(&pem.Block{
					Type:  "CERTIFICATE",
					Bytes: server.Certificate().Raw,
				}), nil
			}
			serve(ctx, server, "127.0.0.1")
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(Succeed())
			Expect(logIn(ctx, "my-long-password")).To(Succeed())
		}, SpecTimeout(time.Minute))

		It("Should send nothing to a server with a certificate from another CA", func(
			ctx SpecContext,
		) {
			var reached atomic.Bool
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			server.Config.Handler = http.HandlerFunc(
				func(http.ResponseWriter, *http.Request) { reached.Store(true) },
			)
			cfg.TrustAnchorsPEM = func() ([]byte, error) { return otherCA(), nil }
			serve(ctx, server, "127.0.0.1")
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(MatchError(And(
				ContainSubstring("so it got no password"),
				ContainSubstring(start.RootPasswordFilename),
			)))
			Expect(reached.Load()).To(BeFalse())
			Expect(file).To(BeAnExistingFile())
		}, SpecTimeout(time.Minute))

		DescribeTable("Should tell why it cannot trust the CA of the Core",
			func(ctx SpecContext, age time.Duration) {
				fc := cert.FactoryConfig{
					FS:      xfs.NewMem(),
					KeySize: sectestutil.SmallKeySize,
				}
				made := cert.FactoryConfig{
					Now: func() time.Time { return time.Now().Add(-age) },
				}
				Expect(MustSucceed(cert.NewFactory(fc, made)).CreateCAPair()).
					To(Succeed())
				f := MustSucceed(cert.NewFactory(fc))
				server.Close()
				server = httptest.NewUnstartedServer(router)
				server.Config.ErrorLog = log.New(io.Discard, "", 0)
				server.TLS = &tls.Config{Certificates: []tls.Certificate{
					*MustSucceed(f.SignNodeCert([]string{"127.0.0.1"})),
				}}
				server.StartTLS()
				cfg.TrustAnchorsPEM = MustSucceed(cert.NewLoader(fc.LoaderConfig)).
					TrustAnchorsPEM
				serve(ctx, server, "127.0.0.1")
				Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).
					To(MatchError(And(
						ContainSubstring("so it got no password"),
						ContainSubstring("Check the date and time of this computer"),
						ContainSubstring("tls#replace-the-ca"),
					)))
				Expect(file).To(BeAnExistingFile())
			},
			Entry(
				"while the clock is behind",
				-365*24*time.Hour,
				SpecTimeout(time.Minute),
			),
			Entry(
				"after it ended",
				21*365*24*time.Hour,
				SpecTimeout(time.Minute),
			),
		)

		It("Should not trust the certificates of the operating system", func(
			ctx SpecContext,
		) {
			cfg.TrustAnchorsPEM = func() ([]byte, error) { return nil, nil }
			serve(ctx, server, "127.0.0.1")
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(MatchError(
				ContainSubstring(
					"the certificate folder of the Core holds no certificate",
				),
			))
		}, SpecTimeout(time.Minute))

		It("Should send no password to a silent program at the port", func(
			ctx SpecContext,
		) {
			server.Close()
			silent := DeferClose(MustSucceed(net.Listen("tcp", "127.0.0.1:0")))
			addr, ok := silent.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			got := make(chan []byte, 1)
			finishing, stop := context.WithCancel(ctx)
			defer stop()
			go func() {
				defer GinkgoRecover()
				conn := MustSucceed(silent.Accept())
				hello := bufio.NewReader(conn)
				MustSucceed(hello.Peek(1))
				stop()
				got <- MustSucceed(io.ReadAll(hello))
				Expect(conn.Close()).To(Succeed())
			}()
			cfg.TrustAnchorsPEM = func() ([]byte, error) { return otherCA(), nil }
			reporter.Running([]installation.Address{{
				Host:          "localhost",
				Port:          uint16(addr.Port),
				Secure:        true,
				Loopback:      true,
				PlainLoopback: true,
			}})
			Eventually(installation.ReadState).WithContext(ctx).
				WithArguments(cfg.StateDir).
				Should(HaveField("Phase", installation.PhaseRunning))
			Expect(setup.Finish(finishing, cfg, ask("my-long-password"))).
				To(MatchError(context.Canceled))
			var hello []byte
			Eventually(ctx, got).Should(Receive(&hello))
			// 22 is the type of a TLS handshake record.
			Expect(hello[0]).To(Equal(byte(22)))
			Expect(string(hello)).ToNot(Or(
				ContainSubstring(made),
				ContainSubstring("my-long-password"),
				ContainSubstring(username),
				ContainSubstring("HTTP"),
			))
		}, SpecTimeout(time.Minute))
	})

	It("Should not follow a redirect with a password", func(ctx SpecContext) {
		var reached atomic.Bool
		other := httptest.NewServer(http.HandlerFunc(
			func(http.ResponseWriter, *http.Request) { reached.Store(true) },
		))
		DeferCleanup(other.Close)
		serve(ctx, httptest.NewServer(http.RedirectHandler(
			other.URL,
			http.StatusTemporaryRedirect,
		)), "")
		Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).
			To(MatchError(ContainSubstring("the Core answered with status 307")))
		Expect(reached.Load()).To(BeFalse())
	}, SpecTimeout(time.Minute))

	Describe("A Core with nothing left", func() {
		done := "The user synnax has a password already. Log in to the Console with it."

		It("Should say so when the file is gone, and not ask", func(ctx SpecContext) {
			serve(ctx, httptest.NewServer(router), "")
			Expect(os.Remove(file)).To(Succeed())
			Expect(setup.Finish(ctx, cfg, never)).To(MatchError(done))
		}, SpecTimeout(time.Minute))

		It("Should delete the file when an earlier setup stopped before that", func(
			ctx SpecContext,
		) {
			serve(ctx, httptest.NewServer(router), "")
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(Succeed())
			Expect(os.WriteFile(file, []byte(made), 0o600)).To(Succeed())
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(Succeed())
			Expect(file).ToNot(BeAnExistingFile())
			Expect(logIn(ctx, "my-long-password")).To(Succeed())
		}, SpecTimeout(time.Minute))

		It("Should keep the password that someone else set", func(ctx SpecContext) {
			serve(ctx, httptest.NewServer(router), "")
			Expect(setup.Finish(ctx, cfg, ask("their-long-password"))).To(Succeed())
			Expect(os.WriteFile(file, []byte(made), 0o600)).To(Succeed())
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(MatchError(done))
			Expect(logIn(ctx, "their-long-password")).To(Succeed())
			Expect(
				logIn(ctx, "my-long-password"),
			).To(MatchError(auth.ErrInvalidCredentials))
		}, SpecTimeout(time.Minute))

		It("Should say so when someone else finishes after it logged in", func(
			ctx SpecContext,
		) {
			var theirs atomic.Bool
			serve(ctx, httptest.NewServer(http.HandlerFunc(func(
				w http.ResponseWriter,
				r *http.Request,
			) {
				defer GinkgoRecover()
				if r.URL.Path == "/api/v1/auth/password/set" &&
					theirs.CompareAndSwap(false, true) {
					Expect(
						setup.Finish(ctx, cfg, ask("their-long-password")),
					).To(Succeed())
				}
				router.ServeHTTP(w, r)
			})), "")
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).To(MatchError(done))
			Expect(logIn(ctx, "their-long-password")).To(Succeed())
			Expect(
				logIn(ctx, "my-long-password"),
			).To(MatchError(auth.ErrInvalidCredentials))
			Expect(file).ToNot(BeAnExistingFile())
		}, SpecTimeout(time.Minute))

		It("Should let one of two people win who do it at once", func(
			ctx SpecContext,
		) {
			serve(ctx, httptest.NewServer(router), "")
			var (
				errs    = make(chan error, 2)
				waiting sync.WaitGroup
			)
			waiting.Add(2)
			for _, password := range []string{
				"first-long-password",
				"second-long-password",
			} {
				go func() {
					defer GinkgoRecover()
					errs <- setup.Finish(ctx, cfg, func() (string, error) {
						waiting.Done()
						waiting.Wait()
						return password, nil
					})
				}()
			}
			var a, b error
			Eventually(errs).Should(Receive(&a))
			Eventually(errs).Should(Receive(&b))
			Expect([]error{a, b}).To(ConsistOf(BeNil(), MatchError(done)))
			first := logIn(ctx, "first-long-password")
			second := logIn(ctx, "second-long-password")
			Expect([]error{first, second}).To(ConsistOf(
				BeNil(),
				MatchError(auth.ErrInvalidCredentials),
			))
			Expect(file).ToNot(BeAnExistingFile())
		}, SpecTimeout(time.Minute))
	})

	DescribeTable("Should keep the old password and its file when it refuses",
		func(ctx SpecContext, password func() string, text string) {
			serve(ctx, httptest.NewServer(router), "")
			Expect(setup.Finish(ctx, cfg, ask(password()))).To(SatisfyAll(
				matchInvalid(),
				MatchError(ContainSubstring(text)),
				MatchError(Not(ContainSubstring(made))),
			))
			Expect(os.ReadFile(filepath.Clean(file))).To(BeEquivalentTo(made))
			Expect(logIn(ctx, made)).To(Succeed())
		},
		Entry("an empty password, by the Core",
			func() string { return "" }, "password: must be at least 15 characters",
			SpecTimeout(time.Minute)),
		Entry(
			"a short password, by the Core",
			func() string { return "short" },
			"password: must be at least 15 characters",
			SpecTimeout(time.Minute),
		),
		Entry("the password that the Core made",
			func() string { return made }, "Choose a password that is not the old one",
			SpecTimeout(time.Minute)),
	)

	It("Should change nothing when the person gives no password", func(
		ctx SpecContext,
	) {
		serve(ctx, httptest.NewServer(router), "")
		errAsk := errors.New("the person left")
		Expect(setup.Finish(ctx, cfg, func() (string, error) { return "", errAsk })).
			To(MatchError(errAsk))
		Expect(logIn(ctx, made)).To(Succeed())
	}, SpecTimeout(time.Minute))

	Describe("A Core that does not serve", func() {
		stopped := MatchError(ContainSubstring("The Core does not run."))

		It("Should not ask while the Core starts", func(ctx SpecContext) {
			Expect(setup.Finish(ctx, cfg, never)).To(stopped)
		})

		It("Should not ask after the Core stopped", func(ctx SpecContext) {
			serve(ctx, httptest.NewServer(router), "")
			reporter.Close(nil)
			Expect(setup.Finish(ctx, cfg, never)).To(stopped)
		}, SpecTimeout(time.Minute))

		It("Should not ask before the first start", func(ctx SpecContext) {
			cfg.StateDir = GinkgoT().TempDir()
			Expect(setup.Finish(ctx, cfg, never)).To(stopped)
		})

		It("Should say when nothing answers", func(ctx SpecContext) {
			server := httptest.NewServer(router)
			serve(ctx, server, "")
			server.Close()
			Expect(setup.Finish(ctx, cfg, ask("my-long-password"))).
				To(MatchError(ContainSubstring("failed to reach the Core")))
		}, SpecTimeout(time.Minute))
	})

	It("Should fail without the data folder", func(ctx SpecContext) {
		cfg.DataDir = filepath.Join(cfg.DataDir, "gone")
		Expect(setup.Finish(ctx, cfg, never)).To(MatchError(fs.ErrNotExist))
	})
})

var _ = Describe("Keep", func() {
	var (
		cfg  setup.Config
		file string
	)
	BeforeEach(func() {
		cfg = setup.Config{DataDir: GinkgoT().TempDir(), Username: "synnax"}
		file = filepath.Join(cfg.DataDir, start.RootPasswordFilename)
	})

	It("Should end the setup of a user with the shared password", func() {
		Expect(os.WriteFile(file, []byte(svcsetup.SharedPassword), 0o600)).To(Succeed())
		Expect(setup.Keep(cfg)).To(Succeed())
		Expect(file).ToNot(BeAnExistingFile())
		By("Doing nothing when nothing is left")
		Expect(setup.Keep(cfg)).To(Succeed())
	})

	It("Should not delete the only copy of a password that the Core made", func() {
		Expect(os.WriteFile(file, []byte("MADE-BY-THE-CORE"), 0o600)).To(Succeed())
		Expect(setup.Keep(cfg)).To(SatisfyAll(
			matchInvalid(),
			MatchError(
				"The Core made the password of the user synnax. Choose another.",
			),
		))
		Expect(file).To(BeAnExistingFile())
	})

	It("Should fail without the data folder", func() {
		cfg.DataDir = filepath.Join(cfg.DataDir, "absent")
		Expect(setup.Keep(cfg)).To(MatchError(os.ErrNotExist))
	})
})
