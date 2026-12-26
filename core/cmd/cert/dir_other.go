// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package cert

import "github.com/synnaxlabs/synnax/pkg/security/cert"

func defaultDir() string { return cert.DefaultLoaderConfig.CertsDir }

// CheckDir returns an error when the certificates of cfg are still in a folder that an
// older version used by default. Only Windows has such a folder.
func CheckDir(cert.LoaderConfig) error { return nil }
