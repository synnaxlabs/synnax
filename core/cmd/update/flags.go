// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package update

import (
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
)

func addFlags(cmd *cobra.Command) {
	instrumentation.AddFlags(cmd)
	start.AddDataFlag(cmd)
}

// withBackups runs f on the backups of the data directory dir, as the owner of dir.
func withBackups(
	ins alamos.Instrumentation,
	dir string,
	f func(*storage.Backups) error,
) error {
	return service.AsOwner(dir, func() error { return openBackups(ins, dir, f) })
}

// withLoggedBackups is withBackups with the instrumentation that the flags set. The
// owner of dir also creates the folder of the log file, which can be in dir.
func withLoggedBackups(dir string, f func(*storage.Backups) error) error {
	return service.AsOwner(dir, func() (err error) {
		ins, closeLog, err := instrumentation.Configure()
		if err != nil {
			return err
		}
		defer func() { err = errors.Combine(err, closeLog()) }()
		return openBackups(ins, dir, f)
	})
}

func openBackups(
	ins alamos.Instrumentation,
	dir string,
	f func(*storage.Backups) error,
) error {
	backups, err := storage.NewBackups(
		storage.BackupsConfig{Instrumentation: ins, Dirname: dir},
	)
	if err != nil {
		return err
	}
	return f(backups)
}
