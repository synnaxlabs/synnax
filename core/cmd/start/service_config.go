// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
	"go.yaml.in/yaml/v3"
)

// fipsFromViper returns the FIPS setting, or nil when no flag, environment variable, or
// config file sets it. An older install wrote fips: false to the service config file
// whether or not the operator chose it, so in the file at serviceConfigPath, when it
// has no config-version, the line counts as not set.
func fipsFromViper(
	ins alamos.Instrumentation,
	v *viper.Viper,
	serviceConfigPath string,
) (*bool, error) {
	if err := dropOldServiceFIPS(ins, v, serviceConfigPath); err != nil {
		return nil, err
	}
	var fips *bool
	if v.IsSet(FlagFIPS) {
		fips = new(v.GetBool(FlagFIPS))
	}
	ins.L.Info("read the FIPS setting", zap.Boolp(FlagFIPS, fips))
	return fips, nil
}

// dropOldServiceFIPS removes fips: false from the config that v read from an older
// service config file. A flag or an environment variable can still set it.
func dropOldServiceFIPS(
	ins alamos.Instrumentation,
	v *viper.Viper,
	serviceConfigPath string,
) error {
	path := v.ConfigFileUsed()
	if serviceConfigPath == "" ||
		path == "" ||
		filepath.Clean(path) != filepath.Clean(serviceConfigPath) ||
		v.InConfig(FlagConfigVersion) ||
		!v.InConfig(FlagFIPS) {
		return nil
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return errors.Wrapf(err, "failed to read config file %s", path)
	}
	settings := make(map[string]any)
	if err = yaml.Unmarshal(data, &settings); err != nil {
		return errors.Wrapf(err, "failed to read config file %s", path)
	}
	if fips, ok := settings[FlagFIPS].(bool); !ok || fips {
		return nil
	}
	delete(settings, FlagFIPS)
	if data, err = yaml.Marshal(settings); err == nil {
		err = v.ReadConfig(bytes.NewReader(data))
	}
	if err != nil {
		return errors.Wrapf(err, "failed to read config file %s", path)
	}
	ins.L.Info(
		"the service config file has no config-version, so its fips: false line "+
			"has no effect and can go",
		zap.String("path", path),
	)
	return nil
}
