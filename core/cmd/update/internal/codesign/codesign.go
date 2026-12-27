// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package codesign checks that Synnax signed a Core binary for this operating system.
// The check needs no network, so it also works for a file on a computer that has none.
// It trusts nothing that a user can change without the rights of an administrator.
package codesign

import "context"

// Check returns an error unless the binary at path has a code signature of Synnax that
// this operating system trusts. It does not execute the binary. The caller must own the
// binary, so that nobody can change it after the check.
func Check(ctx context.Context, path string) error { return check(ctx, path) }
