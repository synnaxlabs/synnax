// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package older_test

import (
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// interruptWindow does the work of older.InterruptCommand, and ends this process, when
// that is what started it.
func interruptWindow() {
	if len(os.Args) != 4 || os.Args[2] != older.InterruptCommand {
		return
	}
	id, err := strconv.ParseUint(os.Args[3], 10, 32)
	if err == nil {
		err = older.InterruptWindow(uint32(id))
	}
	if err != nil {
		log.SetFlags(0)
		log.Fatal(err)
	}
	os.Exit(0)
}

var setCtrlHandler = windows.NewLazySystemDLL("kernel32.dll").
	NewProc("SetConsoleCtrlHandler")

// openWindow gives cmd a window of its own, in which Ctrl+C stops it.
func openWindow(cmd *exec.Cmd) {
	GinkgoHelper()
	// A program ignores Ctrl+C when its parent does, as each program that SSH starts.
	if ok, _, err := setCtrlHandler.Call(0, 0); ok == 0 {
		Fail(err.Error())
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true,
	}
}

// The test process has a window of its own, so each spec calls InterruptWindow through
// Interrupt.
var _ = Describe("InterruptWindow", func() {
	It("Should not reach a Core without a window", func() {
		cmd := exec.Command("ping", "-n", "60", "127.0.0.1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		Expect(cmd.Start()).To(Succeed())
		DeferCleanup(func() {
			Expect(cmd.Process.Kill()).To(Succeed())
			Expect(cmd.Wait()).To(MatchError(ContainSubstring("exit status 1")))
		})
		Expect(older.Interrupt(uint32(cmd.Process.Pid))).
			To(MatchError(ContainSubstring("has no window that this user can reach")))
	})

	It("Should do nothing for a Core that is gone", func() {
		cmd := exec.Command("cmd", "/c", "exit")
		openWindow(cmd)
		// The handle in cmd keeps the ID of the process from another one.
		Expect(cmd.Start()).To(Succeed())
		Eventually(func() (bool, error) {
			return process.PidExists(int32(cmd.Process.Pid))
		}).Should(BeFalse())
		Expect(older.Interrupt(uint32(cmd.Process.Pid))).To(Succeed())
		Expect(cmd.Wait()).To(Succeed())
	})

	It("Should not stop another program in the window of the Core", func(
		ctx SpecContext,
	) {
		cmd := exec.Command(
			"cmd", "/c", "start /b ping -n 60 127.0.0.1 & ping -n 60 127.0.0.1",
		)
		openWindow(cmd)
		Expect(cmd.Start()).To(Succeed())
		shell := MustSucceed(process.NewProcess(int32(cmd.Process.Pid)))
		var programs []*process.Process
		Eventually(func(g Gomega) {
			children, err := shell.ChildrenWithContext(ctx)
			g.Expect(err).ToNot(HaveOccurred())
			programs = lo.Filter(children, func(p *process.Process, _ int) bool {
				name, err := p.Name()
				return err == nil && strings.EqualFold(name, "ping.exe")
			})
			g.Expect(programs).To(HaveLen(2))
		}).Should(Succeed())
		DeferCleanup(func() {
			for _, p := range programs {
				Expect(p.Kill()).To(Succeed())
			}
			Expect(cmd.Wait()).To(MatchError(ContainSubstring("exit status 1")))
		})
		Expect(older.Interrupt(uint32(programs[0].Pid))).To(MatchError(
			MatchRegexp("(?i)ping.exe runs in the window of the older Core"),
		))
		Expect(programs[1].IsRunning()).To(BeTrue())
	})

	It("Should return nil for a process that is gone", func() {
		cmd := exec.Command("cmd", "/c", "exit")
		Expect(cmd.Run()).To(Succeed())
		Expect(older.Interrupt(uint32(cmd.Process.Pid))).To(Succeed())
	})
})
