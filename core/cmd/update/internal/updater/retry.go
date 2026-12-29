// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package updater

import (
	"fmt"

	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
)

// Retry allows the version that the Core refuses after a failed update again. open runs
// a function on the backups of the data. The state folder then shows the failure no
// more. Retry returns an error when the Core refuses no version.
func (u Updater) Retry(open func(func(*storage.Backups) error) error) (err error) {
	lock, err := u.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	last, err := u.last()
	if err != nil {
		return err
	}
	// The next refusal shows the update again, so the order is safe when Retry stops
	// half way.
	if last != nil && last.Refused {
		if err = u.cfg.Installation.RemoveUpdate(u.cfg.StateDir); err != nil {
			return err
		}
	}
	return open(func(b *storage.Backups) error {
		version, err := b.Retry()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(
			u.cfg.Out,
			"Core %s updates the data again at its next start.\n",
			version,
		)
		return err
	})
}
