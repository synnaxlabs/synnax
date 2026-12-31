// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestScale(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Scale Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// line is a valid curve for a scale whose curve no spec reads.
var line = curve.Curve{Variant: curve.LinearCurve{Slope: 1}}

// createOne creates s through CreateMany and writes the stored scale back to s.
func createOne(
	ctx context.Context,
	w scale.Writer,
	s *scale.Scale,
) error {
	created := []scale.Scale{*s}
	if err := w.CreateMany(ctx, created); err != nil {
		return err
	}
	*s = created[0]
	return nil
}
