// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !darwin

package fs

// ExplainDenied returns err with the setting of macOS that a person must change, when
// the privacy settings kept this program from a file. Only macOS has such settings, so
// it returns err unchanged here.
func ExplainDenied(err error) error { return err }
