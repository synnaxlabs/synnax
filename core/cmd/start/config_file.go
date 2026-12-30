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
	"regexp"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/x/errors"
)

// quoted matches the text from the first quotation mark to the last one.
var quoted = regexp.MustCompile("(?s)['\"`].*['\"`]")

// ReadConfigFile reads the config file of v. The YAML parser quotes the file in some
// errors, and the file can hold a secret, so the error of ReadConfigFile leaves out
// what the parser quotes.
func ReadConfigFile(v *viper.Viper) error {
	err := v.ReadInConfig()
	if _, ok := errors.AsType[viper.ConfigParseError](err); ok {
		return errors.New(quoted.ReplaceAllString(err.Error(), "<removed>"))
	}
	return err
}
