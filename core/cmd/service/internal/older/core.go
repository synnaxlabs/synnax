// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package older

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/errors"
	xos "github.com/synnaxlabs/x/os"
)

const (
	// startArg is the command of a Core that a person starts by hand. The installed
	// Core has another one.
	startArg   = "start"
	flagConfig = "config"
	// homeConfigName is the config file in the home folder that a Core up to 0.62 reads
	// when --config is empty.
	homeConfigName = ".synnax"
)

// Process is a process that can be a Core.
type Process struct {
	// Dir is the working folder. It is empty when the person cannot read it.
	Dir string
	// Args are the arguments. The first one is the program.
	Args []string
	// Env are the environment variables, each as KEY=value. They can hold secrets.
	Env []string
	// ID is the ID of the process.
	ID uint32
}

// systemProcesses returns the processes of this computer with the argument start that
// the person can read.
func systemProcesses(ctx context.Context) ([]Process, error) {
	ids, err := process.PidsWithContext(ctx)
	if err != nil {
		return nil, err
	}
	var all []Process
	for _, id := range ids {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		p := process.Process{Pid: id}
		// Each error here is normal: the process ended, or it belongs to another user.
		args, err := p.CmdlineSliceWithContext(ctx)
		if err != nil || !slices.Contains(args, startArg) {
			continue
		}
		env, err := p.EnvironWithContext(ctx)
		if err != nil {
			continue
		}
		// On Windows, the folder can also be empty without an error.
		dir, err := p.CwdWithContext(ctx)
		if err != nil {
			dir = ""
		}
		all = append(all, Process{ID: uint32(id), Args: args, Env: env, Dir: dir})
	}
	return all, nil
}

// findCores finds the data of each Core that runs.
func (c Config) findCores(ctx context.Context, found func(candidate)) error {
	processes, err := c.Processes(ctx)
	if err != nil {
		return err
	}
	for _, p := range processes {
		flags, ok := c.parse(p.Args)
		if !ok {
			continue
		}
		v, readErr := c.settings(flags, p)
		if readErr != nil {
			err = errors.Join(err, readErr)
			// The config file can name another folder.
			if !v.IsSet(start.FlagData) {
				continue
			}
		}
		data, ok := dataOf(v, p.Dir)
		if !ok {
			continue
		}
		data.process = &p.ID
		if readErr != nil {
			data.listen = nil
		}
		found(data)
	}
	return err
}

// findConfigFiles finds the data that the config file of an older Core names.
func (c Config) findConfigFiles(_ context.Context, found func(candidate)) (err error) {
	paths := c.homeConfigs()
	if path, ok := resolve(c.Home, c.ConfigPath); ok {
		paths = append([]string{path}, paths...)
	}
	for _, path := range paths {
		v, readErr := readConfig(c.flags(), path)
		if readErr != nil {
			err = errors.Join(err, readErr)
			continue
		}
		// Nobody knows the working folder of a Core that does not run.
		if data, ok := dataOf(v, ""); ok {
			found(data)
		}
	}
	return err
}

func (c Config) homeConfigs() []string {
	return []string{
		filepath.Join(c.Home, homeConfigName+".yaml"),
		filepath.Join(c.Home, homeConfigName+".yml"),
		filepath.Join(c.Home, homeConfigName),
	}
}

// flags returns the flags of the start command with their defaults up to 0.62.
func (c Config) flags() *pflag.FlagSet {
	var cmd cobra.Command
	start.AddFlags(&cmd)
	cmd.Flags().StringP(flagConfig, "c", c.ConfigPath, "")
	return cmd.Flags()
}

// parse returns the flags in args, or false when args do not start a Core.
func (c Config) parse(args []string) (*pflag.FlagSet, bool) {
	// Other programs have a start command too, such as npm.
	if len(args) == 0 ||
		!strings.Contains(strings.ToLower(filepath.Base(args[0])), "synnax") {
		return nil, false
	}
	flags := c.flags()
	// An older Core can have a flag that this one does not.
	flags.ParseErrorsAllowlist.UnknownFlags = true
	err := flags.Parse(args[1:])
	return flags, err == nil && flags.Arg(0) == startArg
}

// settings returns the settings of the Core with the given flags that runs in p. When
// it cannot read the config file, it returns an error and what p says.
func (c Config) settings(flags *pflag.FlagSet, p Process) (*viper.Viper, error) {
	path, err := c.configPath(flags, p.Dir)
	var v *viper.Viper
	if err == nil {
		v, err = readConfig(flags, path)
	}
	if err != nil {
		v = viper.New()
		err = errors.Join(err, v.BindPFlags(flags))
	}
	for _, name := range []string{
		start.FlagData,
		start.FlagMem,
		start.FlagStopOnStdinClose,
		listener.FlagListen,
	} {
		if value := p.variable(name); value != "" && !flags.Changed(name) {
			v.Set(name, value)
		}
	}
	return v, err
}

// variable returns the value of the environment variable for the flag with the given
// name.
func (p Process) variable(flag string) string {
	name := "SYNNAX_" + strings.ToUpper(strings.ReplaceAll(flag, "-", "_"))
	for _, line := range p.Env {
		key, value, _ := strings.Cut(line, "=")
		// Windows ignores the case.
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

// configPath returns the config file of a Core with the given flags and working folder.
func (c Config) configPath(flags *pflag.FlagSet, dir string) (string, error) {
	path, err := flags.GetString(flagConfig)
	if err != nil {
		return "", err
	}
	if path != "" {
		resolved, ok := resolve(dir, path)
		if !ok {
			return "", errors.Newf(
				"the folder of the config file %s is not known",
				path,
			)
		}
		return resolved, nil
	}
	paths := c.homeConfigs()
	for _, path = range paths {
		if exists, err := xos.FileExists(path); err != nil || exists {
			return path, err
		}
	}
	return paths[0], nil
}

// readConfig returns the settings in the config file at path, under the given flags. A
// file that does not exist sets nothing.
func readConfig(flags *pflag.FlagSet, path string) (*viper.Viper, error) {
	v := viper.New()
	if err := v.BindPFlags(flags); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	// A person can have a folder named .synnax.
	if info.IsDir() {
		return v, nil
	}
	v.SetConfigFile(path)
	if filepath.Base(path) == homeConfigName {
		v.SetConfigType("yaml")
	}
	if err = start.ReadConfigFile(v); err != nil {
		return nil, errors.Wrapf(err, "failed to read %s", path)
	}
	return v, nil
}

// dataOf returns the data folder of a Core with the settings v and the working folder
// dir, or false when it has none or dir is empty and the path needs it.
func dataOf(v *viper.Viper, dir string) (candidate, bool) {
	path, ok := resolve(dir, v.GetString(start.FlagData))
	if !ok || v.GetBool(start.FlagMem) {
		return candidate{}, false
	}
	return candidate{
		path:    path,
		listen:  new(listener.Addresses(v)),
		desktop: v.GetBool(start.FlagStopOnStdinClose),
	}, true
}
