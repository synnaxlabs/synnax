// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil generates small self-signed certificates for specs that need a
// secure Core.
package testutil

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/testutil"
)

// SmallKeySize to run tests faster.
const SmallKeySize = 1024

func GenerateCerts(fs xfs.FS) {
	ginkgo.GinkgoHelper()
	f := testutil.MustSucceed(cert.NewFactory(cert.FactoryConfig{
		FS:      fs,
		KeySize: 1024,
		Hosts:   []string{"localhost"},
	}))
	gomega.Expect(f.CreateCAPair()).To(gomega.Succeed())
	gomega.Expect(f.CreateNodePair()).To(gomega.Succeed())
}
