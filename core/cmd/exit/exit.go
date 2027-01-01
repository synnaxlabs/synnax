// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package exit sorts the error that ends the synnax command: into its exit code, and
// into the cause that an installed Core reports.
package exit

import (
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

const (
	// Failure is the code of an error that a later start can get past.
	Failure = 1
	// DataRefused is the code of a Core that refuses its data until a person acts. It
	// is the BSD code for a data format error.
	DataRefused = 65
	// Unavailable is the code of a Core whose embedded Driver cannot load on this
	// system, so a restart fails the same way. It is the BSD code for an unavailable
	// service.
	Unavailable = 69
	// DataLocked is the code of a Core whose data directory another process holds. It
	// is the BSD code for a temporary failure: a start after that process exits works.
	DataLocked = 75
	// Config is the code of a flag or config value that a person must fix. It is the
	// BSD code for a configuration error.
	Config = 78
)

// Code returns the exit code for err, or 0 when err is nil.
func Code(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, storage.ErrRefused):
		return DataRefused
	case errors.Is(err, driver.ErrNotLoaded):
		return Unavailable
	case errors.Is(err, storage.ErrLocked):
		return DataLocked
	case errors.Is(err, validate.ErrValidation):
		return Config
	default:
		return Failure
	}
}

// Cause returns why the Core stopped with err, or nil when err is nil.
func Cause(err error) *installation.Cause {
	if err == nil {
		return nil
	}
	return &installation.Cause{Variant: causeVariant(err)}
}

func causeVariant(err error) installation.CauseVariant {
	base := installation.BaseCause{Message: err.Error()}
	if inUse, ok := errors.AsType[*server.PortInUseError](err); ok {
		cause := installation.PortInUseCause{BaseCause: base, Port: inUse.Port}
		if inUse.Program != "" {
			cause.Program = &inUse.Program
		}
		return cause
	}
	switch {
	case xfs.IsDiskFull(err):
		return installation.DiskFullCause{BaseCause: base}
	case errors.Is(err, storage.ErrRefused):
		return installation.DataRefusedCause{BaseCause: base}
	case errors.Is(err, installation.ErrDataMissing):
		return installation.DataMissingCause{BaseCause: base}
	case errors.Is(err, driver.ErrNotLoaded):
		return installation.DriverUnavailableCause{BaseCause: base}
	case errors.Is(err, storage.ErrLocked):
		return installation.DataLockedCause{BaseCause: base}
	// The Core also marks some bad certificates as a config that a person must fix.
	case errors.Is(err, cert.ErrInvalid):
		return installation.CertificateInvalidCause{BaseCause: base}
	case errors.Is(err, validate.ErrValidation):
		return installation.ConfigInvalidCause{BaseCause: base}
	default:
		return installation.OtherCause{BaseCause: base}
	}
}
