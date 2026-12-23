// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm_test

import (
	"os"
	"testing"

	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"golang.org/x/sys/windows/svc"
)

// TestMain runs the Core when Windows starts the test binary as a service, so a spec
// can install a real service without a Core binary. The arguments are the name of the
// service, its config file, and its state folder.
func TestMain(m *testing.M) {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		os.Exit(m.Run())
	}
	msgpack.RegisterUUID()
	if err = svc.Run(os.Args[1], scm.Handler{
		Service:    scm.Service{Name: os.Args[1]},
		ConfigPath: os.Args[2],
		StateDir:   os.Args[3],
	}); err != nil {
		os.Exit(1)
	}
}
