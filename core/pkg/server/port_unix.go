// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package server

import (
	"syscall"

	"github.com/synnaxlabs/x/errors"
)

func isPortInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

// canBeReserved returns whether err can also mean that the system keeps the port for
// itself, so that no program holds it.
func canBeReserved(error) bool { return false }
