// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package security holds the TLS policy of the Core. Other components read it to build
// listener TLS configurations and to check served certificates.
package security

import (
	"crypto/tls"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// Provider provides security information and services for the node. It implements no
// security mechanism itself: other components use its configuration to implement them.
type Provider interface {
	// TLSConfigFor combines the node-wide TLS policy with the certificate served by
	// src, producing the tls.Config for a single listener. It returns nil in insecure
	// mode. The returned config's behavior may change over time as src reloads its
	// certificate.
	TLSConfigFor(src cert.Source) *tls.Config
	// VerifyCertHost confirms src serves a certificate valid for host, the hostname
	// check every client performs when dialing this node. It does not check the issuer:
	// an externally issued certificate is a valid choice. No-op in insecure mode.
	VerifyCertHost(src cert.Source, host string) error
	// VerifyCertTrustAnchors confirms src serves a certificate chaining to one of the
	// Core's trust anchors, the list the embedded Driver verifies against. No-op in
	// insecure mode.
	VerifyCertTrustAnchors(src cert.Source) error
	// WarnCertificate logs a warning when the mode is KeyExchangeCNSA2 and src serves a
	// chain that does not use only ML-DSA-87, or serves none. A handshake with the
	// config of TLSConfigFor gives the same warning, once for each chain, so call
	// WarnCertificate only to warn before the first client. It reads src, and waits
	// for it. No-op in insecure mode.
	WarnCertificate(src cert.Source)
}

// ProviderConfig is the configuration for creating a new Provider.
type ProviderConfig struct {
	// Insecure indicates whether the node should run in insecure mode.
	//
	// [OPTIONAL] - Defaults to true.
	Insecure *bool
	// KeyExchange sets the TLS key exchange groups that each listener accepts. The
	// Provider logs one warning for each remote host that it refuses.
	//
	// [OPTIONAL] - Defaults to any.
	KeyExchange KeyExchange
	// LoaderConfig sets where the Provider reads the certificates and keys from.
	//
	// [OPTIONAL] - Defaults to cert.DefaultLoaderConfig.
	cert.LoaderConfig
}

var _ config.Config[ProviderConfig] = ProviderConfig{}

// Override implements [config.Config].
func (pc ProviderConfig) Override(other ProviderConfig) ProviderConfig {
	pc.LoaderConfig = pc.LoaderConfig.Override(other.LoaderConfig)
	pc.Insecure = override.Nil(pc.Insecure, other.Insecure)
	pc.KeyExchange = override.String(pc.KeyExchange, other.KeyExchange)
	return pc
}

// Validate implements [config.Config].
func (pc ProviderConfig) Validate() error {
	v := validate.New()
	v.NotNil("insecure", pc.Insecure)
	v.Ternaryf(
		"key_exchange",
		!pc.KeyExchange.IsValid(),
		"unknown mode %q, must be %s",
		pc.KeyExchange,
		KeyExchangeModes,
	)
	v.Exec(pc.LoaderConfig.Validate)
	return v.Error()
}

// NewProvider opens a new security Provider using the given configuration.
func NewProvider(configs ...ProviderConfig) (Provider, error) {
	cfg, err := config.New(ProviderConfig{
		LoaderConfig: cert.DefaultLoaderConfig,
		Insecure:     new(true),
		KeyExchange:  KeyExchangeAny,
	}, configs...)
	if err != nil {
		return nil, err
	}
	return lo.Ternary(*cfg.Insecure, newInsecureProvider, newSecureProvider)(cfg)
}
