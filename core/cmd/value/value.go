// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package value checks the values that viper holds for command line flags.
package value

import (
	"fmt"

	"github.com/spf13/cast"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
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

// settingTypes holds each type of a flag of the synnax commands, by its name.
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

// Check returns validate.ErrValidation when the command line, an environment variable,
// or the config file gives the flag a value of another type, which the getters of viper
// read as zero with no error. No value and empty text are valid. The error shows a
// value that is text. Check panics for a flag whose type has no entry in settingTypes.
func Check(flag *pflag.Flag) error {
	t, ok := settingTypes[flag.Value.Type()]
	if !ok {
		panic(fmt.Sprintf("unknown type %s of --%s", flag.Value.Type(), flag.Name))
	}
	value := viper.Get(flag.Name)
	text, isText := value.(string)
	if value == nil || (isText && text == "") {
		return nil
	}
	if t.convert(value) == nil {
		return nil
	}
	if !isText {
		return validate.Errorf("invalid --%s: the value is not %s", flag.Name, t.name)
	}
	return validate.Errorf("invalid --%s: %q is not %s", flag.Name, text, t.name)
}

// CheckAll returns the error of Check for the first of the flags that has one.
func CheckAll(flags *pflag.FlagSet) error {
	var err error
	flags.VisitAll(func(flag *pflag.Flag) {
		if err == nil {
			err = Check(flag)
		}
	})
	return err
}
