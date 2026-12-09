// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package duration adds command line flags that hold a duration as text such as
// "1h 30m", "500ms", or a Go duration such as "1h30m".
package duration

import (
	"strconv"
	"time"

	"github.com/spf13/pflag"
	"github.com/synnaxlabs/x/telem"
)

// Parse reads text that telem.ParseTimeSpan reads, or an integer count of nanoseconds,
// which is how a config file or environment variable gave a duration before. It returns
// zero for empty text, which means the setting is unset.
func Parse(text string) (time.Duration, error) {
	if text == "" {
		return 0, nil
	}
	span, err := telem.ParseTimeSpan(text)
	if err == nil {
		return span.Duration(), nil
	}
	if ns, intErr := strconv.ParseInt(text, 10, 64); intErr == nil {
		return time.Duration(ns), nil
	}
	return 0, err
}

type value time.Duration

var _ pflag.Value = (*value)(nil)

func (v *value) String() string { return telem.TimeSpan(*v).String() }

func (v *value) Set(text string) error {
	d, err := Parse(text)
	*v = value(d)
	return err
}

func (*value) Type() string { return "duration" }

// AddFlag adds a duration flag to flags. Read it with Parse on the flag's string
// value.
func AddFlag(flags *pflag.FlagSet, name string, def time.Duration, usage string) {
	v := value(def)
	flags.Var(&v, name, usage)
}
