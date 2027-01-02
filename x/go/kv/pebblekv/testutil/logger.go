// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/cockroachdb/pebble/v2"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/kv/pebblekv"
)

// NewNoopLogger returns a Logger that drops info events. It panics on an error or fatal
// event.
func NewNoopLogger() pebble.Logger {
	return pebblekv.NewLogger(alamos.Instrumentation{})
}
