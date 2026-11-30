// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestEnumeration(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Enumeration Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// createOne creates e through CreateMany and writes the stored enumeration back to e.
func createOne(
	ctx context.Context,
	w enumeration.Writer,
	e *enumeration.Enumeration,
) error {
	created := []enumeration.Enumeration{*e}
	if err := w.CreateMany(ctx, created); err != nil {
		return err
	}
	*e = created[0]
	return nil
}
