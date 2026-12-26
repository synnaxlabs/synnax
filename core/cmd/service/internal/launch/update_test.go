// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch_test

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("UpdateArgs", func() {
	It("Should return the command of an update now, and of one that waits", func() {
		Expect(launch.UpdateArgs("0.64.0", false)).
			To(Equal([]string{"update", "0.64.0", "--detached"}))
		Expect(launch.UpdateArgs("0.64.0-rc.1", true)).
			To(Equal([]string{"update", "0.64.0-rc.1", "--detached", "--when-idle"}))
	})

	DescribeTable("Should let no other text reach the command",
		func(to string) {
			for _, whenIdle := range []bool{false, true} {
				args, err := launch.UpdateArgs(to, whenIdle)
				Expect(args).To(BeNil())
				Expect(err).To(MatchError("the version is not one of a release"))
				Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
			}
		},
		Entry("a flag with a file", "--file=/tmp/x"),
		Entry("a short flag", "-h"),
		Entry("a version and a flag", "0.64.0 --file=/tmp/x"),
		Entry("a version in quotes", `"0.64.0"`),
		Entry("a path", `C:\Users\Public\synnax.exe`),
		Entry("a URL", "https://example.com/synnax"),
		Entry("another command", "undo"),
		Entry("two lines", "0.64.0\n--file=/tmp/x"),
		Entry("a zero byte", "0.64.0\x00"),
		Entry("a tag", "v0.64.0"),
		Entry("nothing", ""),
	)
})

var _ = Describe("ResumeArgs", func() {
	It("Should return, with UpdateArgs, each command that the Core starts", func() {
		var contract struct {
			CoreCommands []string `json:"core_commands"`
		}
		// The specs of `synnax update` parse the commands in the same file.
		Expect(json.Unmarshal(
			MustSucceed(os.ReadFile("../../../../testdata/manager/requests.json")),
			&contract,
		)).To(Succeed())
		Expect(contract.CoreCommands).To(Equal([]string{
			strings.Join(MustSucceed(launch.UpdateArgs("0.64.0", false)), " "),
			strings.Join(MustSucceed(launch.UpdateArgs("0.64.0", true)), " "),
			strings.Join(launch.ResumeArgs(false), " "),
			strings.Join(launch.ResumeArgs(true), " "),
		}))
	})
})

var _ = Describe("CancelUpdate", func() {
	BeforeEach(func() {
		// Without it, a fake Core built with coverage prints a warning after its error.
		GinkgoT().Setenv("GOCOVERDIR", GinkgoT().TempDir())
	})

	cancelUpdate := func(ctx context.Context, answer string) error {
		GinkgoHelper()
		GinkgoT().Setenv(fakeCore, answer)
		return launch.CancelUpdate(ctx, MustSucceed(os.Executable()), time.Minute)
	}

	It("Should cancel with the command that a person has for it", func(
		ctx SpecContext,
	) {
		Expect(cancelUpdate(ctx, succeeds)).To(Succeed())
	})

	It("Should go on when the client leaves", func(ctx SpecContext) {
		client, leave := context.WithCancel(ctx)
		leave()
		Expect(cancelUpdate(client, succeeds)).To(Succeed())
	})

	It("Should return the error that the command prints", func(ctx SpecContext) {
		Expect(cancelUpdate(ctx, "Error: no update waits")).
			To(MatchError("no update waits"))
	})

	It("Should name the step when the command prints no error", func(ctx SpecContext) {
		Expect(cancelUpdate(ctx, "a warning")).
			To(MatchError(HavePrefix("failed to cancel the update: ")))
	})

	It("Should end a command that hangs", func(ctx SpecContext) {
		GinkgoT().Setenv(fakeCore, hangs)
		Expect(launch.CancelUpdate(
			ctx, MustSucceed(os.Executable()), 200*time.Millisecond,
		)).To(MatchError("the cancel did not end within 200ms"))
	})

	It("Should return why the command did not start", func(ctx SpecContext) {
		// Without a file extension, Windows looks for the program in other folders.
		missing := filepath.Join(GinkgoT().TempDir(), "synnax.exe")
		Expect(launch.CancelUpdate(ctx, missing, time.Minute)).
			To(MatchError(os.ErrNotExist))
	})
})
