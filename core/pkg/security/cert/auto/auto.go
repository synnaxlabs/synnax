// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package auto provides a certificate source that signs with the CA of the Core. Its
// certificate covers the listener host and each name and address of this computer.
package auto

import (
	"crypto/tls"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// SourceType is the configuration token selecting the auto source.
const SourceType = "auto"

const (
	// renewBefore is how long before its end the source replaces a certificate. It is
	// longer than the time in which the Core warns that a certificate expires.
	renewBefore = 60 * 24 * time.Hour
	// retryAfter is how long the source keeps the certificate that it has after it
	// failed to sign a new one.
	retryAfter = time.Hour
)

// Config is the configuration of an auto source.
type Config struct {
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// CA signs the certificate, and its clock decides when to replace it.
	//
	// [REQUIRED]
	CA *cert.Factory
	// Hosts returns the names and IP addresses of this computer, without ports. The
	// certificate leaves out a name that no DNS record can have. The default returns
	// the names that the OS gives this computer and the addresses of its network
	// interfaces.
	//
	// [OPTIONAL]
	Hosts func() ([]string, error)
	// Host is the host of the listener.
	//
	// [REQUIRED]
	Host string
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.CA = override.Nil(c.CA, other.CA)
	c.Hosts = override.Nil(c.Hosts, other.Hosts)
	c.Host = override.String(c.Host, other.Host)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("ca", c.CA)
	v.NotNil("hosts", c.Hosts)
	v.NotEmptyString("host", c.Host)
	return v.Error()
}

// NewSource builds an auto source. It returns validate.ErrValidation if the
// configuration has no CA or no host.
func NewSource(configs ...Config) (cert.Source, error) {
	cfg, err := config.New(Config{Hosts: localHosts}, configs...)
	if err != nil {
		return nil, err
	}
	return &source{cfg: cfg}, nil
}

var _ cert.Source = (*source)(nil)

// source keeps one certificate in memory. It signs a new one before the certificate
// ends, when the clock goes back to before its start, and for a connection that reached
// this computer at an address that it does not cover: a Core can start before the
// network gives this computer the time or an address, and the address can change later.
// Nothing that a client says gets into the certificate.
type source struct {
	cfg Config
	// mu guards the fields below. A signature holds it, so handshakes that come
	// meanwhile get the same certificate.
	mu      sync.Mutex
	cached  *tls.Certificate
	retryAt time.Time
}

// GetCertificate implements cert.Source. Its chain ends with the CA.
func (s *source) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.CA.Config().Now()
	if s.cached != nil && now.Before(s.retryAt) {
		return s.cached, nil
	}
	hosts, stale := s.staleFor(hello, now)
	if !stale {
		return s.cached, nil
	}
	c, err := s.sign(hosts)
	if err == nil {
		s.cached = c
		return c, nil
	}
	if s.cached == nil {
		return nil, err
	}
	s.retryAt = now.Add(retryAfter)
	s.cfg.L.Warn(
		"failed to sign a new certificate, the listener keeps the one that it has",
		zap.String("host", s.cfg.Host),
		zap.Time("expires", s.cached.Leaf.NotAfter),
		zap.Error(err),
	)
	return s.cached, nil
}

// staleFor reports whether the client of hello needs a new certificate, and returns the
// hosts for it.
func (s *source) staleFor(hello *tls.ClientHelloInfo, now time.Time) ([]string, bool) {
	if s.cached == nil ||
		now.Before(s.cached.Leaf.NotBefore) ||
		!now.Before(s.cached.Leaf.NotAfter.Add(-renewBefore)) {
		return s.hosts(), true
	}
	address := localAddress(hello)
	if address == "" || s.cached.Leaf.VerifyHostname(address) == nil {
		return nil, false
	}
	hosts := s.hosts()
	return hosts, slices.Contains(hosts, address)
}

// hosts returns the host of the listener and each name and address of this computer.
func (s *source) hosts() []string {
	local, err := s.cfg.Hosts()
	if err != nil {
		s.cfg.L.Warn(
			"failed to read each name and address of this computer, so the "+
				"certificate can miss one",
			zap.Strings("hosts", local),
			zap.Error(err),
		)
	}
	named := lo.Filter(local, func(h string, _ int) bool {
		return net.ParseIP(h) != nil || dnsName.MatchString(h)
	})
	return lo.Uniq(slices.Concat(
		[]string{s.cfg.Host, "localhost", "127.0.0.1", "::1"},
		named,
	))
}

func (s *source) sign(hosts []string) (*tls.Certificate, error) {
	if err := s.cfg.CA.CreateCAPairIfMissing(); err != nil {
		return nil, err
	}
	return s.cfg.CA.SignNodeCert(hosts)
}

// localAddress returns the IP address of this computer that the client reached, or an
// empty string when hello does not come from a TCP connection.
func localAddress(hello *tls.ClientHelloInfo) string {
	if hello.Conn == nil {
		return ""
	}
	address, ok := hello.Conn.LocalAddr().(*net.TCPAddr)
	if !ok {
		return ""
	}
	return address.IP.String()
}

// dnsName matches a name that a certificate can hold. The name of a Windows computer
// can have other characters, and one such name makes clients refuse the certificate.
var dnsName = regexp.MustCompile(
	`^[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?` +
		`(\.[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?)*$`,
)

// localHosts returns the names of this computer and the addresses of its network
// interfaces. The names are the one that the OS gives, its first label, and that label
// under .local, which computers on the same network resolve without a DNS server. With
// an error it returns what it could read.
func localHosts() ([]string, error) {
	var hosts []string
	name, nameErr := os.Hostname()
	if nameErr == nil {
		label, _, _ := strings.Cut(name, ".")
		hosts = append(hosts, name, label, label+".local")
	}
	addresses, addressErr := net.InterfaceAddrs()
	for _, a := range addresses {
		if n, ok := a.(*net.IPNet); ok {
			hosts = append(hosts, n.IP.String())
		}
	}
	return hosts, errors.Combine(nameErr, addressErr)
}
