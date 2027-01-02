// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cert holds the commands that generate self-signed certificates for a Synnax
// Core. The start command also uses it to make certificates at startup.
package cert

import (
	"cmp"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
)

// BuildLoaderConfig builds a cert.LoaderConfig from the settings in v. An empty
// certificates folder means the default one.
func BuildLoaderConfig(v *viper.Viper, ins alamos.Instrumentation) cert.LoaderConfig {
	return cert.LoaderConfig{
		Instrumentation: ins,
		CertsDir:        cmp.Or(v.GetString(FlagCertsDir), defaultDir()),
		CAKeyPath:       v.GetString(FlagCAKey),
		CACertPath:      v.GetString(FlagCACert),
		NodeKeyPath:     v.GetString(FlagNodeKey),
		NodeCertPath:    v.GetString(FlagNodeCert),
	}
}

// BuildCertFactoryConfig builds a cert.FactoryConfig from the settings in v.
func BuildCertFactoryConfig(
	v *viper.Viper,
	ins alamos.Instrumentation,
	hosts ...string,
) cert.FactoryConfig {
	return cert.FactoryConfig{
		LoaderConfig:  BuildLoaderConfig(v, ins),
		AllowKeyReuse: new(v.GetBool(FlagAllowKeyReuse)),
		KeySize:       v.GetInt(FlagKeySize),
		KeyAlgorithm:  cert.KeyAlgorithm(v.GetString(FlagKeyAlgorithm)),
		Hosts:         hosts,
	}
}

// GenerateAuto generates a CA certificate and a certificate for the Core, replacing an
// existing Core certificate that the CA did not sign, whose subject matches its issuer,
// or that does not cover every configured listener. It also renews one that an earlier
// call made and that ends soon.
func GenerateAuto(cfg cert.FactoryConfig) error {
	factory, err := cert.NewFactory(cfg)
	if err != nil {
		return err
	}
	return factory.CreateAll()
}
