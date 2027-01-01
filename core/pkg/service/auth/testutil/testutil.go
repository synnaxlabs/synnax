// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides matchers for specs that check errors of the auth service.
package testutil

import (
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
)

// HaveWireType matches an error that reaches a client with the given type, such as
// "sy.auth.invalid_token.session_revoked".
func HaveWireType(expected string) types.GomegaMatcher {
	codec := errors.NewCodec(auth.ErrorProvider())
	return gomega.WithTransform(
		func(err error) string { return codec.Encode(err, false).Type },
		gomega.Equal(expected),
	)
}
