// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	"crypto/fips140"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// fipsOnGODEBUG is the GODEBUG setting that turns on the FIPS mode of Go.
const fipsOnGODEBUG = "fips140=on"

// EnterFIPSMode puts the process in FIPS mode when the FIPS setting in viper is true,
// and does nothing otherwise. Go reads its FIPS mode before main, so on Linux and macOS
// the program starts again in the same process, and EnterFIPSMode returns only an
// error. Call it before the process opens a file or a socket. On Windows, the process
// stays as it is.
//
// It returns a validation error when the setting is not a boolean, and an error when
// the second start is not in FIPS mode.
func EnterFIPSMode() error {
	fips, err := fipsSetting()
	if err != nil || fips == nil || !*fips || fips140.Enabled() {
		return err
	}
	godebug := os.Getenv("GODEBUG")
	if strings.HasSuffix(godebug, fipsOnGODEBUG) {
		return errors.Newf(
			"the Core cannot start with --%s, because the FIPS mode of Go stays off "+
				"with GODEBUG=%s",
			FlagFIPS,
			godebug,
		)
	}
	if godebug != "" {
		godebug += ","
	}
	// The last value of a setting counts.
	return restartProcess("GODEBUG", godebug+fipsOnGODEBUG)
}

// fipsSetting returns the FIPS setting in viper, or nil when nothing sets it.
func fipsSetting() (*bool, error) {
	if !viper.IsSet(FlagFIPS) {
		return nil, nil
	}
	// GetBool reads a value such as "on" as false.
	value := viper.GetString(FlagFIPS)
	fips, err := strconv.ParseBool(value)
	if err != nil {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"--%s must be true or false, not %q",
			FlagFIPS,
			value,
		)
	}
	return &fips, nil
}

// logFIPSMode logs whether a Core with the FIPS setting does its cryptography in FIPS
// mode.
func logFIPSMode(ins alamos.Instrumentation, setting *bool) {
	if setting == nil || !*setting {
		return
	}
	if !fips140.Enabled() {
		ins.L.Warn("the cryptographic module of the Core is not in FIPS mode")
		return
	}
	ins.L.Info(
		"the Core runs in FIPS mode",
		zap.String("module", "Go Cryptographic Module"),
		zap.String("module_version", fips140.Version()),
	)
}
