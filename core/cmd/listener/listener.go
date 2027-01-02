// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package listener turns the polymorphic listen configuration into resolved
// server.Listeners, each backed by its own certificate source.
package listener

import (
	"fmt"
	"net/netip"

	"github.com/spf13/cast"
	"github.com/spf13/viper"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/cert/tailscale"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// CertConfig is the parsed certificate configuration for a single listener.
type CertConfig struct {
	Source string
	Cert   string
	Key    string
}

// Config is the parsed configuration for a single listener. It is resolved into a
// server.Listener once the security provider is available.
type Config struct {
	Address   net.Address
	Cert      CertConfig
	Advertise bool
	Name      string
	// Loopback binds the listener to the loopback interface only, so no other machine
	// can reach it.
	Loopback bool
	// PlainLoopback also serves a client on this computer without TLS.
	PlainLoopback bool
	// Networks limits the listener to the clients on some networks, and on this
	// computer. When nil, every client can connect.
	Networks []netip.Prefix
}

// isLoopbackHost reports whether a Loopback listener accepts the host.
func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1"
}

// Validate implements config.Config with the per-listener rules: a host and a port, a
// loopback host on a loopback listener, no networks on such a listener and no empty
// list of them, and PEM paths only on the file source. Setting a cert or key path on
// any other source is a silent misconfiguration; remaining per-source rules are
// enforced at build time.
func (c Config) Validate() error {
	v := validate.New()
	v.NotEmptyString("address.host", c.Address.Host)
	v.Ternary("address.port", c.Address.Port == nil, "a listener requires a port")
	v.Ternaryf(
		"loopback",
		c.Loopback && !isLoopbackHost(c.Address.Host),
		"a loopback listener must use the host localhost or 127.0.0.1, not %q",
		c.Address.Host,
	)
	v.Ternary(
		"networks",
		c.Networks != nil && len(c.Networks) == 0,
		"the list has no network",
	)
	v.Ternary(
		"networks",
		c.Loopback && c.Networks != nil,
		"a loopback listener serves no network",
	)
	v.Ternaryf(
		"cert",
		c.Cert.Source != file.SourceType && (c.Cert.Cert != "" || c.Cert.Key != ""),
		"the %q certificate source does not read a cert or key path",
		c.Cert.Source,
	)
	return v.Error()
}

// source builds the certificate source this listener selects, handing each strategy
// only its own inputs: file gets the PEM paths (falling back to the node certificate
// when the listener sets none), auto and tailscale get the listener host. The node-wide
// filesystem and CA authority are injected, not read from the listener config. It
// returns validate.ErrValidation when the node certificate is not usable or the source
// is missing or unknown.
func (c Config) source(fs xfs.FS, ca *cert.Factory) (cert.Source, error) {
	switch c.Cert.Source {
	case file.SourceType:
		certPath, keyPath := c.Cert.Cert, c.Cert.Key
		if certPath == "" && keyPath == "" {
			if _, err := ca.Loader.LoadNodeTLS(); err != nil {
				return nil, errors.Mark(err, validate.ErrValidation)
			}
			certPath, keyPath = ca.Config().AbsoluteNodeCertPath(),
				ca.Config().AbsoluteNodeKeyPath()
		}
		return file.NewSource(ca.Config().Instrumentation, fs, certPath, keyPath)
	case auto.SourceType:
		return auto.NewSource(auto.Config{
			Instrumentation: ca.Config().Instrumentation,
			CA:              ca,
			Host:            c.Address.Host,
		})
	case tailscale.SourceType:
		return tailscale.NewSource(tailscale.DefaultClient(), c.Address.Host)
	case "":
		return nil, validate.PathedError(
			validate.Errorf(
				"a certificate source is required unless the Core starts with --insecure",
			),
			"cert",
			"source",
		)
	default:
		return nil, validate.PathedError(
			validate.Errorf("unknown certificate source %q", c.Cert.Source),
			"cert",
			"source",
		)
	}
}

// Configs is a set of listener configurations, the whole set a Core binds.
type Configs []Config

// Validate implements config.Config, applying the cross-listener rules: at least one
// listener, unique addresses, and at most one advertised listener.
func (cs Configs) Validate() error {
	v := validate.New()
	if len(cs) == 0 {
		v.Ternary("listeners", true, "at least one listener is required")
		return v.Error()
	}
	advertised := 0
	seen := make(set.Set[string], len(cs))
	for i, c := range cs {
		field := fmt.Sprintf("listeners[%d]", i)
		v.Exec(func() error { return validate.PathedError(c.Validate(), field) })
		addr := net.HostPort(c.Address, 0)
		v.Ternaryf(
			field+".address",
			seen.Contains(addr),
			"duplicate listener address %q",
			addr,
		)
		seen.Add(addr)
		if c.Advertise {
			advertised++
		}
	}
	v.Ternary("advertise", advertised > 1, "at most one listener may advertise")
	return v.Error()
}

// ValidateAdvertiseSource rejects a Tailscale source on the advertised listener. It
// applies only when the embedded Driver dials the advertised address, since a public-CA
// Tailscale certificate cannot chain to the Core CA the Driver verifies against. The
// caller decides when that holds.
func (cs Configs) ValidateAdvertiseSource() error {
	v := validate.New()
	if len(cs) == 0 {
		return v.Error()
	}
	v.Ternary(
		"advertise",
		cs.advertised().Cert.Source == tailscale.SourceType,
		"advertised listener cannot use the Tailscale source; the embedded Driver verifies certificates against the Core CA",
	)
	return v.Error()
}

// AdvertiseIndex returns the index of the listener the embedded Driver connects to: the
// one marked advertise, or the first when none is marked.
func (cs Configs) AdvertiseIndex() int {
	for i, c := range cs {
		if c.Advertise {
			return i
		}
	}
	return 0
}

// advertised returns the listener at AdvertiseIndex. It assumes a non-empty set.
func (cs Configs) advertised() Config { return cs[cs.AdvertiseIndex()] }

// AdvertiseAddress returns the configured address of the advertised listener. Its port
// is 0 when the operating system chooses the port at bind time.
func (cs Configs) AdvertiseAddress() net.Address { return cs.advertised().Address }

// Loopback reports whether every listener binds the loopback interface only.
func (cs Configs) Loopback() bool {
	for _, c := range cs {
		if !c.Loopback {
			return false
		}
	}
	return true
}

// plainHost returns the PlainLoopbackHost of the listener.
func (c Config) plainHost() (host string, ok bool) {
	return server.Listener{
		Address:       c.Address,
		Loopback:      c.Loopback,
		PlainLoopback: c.PlainLoopback,
	}.PlainLoopbackHost()
}

// DriverConnection is how the embedded Driver connects to the Core.
type DriverConnection struct {
	// Address is the address that the Driver connects to.
	Address net.Address
	// TrustAnchorsPEM holds the certificates that the Driver verifies the Core against:
	// the Core CA and the node certificate. It is empty when Insecure is set.
	TrustAnchorsPEM []byte
	// Insecure is true when the Driver connects without TLS.
	Insecure bool
}

// DriverConnection returns how the embedded Driver connects to the advertised listener,
// which bound the address bound. When the listener has a PlainLoopbackHost, the Driver
// connects there without TLS, so it needs no certificate, and records also while the
// clock of the computer is wrong or the CA has ended. lc supplies the Core CA. insecure
// is true for a Core without TLS.
func (cs Configs) DriverConnection(
	bound net.Address,
	insecure bool,
	lc cert.LoaderConfig,
) (DriverConnection, error) {
	if insecure {
		return DriverConnection{Address: bound, Insecure: true}, nil
	}
	if host, ok := cs.advertised().plainHost(); ok {
		return DriverConnection{
			Address:  net.Address{Host: host, Port: bound.Port},
			Insecure: true,
		}, nil
	}
	l, err := cert.NewLoader(lc)
	if err != nil {
		return DriverConnection{}, err
	}
	anchors, err := l.TrustAnchorsPEM()
	if err != nil {
		return DriverConnection{}, err
	}
	return DriverConnection{Address: bound, TrustAnchorsPEM: anchors}, nil
}

// Listener is a resolved listener: the server.Listener that the Core binds, and the
// source of the certificate that it presents.
type Listener struct {
	server.Listener
	// Source is nil in insecure mode.
	Source cert.Source
}

// Resolve resolves each listener config into a Listener, backing every secure listener
// with a TLS config from its certificate source. fc supplies the node-wide filesystem
// and CA authority. It fails when the advertised listener serves a certificate that
// does not cover the advertised host, or when hasDriver is set and the embedded Driver
// cannot verify the certificate that it needs: see DriverConnection. A Tailscale
// advertised listener is never probed, since tailscaled guarantees the certificate
// covers its FQDN.
func (cs Configs) Resolve(
	p security.Provider,
	fc cert.FactoryConfig,
	insecure bool,
	hasDriver bool,
) ([]Listener, error) {
	out := make([]Listener, len(cs))
	if insecure {
		for i, c := range cs {
			out[i] = Listener{
				Address:  c.Address,
				Loopback: c.Loopback,
				Networks: c.Networks,
			}
		}
		return out, nil
	}
	fs := fc.FS
	if fs == nil {
		fs = xfs.Default
	}
	ca, err := cert.NewFactory(fc)
	if err != nil {
		return nil, err
	}
	advertised := cs.AdvertiseIndex()
	for i, c := range cs {
		src, err := c.source(fs, ca)
		if err != nil {
			return nil, validate.PathedError(err, fmt.Sprintf("listeners[%d]", i))
		}
		if i == advertised && c.Cert.Source != tailscale.SourceType {
			if err = p.VerifyCertHost(src, c.Address.Host); err != nil {
				return nil, errors.Wrapf(
					err,
					"advertised listener %q serves a certificate that does not cover that host; no client can verify it",
					net.HostPort(c.Address, 0),
				)
			}
			if _, plain := c.plainHost(); hasDriver && !plain {
				if err = p.VerifyCertTrustAnchors(src); err != nil {
					return nil, errors.Wrapf(
						err,
						"advertised listener %q serves a certificate outside the Core's trust anchors; the embedded Driver cannot verify it. Serve the node certificate, use the %q source, or start with --no-driver",
						net.HostPort(c.Address, 0),
						auto.SourceType,
					)
				}
			}
		}
		out[i] = Listener{
			Address:       c.Address,
			TLS:           p.TLSConfigFor(src),
			Loopback:      c.Loopback,
			PlainLoopback: c.PlainLoopback,
			Networks:      c.Networks,
			Source:        src,
		}
	}
	return out, nil
}

// Parse reads the polymorphic listen configuration in v. A scalar address yields a
// single file-source listener serving the node certificate, identical to the
// pre-multi-listener behavior. A list yields one listener per entry. It ignores a key
// that it does not know, so an older Core can read the configuration of a newer one.
func Parse(v *viper.Viper) (Configs, error) {
	switch listen := v.Get(FlagListen).(type) {
	case string:
		return scalar(listen)
	case nil:
		return scalar(v.GetString(FlagListen))
	case []any:
		return parseList(v, listen)
	default:
		return nil, errors.Newf("invalid listen configuration of type %T", listen)
	}
}

func scalar(s string) (Configs, error) {
	addr, err := net.Parse(s)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid --%s", FlagListen)
	}
	return Configs{{
		Address:   addr,
		Cert:      CertConfig{Source: file.SourceType},
		Advertise: true,
	}}, nil
}

func parseList(v *viper.Viper, items []any) (Configs, error) {
	if err := rejectGlobalCertFlags(v); err != nil {
		return nil, err
	}
	configs := make(Configs, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, errors.Newf("listen[%d] must be an object", i)
		}
		addr, err := net.Parse(asString(m, "address"))
		if err != nil {
			return nil, errors.Wrapf(err, "invalid listen[%d].address", i)
		}
		networks, err := parseNetworks(m)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid listen[%d].networks", i)
		}
		c := asMap(m, "cert")
		configs[i] = Config{
			Address: addr,
			Cert: CertConfig{
				Source: asString(c, "source"),
				Cert:   asString(c, "cert"),
				Key:    asString(c, "key"),
			},
			Name:     asString(m, "name"),
			Networks: networks,
		}
		for _, field := range []struct {
			key string
			dst *bool
		}{
			{"advertise", &configs[i].Advertise},
			{"loopback", &configs[i].Loopback},
			{"plain-loopback", &configs[i].PlainLoopback},
		} {
			if *field.dst, err = ParseBool(m[field.key]); err != nil {
				return nil, errors.Wrapf(err, "invalid listen[%d].%s", i, field.key)
			}
		}
	}
	return configs, nil
}

// parseNetworks returns the networks in the listener m, and nil when it has no such
// key. A value that it cannot read is an error, because without it every client could
// connect.
func parseNetworks(m map[string]any) ([]netip.Prefix, error) {
	value, ok := m["networks"]
	if !ok {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok && value != nil {
		return nil, errors.New("the value is not a list")
	}
	networks := make([]netip.Prefix, len(items))
	for i, item := range items {
		var err error
		if networks[i], err = ParseNetwork(fmt.Sprint(item)); err != nil {
			return nil, err
		}
	}
	return networks, nil
}

// ParseNetwork returns the network in s, such as 192.168.1.0/24. An address in the
// network, such as 192.168.1.20/24, stands for the network too.
func ParseNetwork(s string) (netip.Prefix, error) {
	network, err := netip.ParsePrefix(s)
	if err != nil || network.Addr().Is4In6() {
		return netip.Prefix{}, errors.Newf(
			"%q is not a network such as 192.168.1.0/24",
			s,
		)
	}
	return network.Masked(), nil
}

// rejectGlobalCertFlags enforces that a listen list is not combined with a global flag
// that configures the single node certificate. The node cert flags bind with defaults,
// so only a non-default value counts as set. --certs-dir and the CA flags stay legal:
// they locate the Core CA and the node certificate that the Core loads at startup.
func rejectGlobalCertFlags(v *viper.Viper) error {
	var offenders []string
	if v.GetBool(cmdcert.FlagAutoCert) {
		offenders = append(offenders, "--"+cmdcert.FlagAutoCert)
	}
	nodeCert := v.GetString(cmdcert.FlagNodeCert)
	if nodeCert != "" && nodeCert != cert.DefaultLoaderConfig.NodeCertPath {
		offenders = append(offenders, "--"+cmdcert.FlagNodeCert)
	}
	nodeKey := v.GetString(cmdcert.FlagNodeKey)
	if nodeKey != "" && nodeKey != cert.DefaultLoaderConfig.NodeKeyPath {
		offenders = append(offenders, "--"+cmdcert.FlagNodeKey)
	}
	if len(offenders) == 0 {
		return nil
	}
	return errors.Newf(
		"%v cannot be combined with a listen list; set each listener's cert block instead",
		offenders,
	)
}

func asString(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

// ParseBool returns the boolean that a value of a config file stands for. The value can
// also be text such as "true", or a number. No value and empty text are false. It
// returns an error for each other value.
func ParseBool(value any) (bool, error) {
	if value == "" {
		return false, nil
	}
	b, err := cast.ToBoolE(value)
	if err != nil {
		return false, errors.Newf("%q is not true or false", fmt.Sprint(value))
	}
	return b, nil
}

func asMap(m map[string]any, key string) map[string]any {
	if sub, ok := m[key].(map[string]any); ok {
		return sub
	}
	return nil
}
