// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds version 0 of the stored MQTT broker format, the current one.
package v0

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var sparkplugID = regexp.MustCompile("^[^/+#\x00]+$")

// ValidateWrite returns the error of Validate. It also refuses a keep alive of a
// fraction of a second, a client ID that holds NUL, and a Sparkplug group that cannot
// be
// a topic level or repeats another. Each error wraps validate.ErrValidation. Writes
// check it, so stored brokers that break it stay readable.
func (b Broker) ValidateWrite() error {
	if err := b.Validate(); err != nil {
		return err
	}
	v := validate.New()
	v.Ternary(
		"keep_alive",
		b.KeepAlive%telem.Second != 0,
		"must be a whole number of seconds",
	)
	v.Ternary(
		"client_id",
		b.ClientID != nil && strings.ContainsRune(*b.ClientID, 0),
		"must not hold NUL",
	)
	groups := make(set.Set[string], len(b.Sparkplug.Groups))
	for i, g := range b.Sparkplug.Groups {
		path := "sparkplug.groups." + strconv.Itoa(i)
		v.Ternaryf(
			path,
			!sparkplugID.MatchString(g),
			"%q must not be empty or hold /, +, #, or NUL",
			g,
		)
		v.Ternaryf(path, groups.Contains(g), "duplicates the group %q", g)
		groups.Add(g)
	}
	return v.Error()
}
