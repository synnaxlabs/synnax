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

// Provider provides security information and services for the node. It's important to
// note that Provider itself does not implement any security mechanisms, but rather
// provides configuration and information for other components to implement them.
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
	// VerifyCertForDriver confirms that the embedded Driver can verify the certificate
	// src serves: it chains to one of the Core's trust anchors, and no certificate in
	// the chain uses an ML-DSA key or signature, which the Driver's TLS library cannot
	// verify. No-op in insecure mode.
	VerifyCertForDriver(src cert.Source) error
}

// ProviderConfig is the configuration for creating a new Provider.
type ProviderConfig struct {
	// Insecure indicates whether the node should run in insecure mode.
	Insecure *bool
	// HybridKeyExchangeRequired limits TLS key exchange to X25519MLKEM768, so that
	// each listener refuses a client that cannot use hybrid post-quantum key exchange.
	// The Provider logs one warning for each remote host that it refuses.
	HybridKeyExchangeRequired *bool
	cert.LoaderConfig
}

var _ config.Config[ProviderConfig] = ProviderConfig{}

// Override implements [config.Config].
func (pc ProviderConfig) Override(other ProviderConfig) ProviderConfig {
	pc.LoaderConfig = pc.LoaderConfig.Override(other.LoaderConfig)
	pc.Insecure = override.Nil(pc.Insecure, other.Insecure)
	pc.HybridKeyExchangeRequired = override.Nil(
		pc.HybridKeyExchangeRequired,
		other.HybridKeyExchangeRequired,
	)
	return pc
}

// Validate implements [config.Config].
func (pc ProviderConfig) Validate() error {
	v := validate.New("security.provider")
	v.NotNil("insecure", pc.Insecure)
	v.NotNil("hybrid_key_exchange_required", pc.HybridKeyExchangeRequired)
	v.Exec(pc.LoaderConfig.Validate)
	return v.Error()
}

// NewProvider opens a new security Provider using the given configuration.
func NewProvider(configs ...ProviderConfig) (Provider, error) {
	cfg, err := config.New(ProviderConfig{
		LoaderConfig:              cert.DefaultLoaderConfig,
		Insecure:                  new(true),
		HybridKeyExchangeRequired: new(false),
	}, configs...)
	if err != nil {
		return nil, err
	}
	return lo.Ternary(*cfg.Insecure, newInsecureProvider, newSecureProvider)(cfg)
}
