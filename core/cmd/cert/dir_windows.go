// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert

import (
	"os"
	"path/filepath"

	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// oldDir was the default certificates folder up to 0.62, on the current drive.
const oldDir = "/usr/local/synnax/certs"

// defaultDir returns a folder that only the user of the process and administrators can
// open. It is relative, as the default data folder is, for a user with no such folder.
func defaultDir() string {
	local, err := os.UserCacheDir()
	if err != nil {
		return "synnax-certs"
	}
	return filepath.Join(local, "Synnax", "certs")
}

// CheckDir returns validate.ErrValidation when cfg uses the default folder, which holds
// none of its certificates, and the default folder up to 0.62 holds one.
func CheckDir(cfg cert.LoaderConfig) error {
	if cfg.CertsDir != defaultDir() || holdsCerts(cfg.CertsDir, cfg) ||
		!holdsCerts(oldDir, cfg) {
		return nil
	}
	old, err := filepath.Abs(oldDir)
	if err != nil {
		return err
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"Synnax no longer keeps certificates in %s by default. To use the files in it, "+
			"move them to %s. To make new certificates, delete them",
		old,
		cfg.CertsDir,
	)
}

// holdsCerts returns true when dir holds one of the files that cfg names.
func holdsCerts(dir string, cfg cert.LoaderConfig) bool {
	for _, name := range []string{
		cfg.CACertPath, cfg.CAKeyPath, cfg.NodeCertPath, cfg.NodeKeyPath,
	} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}
