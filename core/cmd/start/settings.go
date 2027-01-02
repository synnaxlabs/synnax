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
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/value"
	"github.com/synnaxlabs/x/validate"
)

// CheckSettings returns validate.ErrValidation when a flag, an environment variable, or
// the config file gives a start setting a value of another type, which the getters of
// viper read as zero with no error. No value and empty text are valid.
func CheckSettings() error {
	cmd := &cobra.Command{}
	AddFlags(cmd)
	var err error
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		// The listen setting can also be a list, which listener.Parse checks.
		if err != nil || flag.Name == listener.FlagListen {
			return
		}
		err = value.Check(flag)
		// A person can give the key itself to the switch that resets it.
		if err != nil && flag.Name == FlagResetSecretsKey {
			err = validate.Errorf(
				"invalid --%s: the value is not true or false",
				flag.Name,
			)
		}
	})
	return err
}

// isSet returns whether a flag, an environment variable, or the config file gives the
// setting a value. Empty text is no value.
func isSet(flag string) bool { return viper.IsSet(flag) && viper.Get(flag) != "" }
