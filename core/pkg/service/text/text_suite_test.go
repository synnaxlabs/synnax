// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestText(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Text Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// createOne creates s through CreateMany and writes the stored text style back to s.
func createOne(
	ctx context.Context,
	w text.Writer,
	s *text.Style,
) error {
	created := []text.Style{*s}
	if err := w.CreateMany(ctx, created); err != nil {
		return err
	}
	*s = created[0]
	return nil
}
