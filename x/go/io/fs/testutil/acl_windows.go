// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"os"
	"os/exec"
	"unsafe"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// EveryoneSID is the SID of the group that holds every account.
const EveryoneSID = "S-1-1-0"

// SetDACL replaces the own access entries of the file or folder at path with the
// entries in sddl. The entries that it inherits stay.
func SetDACL(path, sddl string) {
	ginkgo.GinkgoHelper()
	sd := testutil.MustSucceed(windows.SecurityDescriptorFromString(sddl))
	dacl, _ := testutil.MustSucceed2(sd.DACL())
	gomega.Expect(windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)).To(gomega.Succeed())
}

// LinkDir makes a link at path that leads to the folder target, and removes it when the
// spec ends. It needs no rights that a normal user lacks.
func LinkDir(ctx context.Context, path, target string) {
	ginkgo.GinkgoHelper()
	gomega.Expect(
		exec.CommandContext(ctx, "cmd", "/c", "mklink", "/J", path, target).Run(),
	).To(gomega.Succeed())
	ginkgo.DeferCleanup(os.Remove, path)
}

// AllowedSIDs returns the SID of each entry that gives access to the file or folder at
// path. It fails the spec when an entry is not one that gives access.
func AllowedSIDs(path string) []string {
	ginkgo.GinkgoHelper()
	sd := testutil.MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	))
	dacl, _ := testutil.MustSucceed2(sd.DACL())
	sids := make([]string, dacl.AceCount)
	for i := range sids {
		var ace *windows.ACCESS_ALLOWED_ACE
		gomega.Expect(windows.GetAce(dacl, uint32(i), &ace)).To(gomega.Succeed())
		gomega.Expect(ace.Header.AceType).
			To(gomega.BeEquivalentTo(windows.ACCESS_ALLOWED_ACE_TYPE))
		sids[i] = (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
	}
	return sids
}
