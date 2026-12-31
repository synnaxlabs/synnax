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
	"fmt"

	"github.com/spf13/cast"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/x/validate"
)

// settingType is how viper reads a flag of one type.
type settingType struct {
	// name says what a value has to be.
	name string
	// convert returns an error for a value that the viper getter reads as zero because
	// it cannot convert it.
	convert func(any) error
}

func convertWith[T any](f func(any) (T, error)) func(any) error {
	return func(value any) error {
		_, err := f(value)
		return err
	}
}

// settingTypes holds the type of each start flag, by the name of the type.
var settingTypes = map[string]settingType{
	"bool":  {name: "true or false", convert: convertWith(cast.ToBoolE)},
	"int":   {name: "a number", convert: convertWith(cast.ToIntE)},
	"int64": {name: "a number", convert: convertWith(cast.ToInt64E)},
	"uint16": {
		name:    "a number from 0 to 65535",
		convert: convertWith(cast.ToUint16E),
	},
	"string":      {name: "text", convert: convertWith(cast.ToStringE)},
	"duration":    {name: "text", convert: convertWith(cast.ToStringE)},
	"stringSlice": {name: "a list of text", convert: convertWith(cast.ToStringSliceE)},
}

// checkSettings returns validate.ErrValidation when a flag, an environment variable, or
// the config file gives a start setting a value of another type, which the getters of
// viper read as zero with no error. No value and empty text are valid.
func checkSettings() error {
	cmd := &cobra.Command{}
	AddFlags(cmd)
	var err error
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		// The listen setting can also be a list, which listener.Parse checks.
		if err != nil || flag.Name == listener.FlagListen {
			return
		}
		err = checkSetting(flag)
	})
	return err
}

// checkSetting panics when settingTypes has no entry for the type of the flag.
func checkSetting(flag *pflag.Flag) error {
	t, ok := settingTypes[flag.Value.Type()]
	if !ok {
		panic(fmt.Sprintf(
			"settingTypes has no entry for the type %s of --%s",
			flag.Value.Type(),
			flag.Name,
		))
	}
	value := viper.Get(flag.Name)
	text, isText := value.(string)
	if value == nil || (isText && text == "") {
		return nil
	}
	if t.convert(value) == nil {
		return nil
	}
	// A person can give the key itself to the switch that resets it.
	if !isText || flag.Name == FlagResetSecretsKey {
		return validate.Errorf("invalid --%s: the value is not %s", flag.Name, t.name)
	}
	return validate.Errorf("invalid --%s: %q is not %s", flag.Name, text, t.name)
}

// isSet returns whether a flag, an environment variable, or the config file gives the
// setting a value. Empty text is no value.
func isSet(flag string) bool { return viper.IsSet(flag) && viper.Get(flag) != "" }
