// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

var _ = Describe("StateDir", func() {
	It("Should be the folder that the management tool reads", func() {
		var contract struct {
			MacOS struct {
				StateFolder string `json:"state_folder"`
			} `json:"macos"`
		}
		Expect(json.Unmarshal(readSample("requests.json"), &contract)).To(Succeed())
		Expect(installation.StateDir()).To(Equal(contract.MacOS.StateFolder))
	})
})
