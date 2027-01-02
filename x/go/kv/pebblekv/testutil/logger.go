// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds helpers for specs that open a Pebble DB.
package testutil

import (
	"fmt"

	"github.com/cockroachdb/pebble/v2"
)

type noopLogger struct{}

var _ pebble.Logger = noopLogger{}

// NewNoopLogger returns a Logger that drops info events. It panics with the message of
// an error or fatal event.
func NewNoopLogger() pebble.Logger { return noopLogger{} }

func (noopLogger) Infof(string, ...any) {}

func (noopLogger) Errorf(format string, args ...any) { panicf(format, args...) }

func (noopLogger) Fatalf(format string, args ...any) { panicf(format, args...) }

func panicf(format string, args ...any) {
	panic("pebble: " + fmt.Sprintf(format, args...))
}
