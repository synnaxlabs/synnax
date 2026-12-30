// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package profiler serves the Go profiler of the Core to programs on this computer.
package profiler

import (
	"context"
	"net"
	"net/http"
	"net/http/pprof"
	"strconv"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

const (
	// host keeps other computers out, because the profiler has no login.
	host              = "127.0.0.1"
	readHeaderTimeout = 5 * time.Second
)

// Config is the configuration of a Server.
type Config struct {
	// Instrumentation is used for logging.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Port is the port on 127.0.0.1 that the Server binds. The operating system picks
	// one for port 0.
	//
	// [REQUIRED]
	Port *uint16
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Port = override.Nil(c.Port, other.Port)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("port", c.Port)
	return v.Error()
}

// Server serves the profiles of this process under /debug/pprof/, with no login. It
// does not serve the arguments of the process, because they can hold a secret.
type Server struct {
	cfg   Config
	guard lifetime.Guard
	lis   net.Listener
	srv   *http.Server
}

// Open binds the port of the Server. It returns an error when the configuration is not
// valid or the port does not bind. ctx bounds only the bind. Run serves the profiles,
// and Close releases the Server.
func Open(ctx context.Context, cfgs ...Config) (*Server, error) {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return nil, err
	}
	address := net.JoinHostPort(host, strconv.Itoa(int(*cfg.Port)))
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return nil, errors.Wrap(err, "failed to bind the port of the profiler")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return &Server{
		cfg: cfg,
		lis: lis,
		srv: &http.Server{Handler: mux, ReadHeaderTimeout: readHeaderTimeout},
	}, nil
}

// Address returns the host and port that the Server bound.
func (s *Server) Address() string { return s.lis.Addr().String() }

// Run serves the profiles until ctx ends, and then stops the requests in flight. It
// returns an error when it runs a second time or after Close.
func (s *Server) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	s.cfg.L.Info(
		"serving the profiler to programs on this computer, with no login",
		zap.String("url", "http://"+s.Address()+"/debug/pprof/"),
	)
	s.srv.BaseContext = func(net.Listener) context.Context { return ctx }
	stopped := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { stopped <- s.srv.Close() })
	err := s.srv.Serve(s.lis)
	if stop() {
		return err
	}
	return <-stopped
}

// Close releases the port. Call Close after Run returns: while Run runs, Close returns
// an error and closes nothing. Calls after the first do nothing.
func (s *Server) Close(context.Context) error {
	first, err := s.guard.Close()
	if err != nil || !first {
		return err
	}
	return errors.Skip(s.lis.Close(), net.ErrClosed)
}
