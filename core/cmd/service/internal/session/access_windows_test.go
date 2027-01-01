// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package session_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("Access to the folders of the service", func() {
	// Users can read the folder and its files, and only SYSTEM and administrators can
	// change them. The folder inherits nothing from the one that holds it.
	const (
		folderAccess = `D:P(AI)?\(A;OICI;FA;;;SY\)\(A;OICI;FA;;;BA\)` +
			`\(A;OICI;0x1200a9;;;BU\)$`
		fileAccess = `D:(AI)?\(A;ID;FA;;;SY\)\(A;ID;FA;;;BA\)` +
			`\(A;ID;0x1200a9;;;BU\)$`
	)
	var config, state string
	BeforeEach(func() {
		isolate()
		// Any user can make files in this folder, as in ProgramData.
		data := GinkgoT().TempDir()
		SetDACL(data, "D:(A;OICI;FA;;;WD)")
		config = filepath.Join(data, "Synnax", "config.yaml")
		state = filepath.Join(data, "Synnax", "state")
		Expect(os.Mkdir(filepath.Dir(config), 0o755)).To(Succeed())
		Expect(os.WriteFile(config, []byte(valid), 0o600)).To(Succeed())
		Expect(AllowedSIDs(config)).To(ContainElement(EveryoneSID))
	})
	// start starts a Core that stops before it opens its data.
	start := func(ctx context.Context) {
		GinkgoHelper()
		stopped := make(chan struct{})
		close(stopped)
		Expect(session.Run(ctx, session.Config{
			Path:        config,
			StateDir:    state,
			Stop:        stopped,
			StopTimeout: time.Minute,
			Starting:    func() error { return nil },
			Ready:       func(context.Context) error { return nil },
		})).To(Succeed())
	}
	access := func(path string) string {
		GinkgoHelper()
		return MustSucceed(windows.GetNamedSecurityInfo(
			path,
			windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION,
		)).String()
	}
	// expectAccess checks that a user can read the state, and nothing beside it.
	expectAccess := func() {
		GinkgoHelper()
		Expect(access(state)).To(MatchRegexp(folderAccess))
		Expect(access(filepath.Join(state, "core.json"))).To(MatchRegexp(fileAccess))
		for _, path := range []string{filepath.Dir(config), config} {
			Expect(AllowedSIDs(path)).ToNot(ContainElement(EveryoneSID))
			Expect(access(path)).ToNot(ContainSubstring(";;;BU)"))
		}
		Expect(MustSucceed(installation.ReadState(state)).Phase).
			To(Equal(installation.PhaseStopped))
	}

	It("Should let users read only the state, after each start", func(ctx SpecContext) {
		start(ctx)
		expectAccess()
		start(ctx)
		expectAccess()
	})

	It("Should close the folder before it opens the state", func(ctx SpecContext) {
		DropBackupPrivileges()
		// The folder of another account lets no one make a folder in it until the Core
		// takes it.
		SetDACL(filepath.Dir(config), "D:P(D;;0x4;;;WD)(A;OICI;FA;;;WD)")
		SetOwner(ctx, filepath.Dir(config), LocalSID(windows.WinAccountGuestSid))
		start(ctx)
		expectAccess()
	})

	It("Should finish a change of the access that stopped partway", func(
		ctx SpecContext,
	) {
		start(ctx)
		marker := filepath.Join(filepath.Dir(config), "RESTRICTING")
		Expect(os.WriteFile(marker, nil, 0o600)).To(Succeed())
		start(ctx)
		Expect(marker).ToNot(BeAnExistingFile())
		expectAccess()
	})

	It("Should replace a state folder that a user made first", func(ctx SpecContext) {
		planted := filepath.Join(state, "hold.json")
		Expect(os.Mkdir(state, 0o755)).To(Succeed())
		Expect(os.WriteFile(planted, []byte("{}"), 0o600)).To(Succeed())
		SetOwner(ctx, state, LocalSID(windows.WinAccountGuestSid))
		start(ctx)
		Expect(planted).ToNot(BeAnExistingFile())
		expectAccess()
	})
})
