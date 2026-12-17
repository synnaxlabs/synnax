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
	"runtime"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
	"go.yaml.in/yaml/v3"
)

// ServiceConfigPath returns the config file that synnax service install writes, or an
// empty string on a platform with no Core service.
func ServiceConfigPath() string {
	switch runtime.GOOS {
	case "linux":
		return "/etc/synnax/config.yaml"
	case "windows":
		programData := os.Getenv("ProgramData")
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return filepath.Join(programData, "Synnax", "config.yaml")
	}
	return ""
}

// fipsFromViper returns the FIPS setting, or nil when no flag, environment variable, or
// config file sets it. An older install wrote fips: false to the service config file
// whether or not the operator chose it, so in the file at serviceConfigPath, when it
// has no config-version, the line counts as not set.
func fipsFromViper(
	ins alamos.Instrumentation,
	serviceConfigPath string,
) (*bool, error) {
	if err := dropOldServiceFIPS(ins, serviceConfigPath); err != nil {
		return nil, err
	}
	var fips *bool
	if viper.IsSet(FlagFIPS) {
		fips = new(viper.GetBool(FlagFIPS))
	}
	ins.L.Info("read the FIPS setting", zap.Boolp(FlagFIPS, fips))
	return fips, nil
}

// dropOldServiceFIPS removes fips: false from the config that viper read from an older
// service config file. A flag or an environment variable can still set it.
func dropOldServiceFIPS(ins alamos.Instrumentation, serviceConfigPath string) error {
	path := viper.ConfigFileUsed()
	if serviceConfigPath == "" ||
		path == "" ||
		filepath.Clean(path) != filepath.Clean(serviceConfigPath) ||
		viper.InConfig(FlagConfigVersion) ||
		!viper.InConfig(FlagFIPS) {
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
	if data, err = yaml.Marshal(settings); err != nil {
		return err
	}
	if err = viper.ReadConfig(bytes.NewReader(data)); err != nil {
		return errors.Wrapf(err, "failed to read config file %s", path)
	}
	ins.L.Info(
		"the service config file has no config-version, so its fips: false line "+
			"has no effect and can go",
		zap.String("path", path),
	)
	return nil
}
