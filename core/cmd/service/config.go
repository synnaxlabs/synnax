// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/cert"
	cmdinst "github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/cmd/value"
	certificate "github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	xos "github.com/synnaxlabs/x/os"
	"github.com/synnaxlabs/x/set"
	"go.yaml.in/yaml/v3"
)

// configKeysToExclude contains keys that should not be written to the config file.
// These are either service-specific (not needed at runtime) or internal.
var configKeysToExclude = set.New(
	"auto-start", "delayed-start", "config", flagEncrypt, flagCopyData,
)

// flagEncrypt makes WriteConfig write the settings of a new Core that serves TLS to
// programs on this computer. No key of the config file has that name.
const flagEncrypt = "encrypt"

// flagCopyData makes an install on macOS copy the data of a Core that a person starts
// in a terminal into the folder of the service.
const flagCopyData = "copy-data"

// pathKeys contains the keys of paths that are relative to the working directory of the
// Core.
var pathKeys = []string{
	cmdstart.FlagData,
	cmdinst.FlagLogFilePath,
	cert.FlagCertsDir,
	cmdstart.FlagSecretsKeyFile,
	cmdstart.FlagSecretsDir,
	cmdstart.FlagLicenseFile,
}

// configKeysIfSet contains keys whose value the Core picks at each start when the
// config file has no line for them: FIPS from the mode of the system, the disk reserve
// from the size of the disk, and the background disk rate from its version.
var configKeysIfSet = set.New(
	cmdstart.FlagFIPS,
	cmdstart.FlagDiskReserve,
	cmdstart.FlagBackgroundDiskRate,
)

// WriteConfig writes the current viper configuration to the config file at path.
// This captures all the core configuration flags set during service installation,
// excluding service-specific flags like auto-start and delayed-start. It writes fips,
// disk-reserve, and background-disk-rate only when a flag, an environment variable, or
// a config file sets them. With --encrypt, the Core serves TLS with a certificate that
// it makes, and only to programs on this computer, which can also connect without TLS.
// A setting with a value of another type is an error, because the Core would not start.
// If a config file already exists, it is preserved to avoid overwriting user-customized
// settings during reinstallation.
//
// On Windows, only SYSTEM, the local Administrators group, and the user of this process
// can open the folder of path after WriteConfig, also when the file exists, and the
// group owns the file. When another account owns the folder or something directly in
// it, or can change the file, WriteConfig changes nothing and returns an error that
// says what to do. It writes a warning to out when another account owns something
// deeper in the folder.
func WriteConfig(out io.Writer, path string) error {
	if err := prepareConfig(out, path); err != nil {
		return err
	}
	exists, err := xos.FileExists(path)
	if err != nil {
		return err
	}
	if exists {
		return xfs.OwnByAdmins(path)
	}

	if err = cmdstart.CheckSettings(); err != nil {
		return err
	}
	// viper.AllSettings returns defaults instead of the values of bound flags, so each
	// key is read with viper.Get.
	settings := make(map[string]any)
	for _, key := range viper.AllKeys() {
		if configKeysToExclude.Contains(key) {
			continue
		}
		if configKeysIfSet.Contains(key) && !viper.IsSet(key) {
			continue
		}
		settings[key] = viper.Get(key)
	}
	settings[cmdstart.FlagConfigVersion] = cmdstart.ServiceConfigVersion
	data, err := yaml.Marshal(settings)
	if err != nil {
		return err
	}
	if viper.GetBool(flagEncrypt) {
		if err = checkCAPair(); err != nil {
			return err
		}
		if data, err = setting.Encrypt(data); err != nil {
			return err
		}
	}
	// The file can hold the root password and the license key.
	if err = os.WriteFile(path, data, 0o640); err != nil {
		return err
	}
	return xfs.OwnByAdmins(path)
}

// checkCAPair returns an error when the certificates folder holds only one file of the
// CA pair. The Core would replace a key without a certificate at its first start, and
// cannot sign without the key.
func checkCAPair() error {
	cfg := cert.BuildCertFactoryConfig(viper.GetViper(), alamos.Instrumentation{})
	// A factory makes a missing folder, and the Core has to own that one.
	exists, err := xos.FileExists(cfg.CertsDir)
	if err != nil || !exists {
		return err
	}
	factory, err := certificate.NewFactory(cfg)
	if err != nil {
		return err
	}
	return factory.CheckCAPair()
}

// resolvePaths makes each path of pathKeys in viper absolute against the working
// directory, because a service starts in another directory. It leaves an empty path
// empty.
func resolvePaths() error {
	workDir, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, key := range pathKeys {
		if p := viper.GetString(key); p != "" && !filepath.IsAbs(p) {
			viper.Set(key, filepath.Join(workDir, p))
		}
	}
	return nil
}

// listenAddress returns the listen address in v, or each address of a listen list.
func listenAddress(v *viper.Viper) string {
	list, ok := v.Get(listener.FlagListen).([]any)
	if !ok {
		return v.GetString(listener.FlagListen)
	}
	return strings.Join(lo.FilterMap(list, func(item any, _ int) (string, bool) {
		l, ok := item.(map[string]any)
		if !ok {
			return "", false
		}
		address, ok := l["address"].(string)
		return address, ok
	}), ", ")
}

// configInfo is what the config file of the service sets.
type configInfo struct {
	// ConfigPath is the path of the config file of the service.
	ConfigPath string
	// DataDir is the data directory in the config file.
	DataDir string
	// LogFile is the log file in the config file.
	LogFile string
	// CertsDir is the certificate directory in the config file.
	CertsDir string
	// Listen is the listen address in the config file.
	Listen string
	// Insecure is true when the config file turns off TLS.
	Insecure bool
	// ConfigError is the error from reading the config file, if any.
	ConfigError error
}

// readConfigInfo returns what the config file at path sets.
func readConfigInfo(path string) configInfo {
	info := configInfo{ConfigPath: path}
	v := viper.New()
	v.SetConfigFile(info.ConfigPath)
	if info.ConfigError = cmdstart.ReadConfigFile(v); info.ConfigError == nil {
		info.DataDir = v.GetString(cmdstart.FlagData)
		info.LogFile = v.GetString(cmdinst.FlagLogFilePath)
		info.CertsDir = v.GetString(cert.FlagCertsDir)
		info.Listen = listenAddress(v)
		info.Insecure = v.GetBool(cmdstart.FlagInsecure)
	}
	return info
}

func formatConfig(c *cobra.Command, info configInfo) {
	c.Println()
	c.Println("Configuration:")
	c.Printf("  Config file:  %s\n", info.ConfigPath)
	switch {
	case errors.Is(info.ConfigError, fs.ErrPermission):
		c.Println("  (Only an administrator can read it)")
	case errors.Is(info.ConfigError, fs.ErrNotExist):
		c.Println("  (No config file found)")
	case info.ConfigError != nil:
		c.Printf("  (Error reading config: %v)\n", info.ConfigError)
	case info.DataDir == "" && info.LogFile == "":
		c.Println("  (No settings found)")
	default:
		if info.DataDir != "" {
			c.Printf("  Data dir:     %s\n", info.DataDir)
		}
		if info.LogFile != "" {
			c.Printf("  Log file:     %s\n", info.LogFile)
		}
		if info.CertsDir != "" {
			c.Printf("  Certs dir:    %s\n", info.CertsDir)
		}
		if info.Listen != "" {
			c.Printf("  Listen:       %s\n", info.Listen)
		}
		c.Printf("  Insecure:     %t\n", info.Insecure)
	}
}

// bindInstallFlags gives viper the flags of the install command. It returns
// validate.ErrValidation when a flag that no config file has gets a value of another
// type, such as from an environment variable.
func bindInstallFlags(flags *pflag.FlagSet) error {
	err := viper.BindPFlags(flags)
	flags.VisitAll(func(flag *pflag.Flag) {
		if err == nil && configKeysToExclude.Contains(flag.Name) {
			err = value.Check(flag)
		}
	})
	return err
}
