// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package start_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/start"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/unix"
)

var _ = Describe("DisablePermissionBits", func() {
	readMask := func() int {
		mask := unix.Umask(0)
		unix.Umask(mask)
		return mask
	}

	BeforeEach(func() {
		mask := readMask()
		DeferCleanup(func() { unix.Umask(mask) })
	})

	DescribeTable("Should remove every permission of other users",
		func(before, after int) {
			unix.Umask(before)
			start.DisablePermissionBits()
			Expect(readMask()).To(Equal(after))
		},
		Entry("from the usual mask", 0o022, 0o027),
		Entry("from a mask that keeps nothing for other users", 0o007, 0o007),
		Entry("while it keeps the mask of the group", 0o077, 0o077),
	)
})

var _ = Describe("Stop during a start", func() {
	var data, keyFile string
	BeforeEach(func() {
		data = configureCore()
		keyFile = filepath.Join(GinkgoT().TempDir(), "synnax.key")
		Expect(unix.Mkfifo(keyFile, uint32(xfs.UserRW))).To(Succeed())
		viper.Set(start.FlagSecretsKeyFile, keyFile)
	})

	// stopAtKey runs core, stops it while it waits for its secrets key, which it reads
	// once its data is open, and returns the error of its Run.
	stopAtKey := func(ctx context.Context, core *start.Core) error {
		GinkgoHelper()
		errs := runCore(ctx, core)
		// The open returns once the Core reads the named pipe.
		key := MustSucceed(os.OpenFile(filepath.Clean(keyFile), os.O_WRONLY, 0))
		core.Stop()
		MustSucceed(
			key.WriteString(
				base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)),
			),
		)
		Expect(key.Close()).To(Succeed())
		var err error
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(&err))
		Expect(core.Ready()).ToNot(BeClosed())
		return err
	}

	It("Should end the start", func(ctx SpecContext) {
		viper.Set(start.FlagMem, true)
		viper.Set(start.FlagPassword, "synnax-test-password")
		Expect(stopAtKey(ctx, newCore())).To(Succeed())
	})

	It("Should leave a stopped update to the next start, which updates again", func(
		ctx SpecContext,
	) {
		viper.Set(start.FlagMem, false)
		createData(ctx, data)
		Expect(stopAtKey(ctx, newCore(start.CoreConfig{Version: "0.64.0"}))).
			To(MatchError(context.Canceled))
		Expect(fs.ReadFile(os.DirFS(data), "UPDATING")).To(HaveSuffix("\nstopped"))
		Expect(filepath.Join(data, "UPDATE_FAILED")).ToNot(BeAnExistingFile())

		viper.Set(start.FlagSecretsKeyFile, "")
		core := newCore(start.CoreConfig{Version: "0.64.0"})
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		expectData(ctx, data, "0.64.0")
	})
})
