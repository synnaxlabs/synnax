// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package updater_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update/internal/updater"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/io/fs/testutil"
)

// holder holds the file at path for a time from the first write.
type holder struct {
	path string
	held bool
}

func (h *holder) Write(p []byte) (int, error) {
	defer GinkgoRecover()
	if !h.held {
		h.held = true
		time.AfterFunc(500*time.Millisecond, Hold(h.path))
	}
	return len(p), nil
}

var _ = Describe("A new binary that another program reads", func() {
	It("Should not fail an update to the installed version", func(ctx SpecContext) {
		h := newHost()
		h.next = h.cfg.Installation.Binary
		staged := h.cfg.Installation.New()
		// The updater prints that the version is installed just before it removes the
		// new binary.
		out := &holder{path: staged}
		h.cfg.Out = out
		Expect(updater.New(h.cfg).File(ctx, h.file(), false)).To(Succeed())
		Expect(out.held).To(BeTrue())
		Expect(staged).ToNot(BeAnExistingFile())
		Expect(h.update()).
			To(HaveValue(HaveField("Phase", installation.UpdatePhaseDone)))
	})
})
