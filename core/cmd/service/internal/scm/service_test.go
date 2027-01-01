// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/synnax/pkg/manager/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// held returns a function that keeps the file at path in its place until the function
// that it returns.
func held(path func() string) func(SpecContext) (func(), context.Context) {
	return func(ctx SpecContext) (func(), context.Context) {
		return Hold(path()), ctx
	}
}

var _ = Describe("Service", func() {
	It("Should tell when there is no service", func() {
		missing := scm.Service{Name: "SynnaxCoreSpecMissing"}
		Expect(missing.Start()).To(MatchError(scm.ErrNotInstalled))
		Expect(missing.Stop()).To(MatchError(scm.ErrNotInstalled))
		Expect(missing.Configure()).To(MatchError(scm.ErrNotInstalled))
		Expect(missing.RestartAfterError()).To(MatchError(scm.ErrNotInstalled))
		Expect(missing.Status()).Error().To(MatchError(scm.ErrNotInstalled))
		Expect(missing.Binary()).Error().To(MatchError(scm.ErrNotInstalled))
		Expect(missing.StartType()).Error().To(MatchError(scm.ErrNotInstalled))
		Expect(missing.Off()).To(BeFalse())
		Expect(missing.Look()(nil)).Error().To(MatchError(scm.ErrNotInstalled))
	})

	Describe("Uninstall", func() {
		var (
			service  scm.Service
			inst     installation.Installation
			stateDir string
			cleanUp  func(context.Context) error
			tool     manager.Tool
		)
		BeforeEach(func() {
			dir := GinkgoT().TempDir()
			service = scm.Service{Name: fmt.Sprintf(
				"SynnaxCoreSpecUninstall%d-%d",
				time.Now().UnixNano(),
				GinkgoParallelProcess(),
			)}
			inst = installation.Installation{Binary: filepath.Join(dir, "synnax.exe")}
			stateDir = filepath.Join(dir, "state")
			cleanUp = func(context.Context) error { return nil }
			self := MustSucceed(os.Executable())
			tool = manager.Tool{
				FS: testutil.PackTool(
					"0.64.0",
					MustSucceed(os.ReadFile(filepath.Clean(self))),
				),
				Dir:     filepath.Join(dir, "Manager"),
				Staging: filepath.Join(dir, "Manager.new"),
			}
			Expect(installation.WriteUpdate(stateDir, installation.Update{
				Phase: installation.UpdatePhaseWaiting,
				Step:  installation.UpdateStepDownload,
			})).To(Succeed())
			Expect(installation.WriteMove(
				stateDir,
				installation.Move{Phase: installation.MovePhaseDone},
			)).To(Succeed())
			Expect(os.WriteFile(inst.Waiting(), nil, 0o600)).To(Succeed())
		})
		uninstall := func(ctx context.Context, out io.Writer) error {
			return service.Uninstall(ctx, out, inst, stateDir, cleanUp, tool)
		}

		It("Should tell when there is neither a service nor a tool", func(
			ctx SpecContext,
		) {
			Expect(uninstall(ctx, GinkgoWriter)).To(MatchError(scm.ErrNotInstalled))
			Expect(inst.Waiting()).To(BeAnExistingFile())
		})

		// An uninstall deletes the service first, so each try after it finds none.
		DescribeTable("Should finish an uninstall that failed",
			func(
				ctx SpecContext,
				message string,
				fail func(SpecContext) (repair func(), uninstall context.Context),
			) {
				Expect(tool.Update(ctx)).To(Succeed())
				repair, uninstallCtx := fail(ctx)
				Expect(uninstall(uninstallCtx, GinkgoWriter)).
					To(MatchError(SatisfyAll(
						HavePrefix("the uninstall did not finish. Fix the cause, then "+
							"uninstall again: "),
						ContainSubstring(message),
					)))
				repair()
				Expect(uninstall(ctx, GinkgoWriter)).To(Succeed())
				Expect(tool.Installed()).To(BeFalse())
				Expect(tool.Dir).ToNot(BeADirectory())
				Expect(inst.Waiting()).ToNot(BeAnExistingFile())
				Expect(installation.ReadUpdate(stateDir)).To(BeNil())
				Expect(installation.ReadMove(stateDir)).To(BeNil())
				Expect(uninstall(ctx, GinkgoWriter)).
					To(MatchError(scm.ErrNotInstalled))
			},
			Entry("to remove the last update", "update.json", held(
				func() string { return filepath.Join(stateDir, "update.json") },
			)),
			Entry("to remove the last move", "move.json", held(
				func() string { return filepath.Join(stateDir, "move.json") },
			)),
			Entry("to remove the binary of an update that waits", "synnax.exe.waiting",
				held(func() string { return inst.Waiting() }),
			),
			Entry("to clean up", "the firewall refused",
				func(ctx SpecContext) (func(), context.Context) {
					succeed := cleanUp
					cleanUp = func(context.Context) error {
						return errors.New("the firewall refused")
					}
					return func() { cleanUp = succeed }, ctx
				},
			),
			Entry("to move the tool", "rename", held(
				func() string { return filepath.Join(tool.Dir, "synnax-manager.exe") },
			)),
			Entry("to delete the moved tool", "failed to delete the files of the",
				func(ctx SpecContext) (func(), context.Context) {
					stuck := filepath.Join(tool.Staging, "stuck")
					Expect(os.MkdirAll(tool.Staging, 0o700)).To(Succeed())
					Expect(os.WriteFile(stuck, nil, 0o600)).To(Succeed())
					release := Hold(stuck)
					// The spec does not wait as long as an open tool can need.
					uninstallCtx, cancel := context.WithCancel(ctx)
					go func() {
						defer GinkgoRecover()
						defer cancel()
						Eventually(tool.Dir).WithContext(ctx).
							ShouldNot(BeADirectory())
					}()
					return release, uninstallCtx
				},
			),
		)

		It("Should go on with a warning when the tool cannot start", func(
			ctx SpecContext,
		) {
			Expect(tool.Update(ctx)).To(Succeed())
			GinkgoT().Setenv(envRefuse, "yes")
			out := gbytes.NewBuffer()
			Expect(uninstall(ctx, out)).To(Succeed())
			Expect(out).
				To(gbytes.Say("Warning: .* did not unregister itself: .*no rights"))
			Expect(tool.Installed()).To(BeFalse())
			Expect(tool.Dir).ToNot(BeADirectory())
		})

		It("Should only warn about a record of a hold", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			record := filepath.Join(stateDir, "hold.json")
			Expect(os.WriteFile(record, nil, 0o600)).To(Succeed())
			Hold(record)
			out := gbytes.NewBuffer()
			Expect(uninstall(ctx, out)).To(Succeed())
			Expect(out).To(gbytes.Say("the record of a hold is still there: remove "))
			Expect(tool.Installed()).To(BeFalse())
		})

		Describe("The clean-up", func() {
			BeforeEach(func(ctx SpecContext) {
				if !windows.GetCurrentProcessToken().IsElevated() {
					Skip("only an administrator can install a service")
				}
				Expect(tool.Update(ctx)).To(Succeed())
				Expect(service.Install(
					MustSucceed(os.Executable()),
					installation.StartTypeManual,
				)).To(Succeed())
			})

			It("Should come after the service and before the tool", func(
				ctx SpecContext,
			) {
				calls := 0
				cleanUp = func(context.Context) error {
					GinkgoHelper()
					calls++
					Expect(service.Binary()).Error().
						To(MatchError(scm.ErrNotInstalled))
					Expect(tool.Installed()).To(BeTrue())
					return nil
				}
				Expect(uninstall(ctx, GinkgoWriter)).To(Succeed())
				Expect(calls).To(Equal(1))
			})

			It("Should not come while the service stays", func(ctx SpecContext) {
				services := MustSucceed(mgr.Connect())
				DeferCleanup(services.Disconnect)
				open := MustSucceed(services.OpenService(service.Name))
				DeferClose(open)
				protect := func(sddl string) {
					GinkgoHelper()
					descriptor := MustSucceed(
						windows.SecurityDescriptorFromString(sddl),
					)
					dacl, _ := MustSucceed2(descriptor.DACL())
					Expect(windows.SetSecurityInfo(
						open.Handle,
						windows.SE_SERVICE,
						windows.DACL_SECURITY_INFORMATION,
						nil, nil, dacl, nil,
					)).To(Succeed())
				}
				// Administrators have each right. The first rule keeps everyone from
				// deleting the service.
				const administrators = "(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)"
				protect("D:(D;;SD;;;WD)" + administrators)
				calls := 0
				cleanUp = func(context.Context) error {
					calls++
					return nil
				}
				Expect(uninstall(ctx, GinkgoWriter)).
					To(MatchError(windows.ERROR_ACCESS_DENIED))
				Expect(calls).To(BeZero())
				Expect(tool.Installed()).To(BeTrue())
				protect("D:" + administrators)
				Expect(uninstall(ctx, GinkgoWriter)).To(Succeed())
				Expect(calls).To(Equal(1))
			})
		})

		It("Should finish while Windows still has the deleted service", func(
			ctx SpecContext,
		) {
			if !windows.GetCurrentProcessToken().IsElevated() {
				Skip("only an administrator can install a service")
			}
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(service.Install(
				MustSucceed(os.Executable()),
				installation.StartTypeManual,
			)).To(Succeed())
			// Windows keeps a deleted service while a program has it open, or it runs.
			services := MustSucceed(mgr.Connect())
			open := MustSucceed(services.OpenService(service.Name))
			release := Hold(filepath.Join(tool.Dir, "synnax-manager.exe"))
			Expect(uninstall(ctx, GinkgoWriter)).
				To(MatchError(ContainSubstring("rename")))
			release()
			Expect(service.Binary()).ToNot(BeEmpty())
			Expect(uninstall(ctx, GinkgoWriter)).To(Succeed())
			Expect(tool.Installed()).To(BeFalse())
			Expect(open.Close()).To(Succeed())
			Expect(services.Disconnect()).To(Succeed())
			Eventually(func(g Gomega) {
				g.Expect(service.Binary()).Error().
					To(MatchError(scm.ErrNotInstalled))
			}).Should(Succeed())
		})
	})

	// These specs install a real service with its own name, which runs a Core with no
	// data on a free port.
	Describe("An installed service", func() {
		const startTimeout = 2 * time.Minute
		var (
			service  scm.Service
			config   string
			stateDir string
			exe      string
		)
		BeforeEach(func() {
			if !windows.GetCurrentProcessToken().IsElevated() {
				Skip("only an administrator can install a service")
			}
			dir := GinkgoT().TempDir()
			config = filepath.Join(dir, "config.yaml")
			stateDir = filepath.Join(dir, "state")
			exe = MustSucceed(os.Executable())
			service = scm.Service{Name: fmt.Sprintf(
				"SynnaxCoreSpec%d-%d",
				time.Now().UnixNano(),
				GinkgoParallelProcess(),
			)}
			Expect(service.Install(
				exe,
				installation.StartTypeManual,
				service.Name,
				config,
				stateDir,
			)).To(Succeed())
			// Ginkgo calls the last one first, and each one also after a failure.
			DeferCleanup(func(ctx SpecContext) error {
				return service.Uninstall(
					ctx,
					GinkgoWriter,
					installation.Installation{Binary: filepath.Join(dir, "synnax.exe")},
					stateDir,
					func(context.Context) error { return nil },
					manager.Tool{FS: fstest.MapFS{}},
				)
			})
			DeferCleanup(service.Stop)
			// Windows starts no disabled service again after an error.
			DeferCleanup(service.TurnOff)
		})
		writeConfig := func(content string) {
			GinkgoHelper()
			Expect(os.WriteFile(config, []byte(content), 0o600)).To(Succeed())
		}
		start := func(ctx SpecContext) error {
			return launch.Launch(ctx, GinkgoWriter, launch.Config{
				Dir:   stateDir,
				Gate:  service,
				Start: service.Start,
				Look:  service.Look(),
			})
		}
		withHandle := func(f func(*mgr.Service)) {
			GinkgoHelper()
			manager := MustSucceed(mgr.Connect())
			defer func() { Expect(manager.Disconnect()).To(Succeed()) }()
			handle := MustSucceed(manager.OpenService(service.Name))
			defer func() { Expect(handle.Close()).To(Succeed()) }()
			f(handle)
		}
		failureFlag := func() (on bool) {
			GinkgoHelper()
			withHandle(func(handle *mgr.Service) {
				on = MustSucceed(handle.RecoveryActionsOnNonCrashFailures())
			})
			return on
		}
		setFailureFlag := func(on bool) {
			GinkgoHelper()
			withHandle(func(handle *mgr.Service) {
				Expect(handle.SetRecoveryActionsOnNonCrashFailures(on)).To(Succeed())
			})
			Expect(failureFlag()).To(Equal(on))
		}

		It("Should start, serve, and stop with no error", func(ctx SpecContext) {
			writeConfig(validConfig)
			Expect(service.Status()).To(Equal(scm.Status{State: "Stopped"}))
			Expect(start(ctx)).To(Succeed())
			status := MustSucceed(service.Status())
			Expect(status.State).To(Equal("Running"))
			state := MustSucceed(installation.ReadState(stateDir))
			Expect(state.Process).To(Equal(status.Process))
			Expect(state.Live()).To(BeTrue())
			Expect(service.Stop()).To(Succeed())
			Expect(service.Status()).To(Equal(scm.Status{State: "Stopped"}))
			Expect(service.Stop()).To(Succeed())
		}, SpecTimeout(startTimeout))

		It("Should ask the Core for a restart", func(ctx SpecContext) {
			writeConfig(validConfig)
			Expect(start(ctx)).To(Succeed())
			asked := filepath.Join(filepath.Dir(config), restartFile)
			Expect(service.RequestRestart()).To(Succeed())
			Eventually(asked).WithContext(ctx).Should(BeAnExistingFile())
			Expect(service.Status()).To(HaveField("State", "Running"))
		}, SpecTimeout(startTimeout))

		It("Should start a stopped Core for a restart", func(ctx SpecContext) {
			writeConfig(validConfig)
			Expect(service.RequestRestart()).To(Succeed())
			Eventually(service.Status).WithContext(ctx).
				Should(HaveField("State", "Running"))
		}, SpecTimeout(startTimeout))

		It("Should stop while it starts", func() {
			writeConfig(validConfig)
			Expect(service.Start()).To(Succeed())
			Expect(service.Stop()).To(Succeed())
			Expect(service.Status()).To(Equal(scm.Status{State: "Stopped"}))
		})

		It("Should keep the path of its program", func() {
			Expect(service.Binary()).To(BeEquivalentTo(exe))
		})

		DescribeTable("Should turn the restart after an error on again",
			func(turnOn func(scm.Service) error) {
				Expect(failureFlag()).To(BeTrue())
				setFailureFlag(false)
				Expect(turnOn(service)).To(Succeed())
				Expect(failureFlag()).To(BeTrue())
			},
			Entry("alone", scm.Service.RestartAfterError),
			Entry("with the rights of users", scm.Service.Configure),
		)

		Describe("The rights of users", func() {
			// usual is what Windows gives to users who are logged in, for a new
			// service.
			const usual = windows.SERVICE_QUERY_CONFIG | windows.SERVICE_QUERY_STATUS |
				windows.SERVICE_ENUMERATE_DEPENDENTS | windows.SERVICE_INTERROGATE |
				windows.SERVICE_USER_DEFINED_CONTROL | windows.READ_CONTROL
			var handle windows.Handle
			BeforeEach(func() {
				manager := MustSucceed(mgr.Connect())
				DeferCleanup(manager.Disconnect)
				opened := MustSucceed(manager.OpenService(service.Name))
				DeferClose(opened)
				handle = opened.Handle
			})
			read := func() *windows.SECURITY_DESCRIPTOR {
				GinkgoHelper()
				return MustSucceed(windows.GetSecurityInfo(
					handle,
					windows.SE_SERVICE,
					windows.DACL_SECURITY_INFORMATION,
				))
			}
			set := func(mode windows.ACCESS_MODE, access windows.ACCESS_MASK) {
				GinkgoHelper()
				users := MustSucceed(windows.CreateWellKnownSid(
					windows.WinInteractiveSid,
				))
				old, _ := MustSucceed2(read().DACL())
				acl := MustSucceed(windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
					AccessPermissions: access,
					AccessMode:        mode,
					Trustee: windows.TRUSTEE{
						TrusteeForm:  windows.TRUSTEE_IS_SID,
						TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
						TrusteeValue: windows.TrusteeValueFromSID(users),
					},
				}}, old))
				Expect(windows.SetSecurityInfo(
					handle,
					windows.SE_SERVICE,
					windows.DACL_SECURITY_INFORMATION,
					nil,
					nil,
					acl,
					nil,
				)).To(Succeed())
			}

			It("Should add the start, and no other right", func() {
				set(windows.SET_ACCESS, usual)
				before := read().String()
				Expect(before).To(ContainSubstring("(A;;CCLCSWLOCRRC;;;IU)"))
				Expect(service.Configure()).To(Succeed())
				Expect(read().String()).To(Equal(strings.Replace(
					before,
					"(A;;CCLCSWLOCRRC;;;IU)",
					"(A;;CCLCSWRPLOCRRC;;;IU)",
					1,
				)))
			})

			It("Should change nothing when users have the right", func() {
				before := read().String()
				Expect(before).To(ContainSubstring("(A;;CCLCSWRPLOCRRC;;;IU)"))
				Expect(service.Configure()).To(Succeed())
				Expect(read().String()).To(Equal(before))
			})

			It("Should keep what an administrator denied", func() {
				set(windows.SET_ACCESS, usual)
				set(windows.DENY_ACCESS, windows.SERVICE_START)
				before := read().String()
				Expect(before).To(ContainSubstring("(D;;RP;;;IU)"))
				Expect(service.Configure()).To(Succeed())
				Expect(read().String()).To(Equal(before))
			})
		})

		// expectRestart starts the Core while its port is in use, frees the port, and
		// waits until Windows starts the Core again.
		expectRestart := func(ctx SpecContext) {
			GinkgoHelper()
			held := MustSucceed(net.ListenTCP("tcp", nil))
			addr, ok := held.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			writeConfig(fmt.Sprintf(
				"listen: 127.0.0.1:%d\ninsecure: true\nno-driver: true\nmem: true\n"+
					"password: synnax-test-password\n",
				addr.Port,
			))
			err := start(ctx)
			Expect(held.Close()).To(Succeed())
			Expect(err).To(MatchError(ContainSubstring(
				"the Core did not start: port %d is in use by",
				addr.Port,
			)))
			Eventually(func() (string, error) {
				status, err := service.Status()
				return status.State, err
			}).WithContext(ctx).Should(Equal("Running"))
		}

		It("Should return the cause of an error and start the Core again", func(
			ctx SpecContext,
		) {
			expectRestart(ctx)
		}, SpecTimeout(startTimeout))

		// An older version installed the service without the failure flag.
		It("Should start again after an error before the Core ever served", func(
			ctx SpecContext,
		) {
			setFailureFlag(false)
			expectRestart(ctx)
			Expect(failureFlag()).To(BeTrue())
		}, SpecTimeout(startTimeout))

		It("Should not start again with a config that a person must fix", func(
			ctx SpecContext,
		) {
			writeConfig("listen: [\n")
			Expect(start(ctx)).To(MatchError(
				ContainSubstring("failed to read service configuration"),
			))
			Consistently(service.Status).WithTimeout(10 * time.Second).
				Should(Equal(scm.Status{State: "Stopped"}))
		}, SpecTimeout(startTimeout))

		DescribeTable(
			"Hold",
			func(ctx SpecContext, t installation.StartType) {
				writeConfig(validConfig)
				Expect(service.TurnOn(t)).To(Succeed())
				Expect(service.StartType()).To(Equal(t))
				Expect(service.Off()).To(BeFalse())
				Expect(launch.Hold(stateDir, "ana", service)).To(Succeed())
				Expect(service.Off()).To(BeTrue())
				Expect(service.Start()).To(MatchError(windows.ERROR_SERVICE_DISABLED))
				Expect(service.StartType()).To(Equal(installation.StartTypeManual))
				Expect(start(ctx)).To(Succeed())
				Expect(service.Off()).To(BeFalse())
				Expect(service.StartType()).To(Equal(t))
			},
			Entry(
				"automatic",
				installation.StartTypeAutomatic,
				SpecTimeout(startTimeout),
			),
			Entry("delayed", installation.StartTypeDelayed, SpecTimeout(startTimeout)),
			Entry("manual", installation.StartTypeManual, SpecTimeout(startTimeout)),
		)

		It("Should end a hold while another program has its record open", func(
			ctx SpecContext,
		) {
			writeConfig(validConfig)
			Expect(launch.Hold(stateDir, "ana", service)).To(Succeed())
			record := MustSucceed(windows.CreateFile(
				MustSucceed(windows.UTF16PtrFromString(
					filepath.Join(stateDir, "hold.json"),
				)),
				windows.GENERIC_READ,
				windows.FILE_SHARE_READ,
				nil,
				windows.OPEN_EXISTING,
				0,
				0,
			))
			DeferCleanup(windows.CloseHandle, record)
			Expect(start(ctx)).To(Succeed())
			Expect(installation.ReadHold(stateDir)).ToNot(BeNil())
			Expect(launch.CheckHold(stateDir, service)).To(Succeed())
			Expect(service.Stop()).To(Succeed())
		}, SpecTimeout(startTimeout))

		It("Should say that a person disabled the service", func(ctx SpecContext) {
			Expect(service.TurnOff()).To(Succeed())
			Expect(launch.Held(stateDir, service)).To(BeNil())
			Expect(start(ctx)).
				To(MatchError(HavePrefix("the Core service is disabled")))
			Expect(service.Off()).To(BeTrue())
		}, SpecTimeout(startTimeout))
	})
})
