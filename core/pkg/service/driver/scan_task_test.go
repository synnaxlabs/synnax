// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// mapScanner is a driver.Scanner whose check results a spec sets per device.
type mapScanner struct {
	mu sync.Mutex
	// unreachable holds the check error of each device that is not reachable.
	unreachable map[device.Key]error
	checks      map[device.Key]int
	// delay is the time that each check takes. A spec sets it before the task starts.
	delay time.Duration
	// started, when not nil, receives a value as each check starts, if it has room. A
	// spec sets it before the task starts.
	started chan struct{}
	// release ends one wait command.
	release chan struct{}
	// waiting and peak count the wait commands that run now and at most.
	waiting, peak atomic.Int32
}

func newMapScanner() *mapScanner {
	return &mapScanner{
		unreachable: make(map[device.Key]error),
		checks:      make(map[device.Key]int),
		release:     make(chan struct{}),
	}
}

func (s *mapScanner) setUnreachable(key device.Key, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.unreachable, key)
		return
	}
	s.unreachable[key] = err
}

func (s *mapScanner) checkCount(key device.Key) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checks[key]
}

func (s *mapScanner) Check(ctx context.Context, dev device.Device) error {
	if s.started != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	if s.delay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.delay):
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checks[dev.Key]++
	return s.unreachable[dev.Key]
}

func (s *mapScanner) Exec(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	switch cmd.Type {
	case "test_connection":
		return msgpack.EncodedJSON{"latency_ms": 4.0}, nil
	case "browse":
		return nil, errors.New("broker refused the subscription")
	case "test":
		return nil, driver.Failure{
			Message:     "Authentication failed",
			Description: "Check the username and the password.",
		}
	case "huge":
		return msgpack.EncodedJSON{"payload": strings.Repeat("x", 2<<20)}, nil
	case "wait":
		n := s.waiting.Add(1)
		defer s.waiting.Add(-1)
		if n > s.peak.Load() {
			s.peak.Store(n)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.release:
			return msgpack.EncodedJSON{"waited": true}, nil
		}
	}
	return nil, driver.ErrUnsupportedCommand
}

var _ = Describe("Fit", func() {
	It("Should keep every item that fits", func() {
		kept, truncated := MustSucceed2(driver.Fit(nil, [][]string{{"a", "b"}, {"c"}}))
		Expect(kept).To(Equal([][]string{{"a", "b"}, {"c"}}))
		Expect(truncated).To(BeFalse())
	})

	It("Should take one item of each list in turn", func() {
		item := strings.Repeat("x", 300<<10)
		kept, truncated := MustSucceed2(driver.Fit(nil, [][]string{
			{item + "a", item + "b", item + "c"},
			{item + "d"},
		}))
		Expect(kept).To(Equal([][]string{{item + "a", item + "b"}, {item + "d"}}))
		Expect(truncated).To(BeTrue())
	})

	It("Should keep the items of a list up to the first that does not fit", func() {
		item := strings.Repeat("x", 600<<10)
		kept, truncated := MustSucceed2(
			driver.Fit(nil, [][]string{{item + "a", item + "b", "c"}}),
		)
		Expect(kept).To(Equal([][]string{{item + "a"}}))
		Expect(truncated).To(BeTrue())
	})

	It("Should leave room for the rest of the answer", func() {
		item := strings.Repeat("x", 300<<10)
		rest := map[string]string{"shapes": strings.Repeat("y", 600<<10)}
		kept, truncated := MustSucceed2(
			driver.Fit(rest, [][]string{{item + "a", item + "b"}}),
		)
		Expect(kept).To(Equal([][]string{{item + "a"}}))
		Expect(truncated).To(BeTrue())
	})
})

var _ = Describe("ScanTask", func() {
	var (
		t            task.Task
		scanner      *mapScanner
		rackKey      rack.Key
		deviceMake   string
		checkTimeout time.Duration
	)

	BeforeEach(func(ctx SpecContext) {
		r := rack.Rack{Name: "scan-task-rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackService.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		rackKey = r.Key
		deviceMake = "make-" + uuid.New().String()
		t = task.Task{
			Key:  uuid.New(),
			Name: "scan-task-test",
			Type: "mock",
			Rack: rackKey,
		}
		createTask(ctx, t)
		scanner = newMapScanner()
		checkTimeout = 0
	})

	open := func(interval time.Duration) *driver.ScanTask {
		GinkgoHelper()
		st := MustSucceed(driver.NewScanTask(deviceScanTaskConfig{
			Channel:            channelSvc,
			Scanner:            scanner,
			DB:                 db,
			Status:             statusSvc,
			Resources:          newDeviceResources(db, deviceSvc, deviceMake, rackKey),
			ReachableMessage:   "Broker connected",
			UnreachableMessage: "Failed to reach broker",
			Task:               t,
			Interval:           interval,
			CheckTimeout:       checkTimeout,
		}))
		DeferCleanup(func() { Expect(st.Stop()).To(Succeed()) })
		StartRun(st.Run)
		return st
	}

	// writeDevice writes dev and its status in one transaction, as the API does. The
	// status takes the name and rack of dev, and starts as unknown.
	writeDevice := func(ctx context.Context, dev device.Device) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.NewCreate[device.Key, device.Device]().
				Entry(&dev).
				Exec(ctx, tx); err != nil {
				return err
			}
			stat := device.Status{
				Owner:   new(dev.ResourceID()),
				Time:    telem.Now(),
				Variant: status.VariantDisabled,
				Message: "Device status unknown",
			}
			err := statusSvc.NewRetrieve[device.StatusDetails]().
				Where(status.MatchOwners[device.StatusDetails](dev.ResourceID())).
				Entry(&stat).
				Exec(ctx, tx)
			if err := errors.Skip(err, query.ErrNotFound); err != nil {
				return err
			}
			stat.Name = dev.Name
			stat.Details.Rack = dev.Rack
			return statusSvc.NewWriter(tx).Set(ctx, &stat)
		})).To(Succeed())
	}

	createDevice := func(ctx context.Context, deviceMake string) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:      uuid.New().String(),
			Rack:     rackKey,
			Location: "localhost:1883",
			Name:     "Broker",
			Make:     deviceMake,
			Model:    "broker",
		}
		writeDevice(ctx, dev)
		return dev
	}

	deviceStatus := func(ctx context.Context, dev device.Device) device.Status {
		GinkgoHelper()
		return retrieveStatus[device.StatusDetails](ctx, dev.ResourceID())
	}

	taskStatus := func(ctx context.Context) task.Status {
		GinkgoHelper()
		return retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
	}

	Describe("NewScanTask", func() {
		type deviceResources = driver.Resources[
			device.Key,
			device.Device,
			device.StatusDetails,
		]
		DescribeTable("Should reject a configuration with a missing resource function",
			func(field string, unset func(*deviceResources)) {
				res := newDeviceResources(db, deviceSvc, deviceMake, rackKey)
				unset(&res)
				Expect(driver.NewScanTask(deviceScanTaskConfig{
					Channel:            channelSvc,
					Scanner:            scanner,
					DB:                 db,
					Status:             statusSvc,
					Resources:          res,
					ReachableMessage:   "Broker connected",
					UnreachableMessage: "Failed to reach broker",
					Task:               t,
				})).Error().To(MatchError(ContainSubstring(field)))
			},
			Entry("observe", "resources.observe",
				func(r *deviceResources) { r.Observe = nil }),
			Entry("retrieve", "resources.retrieve",
				func(r *deviceResources) { r.Retrieve = nil }),
			Entry("owns", "resources.owns", func(r *deviceResources) { r.Owns = nil }),
			Entry("name", "resources.name", func(r *deviceResources) { r.Name = nil }),
			Entry("details", "resources.details",
				func(r *deviceResources) { r.Details = nil }),
			Entry("connected", "resources.connected",
				func(r *deviceResources) { r.Connected = nil }),
		)
	})

	Describe("Device checks", func() {
		It("Should report each device of its make as reachable or not",
			func(ctx SpecContext) {
				up := createDevice(ctx, deviceMake)
				down := createDevice(ctx, deviceMake)
				other := createDevice(ctx, "other-make")
				scanner.setUnreachable(down.Key, errors.New("dial timeout"))
				st := open(time.Hour)
				Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
				Eventually(func(g Gomega) {
					stat := deviceStatus(ctx, up)
					g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
					g.Expect(stat.Message).To(Equal("Broker connected"))
					g.Expect(stat.Owner).To(HaveValue(Equal(up.ResourceID())))
					g.Expect(stat.Details.Rack).To(Equal(rackKey))
				}).Should(Succeed())
				stat := deviceStatus(ctx, down)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Failed to reach broker"))
				Expect(stat.Description).To(Equal("dial timeout"))
				Expect(scanner.checkCount(other.Key)).To(BeZero())
			},
		)

		It("Should check a device when it is created", func(ctx SpecContext) {
			st := open(time.Hour)
			Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
			dev := createDevice(ctx, deviceMake)
			Eventually(func(g Gomega) {
				g.Expect(deviceStatus(ctx, dev).Message).To(Equal("Broker connected"))
			}).Should(Succeed())
		})

		It("Should report a change of health on the next interval",
			func(ctx SpecContext) {
				dev := createDevice(ctx, deviceMake)
				st := open(5 * time.Millisecond)
				Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(deviceStatus(ctx, dev).Variant).
						To(Equal(status.VariantSuccess))
				}).Should(Succeed())
				scanner.setUnreachable(dev.Key, errors.New("connection reset"))
				Eventually(func(g Gomega) {
					stat := deviceStatus(ctx, dev)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Description).To(Equal("connection reset"))
				}).Should(Succeed())
			},
		)

		It("Should allow a check to take longer than the interval",
			func(ctx SpecContext) {
				scanner.delay = 50 * time.Millisecond
				dev := createDevice(ctx, deviceMake)
				st := open(5 * time.Millisecond)
				Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(deviceStatus(ctx, dev).Variant).
						To(Equal(status.VariantSuccess))
				}).Should(Succeed())
			},
		)

		It("Should report a device whose check passes the time limit as unreachable",
			func(ctx SpecContext) {
				scanner.delay = time.Hour
				checkTimeout = 5 * time.Millisecond
				dev := createDevice(ctx, deviceMake)
				st := open(time.Hour)
				Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
				Eventually(func(g Gomega) {
					stat := deviceStatus(ctx, dev)
					g.Expect(stat.Message).To(Equal("Failed to reach broker"))
					g.Expect(stat.Description).To(Equal("context deadline exceeded"))
				}).Should(Succeed())
			},
		)

		It("Should write a status only when the health changes", func(ctx SpecContext) {
			dev := createDevice(ctx, deviceMake)
			st := open(5 * time.Millisecond)
			Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
			Eventually(func(g Gomega) {
				g.Expect(deviceStatus(ctx, dev).Message).To(Equal("Broker connected"))
			}).Should(Succeed())
			first := deviceStatus(ctx, dev).Time
			checks := scanner.checkCount(dev.Key)
			Eventually(func() int { return scanner.checkCount(dev.Key) }).
				Should(BeNumerically(">", checks+2))
			Expect(deviceStatus(ctx, dev).Time).To(Equal(first))
		})

		It(
			"Should restore a status that a stale write replaced",
			func(ctx SpecContext) {
				dev := createDevice(ctx, deviceMake)
				st := open(5 * time.Millisecond)
				Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(deviceStatus(ctx, dev).Message).
						To(Equal("Broker connected"))
				}).Should(Succeed())
				stale := deviceStatus(ctx, dev)
				stale.Variant = status.VariantWarning
				stale.Message = "Broker state unknown"
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(ctx, &stale)
				})).To(Succeed())
				Eventually(func(g Gomega) {
					stat := deviceStatus(ctx, dev)
					g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
					g.Expect(stat.Message).To(Equal("Broker connected"))
				}).Should(Succeed())
			},
		)

		It("Should keep a name that changes during a check", func(ctx SpecContext) {
			scanner.delay = 200 * time.Millisecond
			scanner.started = make(chan struct{}, 1)
			dev := createDevice(ctx, deviceMake)
			st := open(time.Hour)
			Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
			Eventually(scanner.started).Should(Receive())
			dev.Name = "Renamed broker"
			writeDevice(ctx, dev)
			Eventually(func(g Gomega) {
				g.Expect(deviceStatus(ctx, dev).Message).To(Equal("Broker connected"))
			}).Should(Succeed())
			Expect(deviceStatus(ctx, dev).Name).To(Equal("Renamed broker"))
		})

		It("Should write no status of a device that leaves the rack during a check",
			func(ctx SpecContext) {
				scanner.delay = 200 * time.Millisecond
				scanner.started = make(chan struct{}, 1)
				dev := createDevice(ctx, deviceMake)
				other := rack.Rack{Name: "other-rack"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackService.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				st := open(time.Hour)
				Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
				Eventually(scanner.started).Should(Receive())
				dev.Rack = other.Key
				writeDevice(ctx, dev)
				Eventually(func() int { return scanner.checkCount(dev.Key) }).
					Should(BeNumerically(">", 0))
				Consistently(func(g Gomega) {
					stat := deviceStatus(ctx, dev)
					g.Expect(stat.Message).To(Equal("Device status unknown"))
					g.Expect(stat.Details.Rack).To(Equal(other.Key))
				}, 100*time.Millisecond).Should(Succeed())
			},
		)

		It("Should give a status to a device that is deleted and created again",
			func(ctx SpecContext) {
				dev := createDevice(ctx, deviceMake)
				witness := createDevice(ctx, deviceMake)
				st := open(5 * time.Millisecond)
				Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(deviceStatus(ctx, dev).Message).
						To(Equal("Broker connected"))
				}).Should(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return deviceSvc.NewWriter(tx).Delete(ctx, dev.Key)
				})).To(Succeed())
				Expect(deviceStatus(ctx, dev).Message).To(BeEmpty())
				// The second check of witness belongs to a scan that began after the
				// delete, so that scan forgets dev.
				checks := scanner.checkCount(witness.Key)
				Eventually(func() int { return scanner.checkCount(witness.Key) }).
					Should(BeNumerically(">", checks+1))
				writeDevice(ctx, dev)
				Eventually(func(g Gomega) {
					g.Expect(deviceStatus(ctx, dev).Message).
						To(Equal("Broker connected"))
				}).Should(Succeed())
			},
		)

		It("Should warn with the error of a scan that fails", func(ctx SpecContext) {
			dev := createDevice(ctx, deviceMake)
			var devStatus status.Status[any]
			Expect(statusSvc.NewRetrieve[any]().
				Where(status.MatchOwners[any](dev.ResourceID())).
				Entry(&devStatus).
				Exec(ctx, db)).To(Succeed())
			DeferCleanup(hookedKV.HookKey([]byte(devStatus.Key), refuse))
			st := open(time.Hour)
			Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Failed to scan for devices"))
				g.Expect(stat.Description).To(Equal("commit failed"))
				g.Expect(stat.Details.Running).To(BeTrue())
			}).Should(Succeed())
			Expect(deviceStatus(ctx, dev).Message).ToNot(Equal("Broker connected"))
		})

		It("Should stop the checks on a stop command", func(ctx SpecContext) {
			dev := createDevice(ctx, deviceMake)
			st := open(5 * time.Millisecond)
			Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
			Eventually(func() int { return scanner.checkCount(dev.Key) }).
				Should(BeNumerically(">", 0))
			Expect(st.Exec(ctx, task.Command{Type: "stop", Key: "cmd-1"})).
				To(Succeed())
			checks := scanner.checkCount(dev.Key)
			Consistently(
				func() int { return scanner.checkCount(dev.Key) },
				50*time.Millisecond,
			).
				Should(Equal(checks))
			stat := taskStatus(ctx)
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Details.Cmd).To(Equal("cmd-1"))
		})
	})

	Describe("Exec", func() {
		It("Should answer a scanner command with its data", func(ctx SpecContext) {
			st := open(time.Hour)
			Expect(st.Start(ctx, driver.NoCommand)).To(Succeed())
			Expect(st.Exec(ctx, task.Command{Type: "test_connection", Key: "cmd-2"})).
				To(Succeed())
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx)
				g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
				g.Expect(stat.Message).To(Equal("Command executed successfully"))
				g.Expect(stat.Details.Cmd).To(Equal("cmd-2"))
				g.Expect(stat.Details.Running).To(BeTrue())
				g.Expect(stat.Details.Data).To(HaveKeyWithValue("latency_ms", 4.0))
			}).Should(Succeed())
		})

		It("Should answer a failed scanner command with its error",
			func(ctx SpecContext) {
				st := open(time.Hour)
				Expect(st.Exec(ctx, task.Command{Type: "browse", Key: "cmd-3"})).
					To(Succeed())
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Description).
						To(Equal("broker refused the subscription"))
					g.Expect(stat.Details.Cmd).To(Equal("cmd-3"))
				}).Should(Succeed())
			},
		)

		It("Should answer a failure with its message and description",
			func(ctx SpecContext) {
				st := open(time.Hour)
				Expect(st.Exec(ctx, task.Command{Type: "test", Key: "cmd-test"})).
					To(Succeed())
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-test"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Authentication failed"))
					g.Expect(stat.Description).
						To(Equal("Check the username and the password."))
				}).Should(Succeed())
			},
		)

		It("Should answer a command whose data is over 1 MiB with an error",
			func(ctx SpecContext) {
				st := open(time.Hour)
				Expect(st.Exec(ctx, task.Command{Type: "huge", Key: "cmd-huge"})).
					To(Succeed())
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-huge"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Answer too large"))
					g.Expect(stat.Description).To(Equal(
						"The answer holds 2.0 MiB of JSON, and a command answers with " +
							"at most 1 MiB. Ask for less data, such as fewer topics.",
					))
					g.Expect(stat.Details.Data).To(BeNil())
				}).Should(Succeed())
			},
		)

		It("Should answer a command the scanner does not support with an error",
			func(ctx SpecContext) {
				st := open(time.Hour)
				Expect(st.Exec(ctx, task.Command{Type: "tare", Key: "cmd-4"})).
					To(Succeed())
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-4"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to execute command"))
					g.Expect(stat.Description).To(Equal(
						"The task does not accept the 'tare' command.",
					))
				}).Should(Succeed())
			},
		)

		It("Should return before the scanner command does", func(ctx SpecContext) {
			st := open(time.Hour)
			Expect(st.Exec(ctx, task.Command{Type: "wait", Key: "cmd-6"})).
				To(Succeed())
			Eventually(scanner.waiting.Load).Should(BeEquivalentTo(1))
			Eventually(scanner.release).Should(BeSent(struct{}{}))
			Eventually(func(g Gomega) {
				stat := taskStatus(ctx)
				g.Expect(stat.Details.Cmd).To(Equal("cmd-6"))
				g.Expect(stat.Details.Data).To(HaveKeyWithValue("waited", true))
			}).Should(Succeed())
		})

		It("Should run one scanner command at a time", func(ctx SpecContext) {
			st := open(time.Hour)
			Expect(st.Exec(ctx, task.Command{Type: "wait", Key: "cmd-7"})).
				To(Succeed())
			Expect(st.Exec(ctx, task.Command{Type: "wait", Key: "cmd-8"})).
				To(Succeed())
			Eventually(scanner.waiting.Load).Should(BeEquivalentTo(1))
			Consistently(scanner.waiting.Load, 50*time.Millisecond).
				Should(BeEquivalentTo(1))
			answered := func() string { return taskStatus(ctx).Details.Cmd }
			Eventually(scanner.release).Should(BeSent(struct{}{}))
			Eventually(answered).Should(BeElementOf("cmd-7", "cmd-8"))
			first := answered()
			Eventually(scanner.release).Should(BeSent(struct{}{}))
			Eventually(answered).Should(And(
				BeElementOf("cmd-7", "cmd-8"),
				Not(Equal(first)),
			))
			Expect(scanner.peak.Load()).To(BeEquivalentTo(1))
		})

		It("Should end a scanner command at the time limit of its context",
			func(ctx SpecContext) {
				st := open(time.Hour)
				limited, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
				defer cancel()
				Expect(st.Exec(limited, task.Command{Type: "wait", Key: "cmd-9"})).
					To(Succeed())
				Eventually(func(g Gomega) {
					stat := taskStatus(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Description).To(Equal("context deadline exceeded"))
					g.Expect(stat.Details.Cmd).To(Equal("cmd-9"))
				}).Should(Succeed())
			},
		)
	})

	Describe("Stop", func() {
		It("Should cancel the scanner commands and wait for them, with no answer",
			func(ctx SpecContext) {
				st := open(time.Hour)
				Expect(st.Exec(ctx, task.Command{Type: "wait", Key: "cmd-10"})).
					To(Succeed())
				Expect(st.Exec(ctx, task.Command{Type: "wait", Key: "cmd-11"})).
					To(Succeed())
				Eventually(scanner.waiting.Load).Should(BeEquivalentTo(1))
				Expect(st.Stop()).To(Succeed())
				Expect(scanner.waiting.Load()).To(BeZero())
				Expect(taskStatus(ctx).Details.Cmd).To(BeEmpty())
			},
		)

		It("Should answer scanner commands sent after a stop", func(ctx SpecContext) {
			st := open(time.Hour)
			Expect(st.Exec(ctx, task.Command{Type: "wait", Key: "cmd-12"})).
				To(Succeed())
			Eventually(scanner.waiting.Load).Should(BeEquivalentTo(1))
			Expect(st.Stop()).To(Succeed())
			Expect(st.Exec(ctx, task.Command{Type: "test_connection", Key: "cmd-13"})).
				To(Succeed())
			Eventually(func() string { return taskStatus(ctx).Details.Cmd }).
				Should(Equal("cmd-13"))
		})
	})
})

type deviceScanTaskConfig = driver.ScanTaskConfig[
	device.Key,
	device.Device,
	device.StatusDetails,
]

// observeDevices notifies its caller of the device changes of each commit to db.
func observeDevices(
	db *gorp.DB,
) observe.Observable[gorp.TxReader[device.Key, device.Device]] {
	return observe.Translator[gorp.Commit, gorp.TxReader[device.Key, device.Device]]{
		Observable: db.Observe(),
		Translate: func(
			_ context.Context,
			c gorp.Commit,
		) (gorp.TxReader[device.Key, device.Device], bool) {
			r := func(yield func(gorp.EntryChange[device.Key, device.Device]) bool) {
				defer GinkgoRecover()
				for _, ch := range c.Changes {
					if ch.Record.Table != "device" {
						continue
					}
					change := gorp.EntryChange[device.Key, device.Device]{
						Key:  ch.Record.Key,
						Kind: ch.Kind,
					}
					if ch.Kind != gorp.ChangeDelete {
						Expect(db.Decode(ch.Value, &change.Value)).To(Succeed())
					}
					if !yield(change) {
						return
					}
				}
			}
			for range r {
				return r, true
			}
			return nil, false
		},
	}
}

func newDeviceResources(
	db *gorp.DB,
	devices *device.Service,
	deviceMake string,
	rackKey rack.Key,
) driver.Resources[device.Key, device.Device, device.StatusDetails] {
	return driver.Resources[device.Key, device.Device, device.StatusDetails]{
		Observe: observeDevices(db),
		Retrieve: func(ctx context.Context, snap gorp.Snapshot) ([]device.Device, error) {
			var devs []device.Device
			err := devices.NewRetrieve().
				Where(device.And(
					device.MatchMakes(deviceMake),
					device.MatchRacks(rackKey),
				)).
				Entries(&devs).
				Exec(ctx, snap)
			return devs, err
		},
		Owns: func(d device.Device) bool {
			return d.Make == deviceMake && d.Rack == rackKey
		},
		Name: func(d device.Device) string { return d.Name },
		Details: func(d device.Device, connected bool) device.StatusDetails {
			return device.StatusDetails{Rack: d.Rack, Connected: connected}
		},
		Connected: func(d device.StatusDetails) bool { return d.Connected },
	}
}
