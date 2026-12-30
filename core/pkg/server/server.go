// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package server holds the network server of the Core. It splits incoming traffic on
// each listener between branches that serve gRPC, HTTP, and redirects.
package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"

	"github.com/samber/lo"
	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/lifetime"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Listener is a single address the Server binds to. Every Listener serves the full set
// of Branches; each may present its own TLS certificate.
type Listener struct {
	// Address is the address the Listener binds to. Its port is required, and port 0
	// binds a port that the operating system chooses.
	Address xnet.Address
	// TLS is the TLS configuration served on this Listener. It is nil in insecure mode.
	TLS *tls.Config
	// Loopback binds the Listener to the loopback interface only. A Listener with the
	// host localhost also binds the IPv6 loopback interface when the machine has one,
	// because clients can resolve localhost to ::1 first. When false, the Listener
	// binds the port on every interface. On macOS and Windows it then also binds the
	// addresses of this computer that Address stands for on their own, because another
	// program could take their connections.
	Loopback bool
	// PlainLoopback also serves a connection from a loopback address without TLS. The
	// address of the peer decides, never what the client sends. Every other connection
	// needs TLS. It changes nothing in insecure mode.
	PlainLoopback bool
	// Networks limits the Listener to the clients on some networks. The Server closes a
	// connection before it reads from it, unless it comes from this computer, or both
	// its ends are on a network interface with an address in one of Networks. For a
	// client behind a router, only the end on this computer counts. When empty, every
	// client can connect.
	Networks []netip.Prefix
}

// limit returns bound, or a listener that accepts only the clients on Networks.
func (l Listener) limit(ins alamos.Instrumentation, bound net.Listener) net.Listener {
	if len(l.Networks) == 0 {
		return bound
	}
	return &networkListener{Listener: bound, ins: ins, networks: l.Networks}
}

const (
	// loopbackHost is the interface a Loopback Listener binds.
	loopbackHost = "127.0.0.1"
	// ipv6LoopbackHost is the second interface a Loopback Listener with the host
	// localhost binds.
	ipv6LoopbackHost = "::1"
)

// bindsIPv6Loopback reports whether the Listener also binds the IPv6 loopback
// interface.
func (l Listener) bindsIPv6Loopback() bool {
	return l.Loopback && l.Address.Host == "localhost"
}

// ipv6LoopbackAddress returns the address of port on the IPv6 loopback interface.
func ipv6LoopbackAddress(port int) string {
	return net.JoinHostPort(ipv6LoopbackHost, strconv.Itoa(port))
}

// bindAddress returns the address the Listener passes to Config.Listen.
func (l Listener) bindAddress() string {
	var host string
	if l.Loopback {
		host = loopbackHost
	}
	return xnet.HostPort(xnet.Address{Host: host, Port: l.Address.Port}, 0)
}

// Config is the configuration for a Server.
type Config struct {
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Security is the security configuration.
	//
	// [OPTIONAL] - Defaults to a secure server.
	Security SecurityConfig
	// Debug is a flag to enable debugging endpoints and utilities.
	//
	// [OPTIONAL] - Defaults to false.
	Debug *bool
	// Listeners is the set of addresses the server binds to. Every Listener serves the
	// full set of Branches.
	//
	// [REQUIRED]
	Listeners []Listener
	// Branches is a list of branches to serve. Each multiplexer tries the matchers of
	// the Branches in this order.
	//
	// [OPTIONAL]
	Branches []Branch
	// FaultGuard checks each panic that a branch recovers from a request handler.
	//
	// [OPTIONAL]
	FaultGuard fault.Guard
	// Listen binds every socket of every Listener. It has the signature of
	// net.ListenConfig.Listen.
	//
	// [OPTIONAL] - Defaults to the Listen method of a zero net.ListenConfig.
	Listen func(ctx context.Context, network, address string) (net.Listener, error)
	// Connections gives the Server connections that reached this computer some other
	// way than through a Listener. The Server trusts one no more than a connection that
	// it accepted itself. When the Server uses TLS, it closes one that TLSConn of
	// freighter/http finds no TLS under. Each connection must take a small write while
	// its other end does not read, as TCP does. Only a Branch with ServesConnections
	// gets them.
	//
	// Close of the Server first lets the calls in flight finish, as on a Listener. Then
	// it closes Connections, whose Close must end each connection that it gave and make
	// Accept return net.ErrClosed. When Open fails, the caller closes Connections.
	//
	// [OPTIONAL]
	Connections net.Listener
}

// Report implements the alamos.ReportProvider interface.
func (c Config) Report() alamos.Report {
	base := c.Security.Report()
	addrs := make([]string, len(c.Listeners))
	for i, l := range c.Listeners {
		addrs[i] = xnet.HostPort(l.Address, 0)
	}
	base["listen_addresses"] = addrs
	base["branches"] = branchKeys(c.Branches)
	base["debug"] = *c.Debug
	return base
}

// SecurityConfig is the security configuration for the server.
type SecurityConfig struct {
	// Insecure is a flag to indicate whether the server should run in insecure mode.
	// If so, the server will not use TLS and will not verify client certificates.
	// If false, the server will use TLS and will verify client certificates. The
	// Policy of the BranchRouting of each Branch sets if the server serves that Branch
	// in each mode.
	Insecure *bool
}

// Report implements the alamos.ReportProvider interface.
func (s SecurityConfig) Report() alamos.Report {
	return alamos.Report{"insecure": *s.Insecure}
}

var (
	_ alamos.ReportProvider = Config{}
	_ alamos.ReportProvider = SecurityConfig{}
	_ config.Config[Config] = Config{}
)

func defaultConfig() Config {
	return Config{
		Debug: new(false),
		Security: SecurityConfig{
			Insecure: new(false),
		},
		Listen: (&net.ListenConfig{}).Listen,
	}
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Listeners = override.Slice(c.Listeners, other.Listeners)
	c.Security.Insecure = override.Nil(c.Security.Insecure, other.Security.Insecure)
	c.Branches = override.Slice(c.Branches, other.Branches)
	c.Debug = override.Nil(c.Debug, other.Debug)
	c.Listen = override.Nil(c.Listen, other.Listen)
	if other.Connections != nil {
		c.Connections = other.Connections
	}
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.FaultGuard.OS = override.String(c.FaultGuard.OS, other.FaultGuard.OS)
	c.FaultGuard.Exit = override.Nil(c.FaultGuard.Exit, other.FaultGuard.Exit)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotEmptySlice("listeners", c.Listeners)
	for i, l := range c.Listeners {
		field := fmt.Sprintf("listeners[%d].address", i)
		v.NotEmptyString(field+".host", l.Address.Host)
		v.Ternary(field+".port", l.Address.Port == nil, "a listener requires a port")
	}
	return v.Error()
}

// Server is the main server for a Synnax node. It processes all incoming RPCs and API
// requests. A Server can be configured to multiplex multiple Branches on the same port.
// It can also serve secure branches behind a TLS listener.
type Server struct {
	Config
	guard lifetime.Guard
	// bound holds every bound socket with the Listener it serves. A Listener can bind
	// more than one.
	bound []boundListener
	// addresses holds the resolved address of each Listener, in configuration order.
	addresses []xnet.Address
	// given takes the connections of Connections from Run to Close. It is nil when
	// there is nothing for Close to wait for.
	given signal.Context
}

// boundListener is a socket that a Listener bound.
type boundListener struct {
	Listener
	lis net.Listener
}

// Open binds each Listener and initializes the Branches. It returns an error when the
// configuration is not valid or a Listener does not bind, a *PortInUseError when
// another program holds the port. ctx bounds only the binds. Run serves the Branches,
// and Close releases the Server.
func Open(ctx context.Context, cfgs ...Config) (*Server, error) {
	cfg, err := config.New(defaultConfig(), cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Server{Config: cfg}
	if err := s.bindAll(ctx); err != nil {
		return nil, errors.Combine(err, s.closeListeners())
	}
	return s, nil
}

func (s *Server) bindAll(ctx context.Context) error {
	s.L.Info("starting server", zap.Int("listeners", len(s.Listeners)))
	s.L.Debug("config", s.Report().ZapFields()...)
	s.initBranches()
	s.bound = make([]boundListener, 0, len(s.Listeners))
	s.addresses = make([]xnet.Address, 0, len(s.Listeners))
	taken, err := findTaken(ctx, s.Listeners...)
	if err != nil {
		return err
	}
	for i, l := range s.Listeners {
		bound, kept, err := s.bind(ctx, l, taken[i])
		if err != nil {
			return err
		}
		lis := &sharedListener{Listener: bound}
		s.bound = append(s.bound, boundListener{Listener: l, lis: lis})
		tcpAddr, ok := lis.Addr().(*net.TCPAddr)
		if !ok {
			panic(fmt.Sprintf("listener address is a %T", lis.Addr()))
		}
		s.addresses = append(s.addresses, xnet.Address{
			Host: l.Address.Host,
			Port: new(uint16(tcpAddr.Port)),
		})
		for _, k := range kept {
			s.bound = append(s.bound, boundListener{
				Listener: l,
				lis:      &sharedListener{Listener: k},
			})
		}
		if l.bindsIPv6Loopback() {
			s.bindIPv6Loopback(ctx, l, tcpAddr.Port)
		}
	}
	return nil
}

// bind binds the port of l, and the addresses that the Server keeps for itself with it.
func (s *Server) bind(
	ctx context.Context,
	l Listener,
	taken bool,
) (bound net.Listener, kept []net.Listener, err error) {
	addresses, err := s.keptAddresses(l)
	if err != nil {
		return nil, nil, err
	}
	return listen(ctx, s.Listen, l, addresses, taken)
}

// keptAddresses returns the keptAddresses of l that no other Listener of the Server
// binds itself.
func (s *Server) keptAddresses(l Listener) ([]string, error) {
	addresses, err := l.keptAddresses()
	if err != nil {
		return nil, err
	}
	return lo.Reject(addresses, func(address string, _ int) bool {
		return slices.ContainsFunc(s.Listeners, func(other Listener) bool {
			return other.Loopback && (other.bindAddress() == address ||
				(other.bindsIPv6Loopback() &&
					ipv6LoopbackAddress(int(*other.Address.Port)) == address))
		})
	}), nil
}

// bindIPv6Loopback binds the IPv6 loopback interface on the port the Listener bound
// over IPv4. A machine without IPv6 cannot bind it, and the Listener still serves
// IPv4, so a failed bind is only logged. listen already refused a port that another
// program holds there.
func (s *Server) bindIPv6Loopback(ctx context.Context, l Listener, port int) {
	bound, err := s.Listen(ctx, "tcp", ipv6LoopbackAddress(port))
	if err != nil {
		s.L.Warn(
			"failed to bind the IPv6 loopback interface, serving IPv4 only",
			zap.String("listener", xnet.HostPort(l.Address, 0)),
			zap.Error(err),
		)
		return
	}
	s.bound = append(s.bound, boundListener{
		Listener: l,
		lis:      &sharedListener{Listener: bound},
	})
}

// Run serves the Branches on every bound socket until ctx ends or a socket fails. Each
// request runs on a child of ctx. When ctx ends, Run stops accepting connections and
// returns, and Close drains the connections left open. Run returns an error when it
// runs a second time or after Close.
func (s *Server) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(s.Instrumentation),
	)
	defer cancel()
	for _, b := range s.bound {
		s.serve(sCtx, b.Listener, b.lis)
	}
	if s.Connections != nil {
		s.serveConnections(sCtx)
	}
	// Closing the sockets unblocks the multiplexers, which close each branch listener
	// in turn.
	sCtx.Go(func(ctx context.Context) error {
		<-ctx.Done()
		return s.closeListeners()
	}, signal.WithKey("close_listeners"))
	return sCtx.Wait()
}

func (s *Server) serve(sCtx signal.Context, l Listener, lis net.Listener) {
	sCtx.Go(func(context.Context) error {
		mux := newMux(l.limit(s.Instrumentation, lis))
		if *s.Security.Insecure {
			return s.serveInsecure(sCtx, l, mux)
		}
		return s.serveSecure(sCtx, l, mux)
	},
		signal.WithKey("server_"+lis.Addr().String()),
		signal.RecoverWithErrOnPanic(),
		signal.CancelOnFail(),
	)
}

// Addresses returns the address each Listener bound to, in configuration order. A
// Listener configured with port 0 binds to a port the operating system chooses, so its
// resolved address is only available here.
func (s *Server) Addresses() []xnet.Address { return s.addresses }

// Close ends the connections that the Branches still serve, and releases the bound
// sockets. It stops the Branches at the same time, and ctx bounds the graceful end of
// their connections. Call Close after Run returns: while Run runs, Close returns an
// error and closes nothing. Calls after the first do nothing.
func (s *Server) Close(ctx context.Context) error {
	first, err := s.guard.Close()
	if err != nil || !first {
		return err
	}
	// The slowest Branch bounds the drain, so it leaves the rest of the time of ctx to
	// the layers that close after the server.
	var wg sync.WaitGroup
	for _, b := range s.Branches {
		wg.Go(func() { b.Stop(ctx) })
	}
	wg.Wait()
	return errors.Combine(s.closeListeners(), s.closeConnections())
}

func (s *Server) closeListeners() (err error) {
	for _, b := range s.bound {
		err = errors.Combine(err, b.lis.Close())
	}
	return err
}

// matchTimeout bounds how long a multiplexer waits for a connection to show which
// Branch it belongs to. A connection that sends no request in this time closes. It is
// as long as gRPC waits before it closes a silent connection: the keepalive time and
// then the keepalive timeout.
const matchTimeout = defaultKeepaliveTime + defaultKeepaliveTimeout

func newMux(l net.Listener) cmux.CMux {
	mux := cmux.New(l)
	mux.SetReadTimeout(matchTimeout)
	return mux
}

// sharedListener is a bound listener that the Server and each of its Branches close,
// because closing a cmux listener closes the listener at its root. Only the first Close
// closes it, and every Close returns the result of that first one.
type sharedListener struct {
	net.Listener
	once sync.Once
	err  error
}

// Close implements net.Listener.
func (l *sharedListener) Close() error {
	l.once.Do(func() { l.err = l.Listener.Close() })
	return l.err
}

func (s *Server) serveSecure(sCtx signal.Context, l Listener, root cmux.CMux) error {
	if l.PlainLoopback {
		// This multiplexer comes first, so no other one gets its connections.
		s.servePlainLoopback(sCtx, l, root)
	}
	var (
		insecure = newMux(root.Match(cmux.HTTP1Fast()))
		secure   = newMux(tls.NewListener(root.Match(cmux.Any()), l.TLS))
	)

	s.startBranches(sCtx, s.Branches, l, secure, connKindTLS)
	s.startBranches(sCtx, s.Branches, l, insecure, connKindPlain)

	sCtx.Go(func(ctx context.Context) error {
		return filterCloserError(secure.Serve())
	},
		signal.WithKey("secure_mux_"+xnet.HostPort(l.Address, 0)),
		signal.RecoverWithErrOnPanic(),
		signal.CancelOnFail(),
	)

	sCtx.Go(func(ctx context.Context) error {
		return filterCloserError(insecure.Serve())
	},
		signal.WithKey("insecure_mux_"+xnet.HostPort(l.Address, 0)),
		signal.RecoverWithErrOnPanic(),
		signal.CancelOnFail(),
	)

	return filterCloserError(root.Serve())
}

func (s *Server) serveInsecure(sCtx signal.Context, l Listener, root cmux.CMux) error {
	s.startBranches(sCtx, s.Branches, l, root, connKindPlain)
	return filterCloserError(root.Serve())
}

func (s *Server) initBranches() {
	bc := s.baseBranchContext(s.Listeners[0])
	for _, b := range s.Branches {
		b.Init(bc)
	}
}

func (s *Server) startBranches(
	sCtx signal.Context,
	branches []Branch,
	l Listener,
	mux cmux.CMux,
	kind connKind,
) {
	branches = lo.Filter(branches, func(b Branch, _ int) bool {
		return b.Routing().Policy.serves(*s.Security.Insecure, kind)
	})
	if len(branches) == 0 {
		return
	}

	s.L.Debug(
		"starting branches",
		zap.String("listener", xnet.HostPort(l.Address, 0)),
		zap.Strings("branches", branchKeys(branches)),
		zap.Bool("tls", kind == connKindTLS),
	)

	listeners := make([]net.Listener, len(branches))
	matchedSettings := false
	for i, b := range branches {
		r := b.Routing()
		if len(r.SettingsMatchers) > 0 {
			listeners[i] = mux.MatchWithWriters(lo.Map(
				r.SettingsMatchers,
				func(m SettingsMatcher, _ int) cmux.MatchWriter {
					return s.closeOnError(m)
				},
			)...)
		} else {
			listeners[i] = mux.Match(r.Matchers...)
		}
		if matchedSettings {
			listeners[i] = settingsAckListener{Listener: listeners[i]}
		}
		matchedSettings = matchedSettings || len(r.SettingsMatchers) > 0
	}
	bc := s.baseBranchContext(l)
	bc.NoHandshake = kind == connKindNoHandshake
	for i, b := range branches {
		bc := bc
		bc.Lis = listeners[i]
		sCtx.Go(func(ctx context.Context) error {
			return filterCloserError(b.Serve(ctx, bc))
		}, signal.WithKey(b.Key()+"_"+xnet.HostPort(l.Address, 0)), signal.CancelOnFail())
	}
}

// closeOnError closes a connection for which m returns an error. The Branches after m
// would otherwise get a connection that m had already read from or written to.
func (s *Server) closeOnError(m SettingsMatcher) cmux.MatchWriter {
	return func(w io.Writer, r io.Reader) bool {
		matched, err := m(w, r)
		if err == nil {
			return matched
		}
		if c, ok := w.(io.Closer); ok {
			err = errors.Combine(err, c.Close())
		}
		s.L.Debug("closed a connection that failed its match", zap.Error(err))
		return false
	}
}

func (s *Server) baseBranchContext(l Listener) BranchContext {
	return BranchContext{
		Instrumentation: s.Instrumentation,
		Debug:           *s.Debug,
		Security:        s.Security,
		ServerName:      l.Address.Host,
		TLS:             l.TLS,
		FaultGuard:      s.FaultGuard,
	}
}

func filterCloserError(err error) error {
	return errors.Skip(err, cmux.ErrListenerClosed, cmux.ErrServerClosed, net.ErrClosed)
}

func branchKeys(branches []Branch) []string {
	keys := make([]string, len(branches))
	for i, b := range branches {
		keys[i] = b.Key()
	}
	return keys
}
