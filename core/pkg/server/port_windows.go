// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// isPortInUse reports whether err is the error of a bind to a port that another program
// holds. Windows returns WSAEACCES when that program asked for the port alone.
func isPortInUse(err error) bool {
	return errors.IsAny(err, windows.WSAEADDRINUSE, windows.WSAEACCES)
}

// canBeReserved returns whether err can also mean that the system keeps the port for
// itself, so that no program holds it.
func canBeReserved(err error) bool { return errors.Is(err, windows.WSAEACCES) }
