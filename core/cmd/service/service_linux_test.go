// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux

package service_test

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service"
	servicetest "github.com/synnaxlabs/synnax/cmd/service/testutil"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sys/unix"
)

var _ = Describe("Service", func() {
	var systemctl *servicetest.Systemctl
	BeforeEach(func() { systemctl = servicetest.NewSystemctl() })

	Describe("Lookup", func() {
		It("Should find no service when none is installed", func() {
			Expect(service.Lookup()).Error().ToNot(HaveOccurred())
		})

		It("Should find no service without systemd", func() {
			GinkgoT().Setenv("PATH", GinkgoT().TempDir())
			Expect(service.Lookup()).Error().ToNot(HaveOccurred())
		})

		It("Should find no service when systemd does not run", func() {
			systemctl.Install("/var/lib/synnax", "/usr/local/bin/synnax", "start")
			systemctl.Offline()
			_, installed := MustSucceed2(service.Lookup())
			Expect(installed).To(BeFalse())
		})

		It("Should return no service when the config file fails to read", func() {
			config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
			systemctl.Install(
				"/var/lib/synnax",
				"/usr/local/bin/synnax",
				"start",
				"--config",
				config,
			)
			inst, installed, err := service.Lookup()
			Expect(err).To(MatchError(
				HavePrefix("failed to read service configuration"),
			))
			Expect(inst).To(BeZero())
			Expect(installed).To(BeFalse())
		})

		DescribeTable(
			"Should read the data directory from the service command",
			func(args []string, data string) {
				systemctl.Install("/var/lib/synnax", "/usr/local/bin/synnax", args...)
				inst, installed := MustSucceed2(service.Lookup())
				Expect(installed).To(BeTrue())
				Expect(inst).To(Equal(installation.Installation{
					Binary: "/usr/local/bin/synnax",
					Data:   data,
				}))
			},
			Entry(
				"flag with a value",
				[]string{"start", "--listen=localhost:9090", "--data=/mnt/ssd1"},
				"/mnt/ssd1",
			),
			Entry(
				"flag before its value",
				[]string{"start", "--listen", "localhost:9090", "-d", "/mnt/ssd1"},
				"/mnt/ssd1",
			),
			Entry(
				"relative to the working directory",
				[]string{"start", "--data=data"},
				"/var/lib/synnax/data",
			),
			Entry(
				"path with a space",
				[]string{"start", "--data", "/mnt/my data"},
				"/mnt/my data",
			),
			Entry(
				"path with an apostrophe and a backslash",
				[]string{"start", "--data", `/mnt/O'Brien\'s data`},
				`/mnt/O'Brien\'s data`,
			),
			Entry("default", []string{"start"}, "/var/lib/synnax/synnax-data"),
		)

		It("Should read the data directory from the config file", func() {
			config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
			Expect(os.WriteFile(config, []byte("data: /mnt/ssd2\n"), 0o600)).
				To(Succeed())
			systemctl.Install(
				"/var/lib/synnax",
				"/usr/local/bin/synnax",
				"start",
				"--config",
				config,
			)
			inst, _ := MustSucceed2(service.Lookup())
			Expect(inst.Data).To(Equal("/mnt/ssd2"))
		})

		It("Should read a config file in the format that WriteConfig writes", func() {
			config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
			written := `auth-methods:
    - password
    - api_key
data: /mnt/ssd3
debug: false
listen: localhost:9090
log-file-max-size: 50
`
			Expect(os.WriteFile(config, []byte(written), 0o600)).To(Succeed())
			systemctl.Install(
				"/var/lib/synnax",
				"/usr/local/bin/synnax",
				"start",
				"--config",
				config,
			)
			inst, _ := MustSucceed2(service.Lookup())
			Expect(inst.Data).To(Equal("/mnt/ssd3"))
		})
	})

	It("Should start and stop the service", func(ctx SpecContext) {
		Expect(service.Launch(ctx, GinkgoWriter)).To(Succeed())
		Expect(service.Stop()).To(Succeed())
		Expect(systemctl.Calls()).To(Equal([]string{"start synnax", "stop synnax"}))
	})

	Describe("AsOwner", func() {
		const nobody = 65534
		uid := func(path string) uint32 {
			GinkgoHelper()
			st, ok := MustSucceed(os.Stat(path)).Sys().(*syscall.Stat_t)
			Expect(ok).To(BeTrue())
			return st.Uid
		}
		// mkdir makes a directory that the user nobody owns and can reach.
		mkdir := func() string {
			GinkgoHelper()
			dir := GinkgoT().TempDir()
			Expect(os.Chown(dir, nobody, nobody)).To(Succeed())
			return dir
		}
		failed := errors.New("failed")

		It("Should run the function and return its error", func() {
			var euid int
			Expect(service.AsOwner(GinkgoT().TempDir(), func() error {
				euid = os.Geteuid()
				return failed
			})).To(MatchError(failed))
			Expect(euid).To(Equal(os.Geteuid()))
		})

		Describe("As root", func() {
			BeforeEach(func() {
				if os.Geteuid() != 0 {
					Skip("only root can run as another user")
				}
			})

			// ids returns the real, effective, and saved ids that get returns.
			ids := func(get func() (int, int, int)) []int {
				r, e, s := get()
				return []int{r, e, s}
			}

			// unlockThread unlocks the thread when err, the result of its reset, is
			// nil, and returns err. A thread whose goroutine ends locked exits, and a
			// switch of ids misses an exiting thread, so the AsOwner of the next spec
			// can find its capabilities.
			unlockThread := func(err error) error {
				if err == nil {
					runtime.UnlockOSThread()
				}
				return err
			}

			It("Should give the owner of the directory each file that the function "+
				"writes, on each of its threads", func() {
				dir := mkdir()
				const count = 16
				Expect(service.AsOwner(dir, func() error {
					var group errgroup.Group
					for i := range count {
						group.Go(func() error {
							// A locked thread is the function's own, so each file
							// comes from another thread.
							runtime.LockOSThread()
							return os.WriteFile(
								filepath.Join(dir, strconv.Itoa(i)),
								nil,
								0o600,
							)
						})
					}
					return group.Wait()
				})).To(Succeed())
				for i := range count {
					path := filepath.Join(dir, strconv.Itoa(i))
					Expect(uid(path)).To(BeEquivalentTo(nobody), path)
				}
			})

			It("Should run the function with the access of the owner, and run as root "+
				"after", func() {
				dir := mkdir()
				file := filepath.Join(GinkgoT().TempDir(), "file")
				write := func() error { return os.WriteFile(file, nil, 0o600) }
				Expect(write()).To(Succeed())
				groups := MustSucceed(os.Getgroups())
				uids, gids := ids(unix.Getresuid), ids(unix.Getresgid)
				Expect(service.AsOwner(dir, write)).
					To(MatchError(fs.ErrPermission))
				Expect(write()).To(Succeed())
				Expect(ids(unix.Getresuid)).To(Equal(uids))
				Expect(ids(unix.Getresgid)).To(Equal(gids))
				Expect(os.Geteuid()).To(BeZero())
				Expect(os.Getegid()).To(BeZero())
				Expect(os.Getgroups()).To(Equal(groups))
			})

			It("Should run a process that the function starts as the owner", func() {
				var status []byte
				Expect(service.AsOwner(mkdir(), func() error {
					var err error
					status, err = exec.Command("cat", "/proc/self/status").Output()
					return err
				})).To(Succeed())
				// field returns the values of the line of status that name starts.
				field := func(name string) []string {
					GinkgoHelper()
					for line := range strings.Lines(string(status)) {
						if values, ok := strings.CutPrefix(line, name+":"); ok {
							return strings.Fields(values)
						}
					}
					Fail("no " + name + " in the status of the process")
					return nil
				}
				owner := strconv.Itoa(nobody)
				Expect(field("Uid")).To(HaveExactElements(owner, owner, owner, owner))
				Expect(field("Gid")).To(HaveExactElements(owner, owner, owner, owner))
				Expect(field("CapPrm")).To(HaveExactElements("0000000000000000"))
			})

			It("Should give the process back the ids that it had", func() {
				// The real user is neither root nor the owner, so AsOwner must be root
				// again before it can give it back.
				const user = 4242
				uids, gids := ids(unix.Getresuid), ids(unix.Getresgid)
				Expect(syscall.Setresgid(user, gids[1], gids[2])).To(Succeed())
				DeferCleanup(syscall.Setresgid, gids[0], gids[1], gids[2])
				Expect(syscall.Setresuid(user, uids[1], uids[2])).To(Succeed())
				DeferCleanup(syscall.Setresuid, uids[0], uids[1], uids[2])
				Expect(service.AsOwner(mkdir(), func() error { return nil })).
					To(Succeed())
				Expect(ids(unix.Getresuid)).To(Equal([]int{user, uids[1], uids[2]}))
				Expect(ids(unix.Getresgid)).To(Equal([]int{user, gids[1], gids[2]}))
			})

			It("Should run no function while another thread of the process holds an "+
				"ambient capability", func() {
				dir := mkdir()
				uids := ids(unix.Getresuid)
				var held sync.WaitGroup
				held.Add(1)
				raised, cleared := make(chan error, 1), make(chan error, 1)
				go func() {
					// No other goroutine runs on a locked thread, so AsOwner runs on
					// another thread. Go keeps the main thread after a goroutine that
					// locked it ends, so the thread gives back its capabilities first.
					runtime.LockOSThread()
					header := unix.CapUserHeader{
						Version: unix.LINUX_CAPABILITY_VERSION_3,
					}
					var data, before [2]unix.CapUserData
					raised <- func() error {
						if err := unix.Capget(&header, &data[0]); err != nil {
							return err
						}
						before = data
						data[0].Inheritable |= 1 << unix.CAP_DAC_OVERRIDE
						if err := unix.Capset(&header, &data[0]); err != nil {
							return err
						}
						return unix.Prctl(
							unix.PR_CAP_AMBIENT,
							unix.PR_CAP_AMBIENT_RAISE,
							unix.CAP_DAC_OVERRIDE,
							0,
							0,
						)
					}()
					held.Wait()
					cleared <- unlockThread(errors.Join(
						unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0),
						unix.Capset(&header, &before[0]),
					))
				}()
				DeferCleanup(func() {
					held.Done()
					Eventually(cleared).Should(Receive(Succeed()))
				})
				Eventually(raised).Should(Receive(Succeed()))
				Expect(service.AsOwner(dir, func() error {
					Fail("the function ran")
					return nil
				})).To(MatchError(ContainSubstring("holds ambient capabilities")))
				Expect(ids(unix.Getresuid)).To(Equal(uids))
			})

			It("Should run no function while another thread of the process keeps a "+
				"capability as the owner", func() {
				// SECBIT_NO_SETUID_FIXUP, which x/sys/unix does not define.
				const keepOnSwitch = 1 << 2
				dir := mkdir()
				uids := ids(unix.Getresuid)
				var held sync.WaitGroup
				held.Add(1)
				set, cleared := make(chan error, 1), make(chan error, 1)
				go func() {
					// The secure bits belong to one thread, so AsOwner runs on
					// another thread, as in the spec above.
					runtime.LockOSThread()
					set <- unix.Prctl(unix.PR_SET_SECUREBITS, keepOnSwitch, 0, 0, 0)
					held.Wait()
					cleared <- unlockThread(
						unix.Prctl(unix.PR_SET_SECUREBITS, 0, 0, 0, 0),
					)
				}()
				DeferCleanup(func() {
					held.Done()
					Eventually(cleared).Should(Receive(Succeed()))
				})
				Eventually(set).Should(Receive(Succeed()))
				Expect(service.AsOwner(dir, func() error {
					Fail("the function ran")
					return nil
				})).To(MatchError(ContainSubstring("keeps capabilities when it runs as")))
				Expect(ids(unix.Getresuid)).To(Equal(uids))
				Expect(os.Geteuid()).To(BeZero())
			})

			It("Should run the function with the groups of the owner", func() {
				Expect(service.AsOwner(mkdir(), func() error {
					Expect(os.Getegid()).ToNot(BeZero())
					Expect(os.Getgroups()).ToNot(ContainElement(0))
					return nil
				})).To(Succeed())
			})

			It("Should run the function as an owner that has no account", func() {
				const unknown = 54321
				dir := GinkgoT().TempDir()
				Expect(os.Chown(dir, unknown, 0)).To(Succeed())
				Expect(service.AsOwner(dir, func() error {
					Expect(os.Geteuid()).To(Equal(unknown))
					Expect(os.Getegid()).To(Equal(nobody))
					Expect(os.Getgroups()).To(Equal([]int{nobody}))
					return nil
				})).To(Succeed())
			})

			DescribeTable(
				"Should stay root",
				func(name string) {
					dir := filepath.Join(GinkgoT().TempDir(), name)
					Expect(service.AsOwner(dir, func() error {
						Expect(os.Geteuid()).To(BeZero())
						return failed
					})).To(MatchError(failed))
				},
				Entry("for a directory that root owns", ""),
				Entry("for a directory that does not exist", "missing"),
			)

			// serviceHome returns base, a directory that only root can change, and
			// home, a directory of nobody in it, as /var/lib holds /var/lib/synnax.
			serviceHome := func() (base, home string) {
				GinkgoHelper()
				base = GinkgoT().TempDir()
				Expect(os.Chmod(base, 0o755)).To(Succeed())
				home = filepath.Join(base, "home")
				Expect(os.Mkdir(home, 0o700)).To(Succeed())
				Expect(os.Chown(home, nobody, nobody)).To(Succeed())
				return base, home
			}
			// mkdirMode makes the directory path of the user owner, with the mode mode.
			mkdirMode := func(path string, owner int, mode os.FileMode) {
				GinkgoHelper()
				Expect(os.Mkdir(path, 0o700)).To(Succeed())
				Expect(os.Chown(path, owner, owner)).To(Succeed())
				Expect(os.Chmod(path, mode)).To(Succeed())
			}
			mkdirOf := func(path string, owner int) {
				GinkgoHelper()
				mkdirMode(path, owner, 0o700)
			}
			const (
				aclUser  = 0x02
				aclGroup = 0x08
			)
			// setNamedACL gives the directory path the ACL name with an entry of the
			// kind named for the user or group id, with the permissions perm, and the
			// permissions group for the group of the directory, under the mask mask,
			// and the permissions other for the other users.
			setNamedACL := func(
				path, name string,
				named uint16,
				id int,
				perm, group, mask, other uint16,
			) {
				GinkgoHelper()
				const undefined = 0xffffffff
				type entry struct {
					tag, perm uint16
					id        uint32
				}
				entries := []entry{
					{tag: 0x01, perm: 7, id: undefined},
					{tag: named, perm: perm, id: uint32(id)},
					{tag: 0x04, perm: group, id: undefined},
					{tag: 0x10, perm: mask, id: undefined},
					{tag: 0x20, perm: other, id: undefined},
				}
				// Linux refuses an ACL whose entries are not in the order of their
				// tags.
				slices.SortFunc(entries, func(a, b entry) int {
					return cmp.Compare(a.tag, b.tag)
				})
				acl := binary.LittleEndian.AppendUint32(nil, 2)
				for _, e := range entries {
					acl = binary.LittleEndian.AppendUint16(acl, e.tag)
					acl = binary.LittleEndian.AppendUint16(acl, e.perm)
					acl = binary.LittleEndian.AppendUint32(acl, e.id)
				}
				Expect(unix.Setxattr(path, name, acl, 0)).To(Succeed())
			}
			// setACL gives the directory path an access ACL, as setNamedACL does, with
			// no write for the group of the directory.
			setACL := func(path string, named uint16, id int, perm, mask uint16) {
				GinkgoHelper()
				setNamedACL(
					path,
					"system.posix_acl_access",
					named,
					id,
					perm,
					5,
					mask,
					5,
				)
			}

			DescribeTable(
				"Should run the function as the first user other than root on the way "+
					"to the data directory",
				func(place func(base, data string)) {
					base, home := serviceHome()
					data := filepath.Join(home, "data")
					place(base, data)
					var euid int
					Expect(service.AsOwner(data, func() error {
						euid = os.Geteuid()
						return nil
					})).To(Succeed())
					Expect(euid).To(Equal(nobody))
				},
				Entry("for a data directory of root", func(_, data string) {
					mkdirOf(data, 0)
				}),
				Entry("for a link to a directory of root", func(base, data string) {
					disk := filepath.Join(base, "disk")
					mkdirOf(disk, 0)
					Expect(os.Symlink(disk, data)).To(Succeed())
				}),
				Entry(
					"for a data directory of root that holds a directory of root and "+
						"one of the user",
					func(_, data string) {
						mkdirOf(data, 0)
						mkdirMode(filepath.Join(data, "kv"), 0, 0o755)
						mkdirOf(filepath.Join(data, "ts"), nobody)
					},
				),
				Entry(
					"for a data directory of the user that holds a directory of root",
					func(_, data string) {
						mkdirOf(data, nobody)
						mkdirMode(filepath.Join(data, "kv"), 0, 0o755)
					},
				),
				Entry("for a link to a directory of the user", func(base, data string) {
					disk := filepath.Join(base, "disk")
					mkdirOf(disk, nobody)
					Expect(os.Symlink(disk, data)).To(Succeed())
				}),
				Entry(
					"for a data directory of the user that holds a directory of the user "+
						"that other users can change",
					func(_, data string) {
						mkdirOf(data, nobody)
						mkdirMode(filepath.Join(data, "kv"), nobody, 0o777)
					},
				),
			)

			DescribeTable(
				"Should run no function on a data directory that other users can change",
				func(place func(base string) string, message string) {
					base := GinkgoT().TempDir()
					Expect(os.Chmod(base, 0o755)).To(Succeed())
					data := place(base)
					Expect(service.AsOwner(data, func() error {
						Fail("the function ran")
						return nil
					})).To(MatchError(ContainSubstring(message)))
				},
				Entry(
					"in a directory that any user can change",
					func(base string) string {
						open := filepath.Join(base, "open")
						mkdirMode(open, 0, 0o777)
						data := filepath.Join(open, "data")
						mkdirOf(data, 0)
						return data
					},
					"users other than its owner can change ",
				),
				Entry("of root that any user can change", func(base string) string {
					data := filepath.Join(base, "data")
					mkdirMode(data, 0, 0o777|os.ModeSticky)
					return data
				}, "users other than its owner can change "),
				Entry("of root that holds a directory of another user",
					func(base string) string {
						data := filepath.Join(base, "data")
						mkdirOf(data, 0)
						mkdirOf(filepath.Join(data, "kv"), nobody)
						return data
					},
					"nobody can change ",
				),
				Entry(
					"of root that holds a directory of another user, after a .. after "+
						"a missing directory",
					func(base string) string {
						mkdirOf(filepath.Join(base, "lib"), 0)
						data := filepath.Join(base, "data")
						mkdirOf(data, 0)
						mkdirOf(filepath.Join(data, "kv"), nobody)
						return filepath.Join(base, "lib") + "/missing/../../data"
					},
					"nobody can change ",
				),
				Entry("of root with a link to a directory of another user",
					func(base string) string {
						data := filepath.Join(base, "data")
						mkdirOf(data, 0)
						disk := filepath.Join(base, "disk")
						mkdirOf(disk, nobody)
						Expect(
							os.Symlink(disk, filepath.Join(data, "kv")),
						).To(Succeed())
						return data
					},
					"nobody can change ",
				),
				Entry(
					"of root with a link to a directory of root that holds one of "+
						"another user, after a .. after a missing directory",
					func(base string) string {
						data := filepath.Join(base, "data")
						mkdirOf(data, 0)
						disk := filepath.Join(base, "disk")
						mkdirOf(disk, 0)
						mkdirOf(filepath.Join(disk, "kv"), nobody)
						Expect(
							os.Symlink("../missing/../disk", filepath.Join(data, "kv")),
						).To(Succeed())
						return data
					},
					"nobody can change ",
				),
				Entry(
					"in a directory that the users of a group can change",
					func(base string) string {
						group := filepath.Join(base, "group")
						mkdirMode(group, 0, 0o770)
						Expect(os.Chown(group, 0, nobody)).To(Succeed())
						data := filepath.Join(group, "data")
						mkdirOf(data, 0)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"that does not exist, in a directory that any user can add to",
					func(base string) string {
						open := filepath.Join(base, "open")
						mkdirMode(open, 0, 0o777|os.ModeSticky)
						return filepath.Join(open, "data")
					},
					"users other than its owner can change ",
				),
				Entry(
					"of one user, in a directory of another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						data := filepath.Join(home, "data")
						mkdirOf(data, 4242)
						return data
					},
					", but nobody can change a directory on the way to it",
				),
				Entry(
					"of one user, linked from a directory of another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						mkdirOf(filepath.Join(base, "disk"), 4242)
						data := filepath.Join(home, "data")
						Expect(os.Symlink("../disk", data)).To(Succeed())
						return data
					},
					", but nobody can change a directory on the way to it",
				),
				Entry(
					"in a directory of root that any user can change, in a directory of "+
						"another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						open := filepath.Join(home, "open")
						mkdirMode(open, 0, 0o777)
						data := filepath.Join(open, "data")
						mkdirOf(data, nobody)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"of root that any user can change, in a directory of one user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						data := filepath.Join(home, "data")
						mkdirMode(data, 0, 0o777|os.ModeSticky)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"of root that any user can change, linked from a directory of one user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						open := filepath.Join(base, "open")
						mkdirMode(open, 0, 0o777|os.ModeSticky)
						data := filepath.Join(home, "data")
						Expect(os.Symlink(open, data)).To(Succeed())
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"in a directory of root that the users of a group can change, in a "+
						"directory of another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						group := filepath.Join(home, "group")
						mkdirMode(group, 0, 0o775)
						Expect(os.Chown(group, 0, 4242)).To(Succeed())
						data := filepath.Join(group, "data")
						mkdirOf(data, nobody)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"of one user, in a directory of root in a directory of another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						lib := filepath.Join(home, "lib")
						mkdirMode(lib, 0, 0o755)
						data := filepath.Join(lib, "data")
						mkdirOf(data, 4242)
						return data
					},
					", but nobody can change a directory on the way to it",
				),
				Entry(
					"of one user, in a directory of another user in a directory of the "+
						"first user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						other := filepath.Join(home, "other")
						mkdirOf(other, 4242)
						data := filepath.Join(other, "data")
						mkdirOf(data, nobody)
						return data
					},
					", but nobody can change a directory before it",
				),
				Entry(
					"of root in a directory of one user, that holds a directory of "+
						"another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						data := filepath.Join(home, "data")
						mkdirOf(data, 0)
						mkdirMode(filepath.Join(data, "kv"), 4242, 0o777)
						return data
					},
					"4242 can change ",
				),
				Entry(
					"of one user that holds a directory of another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						data := filepath.Join(home, "data")
						mkdirOf(data, nobody)
						mkdirOf(filepath.Join(data, "kv"), 4242)
						return data
					},
					"4242 can change ",
				),
				Entry(
					"of one user that holds a directory of root that any user can change",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						data := filepath.Join(home, "data")
						mkdirOf(data, nobody)
						mkdirMode(filepath.Join(data, "kv"), 0, 0o777)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"of root, linked from a directory of one user, with a link to a "+
						"directory of root in a directory of another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						disk := filepath.Join(base, "disk")
						mkdirOf(disk, 0)
						data := filepath.Join(home, "data")
						Expect(os.Symlink(disk, data)).To(Succeed())
						other := filepath.Join(base, "other")
						mkdirOf(other, 4242)
						inner := filepath.Join(other, "inner")
						mkdirOf(inner, 0)
						Expect(
							os.Symlink(inner, filepath.Join(disk, "kv")),
						).To(Succeed())
						return data
					},
					"4242 can change ",
				),
				Entry(
					"of one user with a link to a directory of another user",
					func(base string) string {
						home := filepath.Join(base, "home")
						mkdirOf(home, nobody)
						data := filepath.Join(home, "data")
						mkdirOf(data, nobody)
						mkdirOf(filepath.Join(base, "disk"), 4242)
						Expect(
							os.Symlink("../../disk", filepath.Join(data, "kv")),
						).To(Succeed())
						return data
					},
					", but nobody can change a directory on the way to it",
				),
				Entry(
					"in a directory of root that an ACL lets another user change",
					func(base string) string {
						shared := filepath.Join(base, "shared")
						mkdirMode(shared, 0, 0o755)
						setACL(shared, aclUser, nobody, 7, 7)
						data := filepath.Join(shared, "data")
						mkdirOf(data, 0)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"of root that an ACL lets another user change",
					func(base string) string {
						data := filepath.Join(base, "data")
						mkdirOf(data, 0)
						setACL(data, aclUser, nobody, 7, 7)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"that does not exist, in a directory of root with a default ACL that "+
						"lets another user change what root makes in it",
					func(base string) string {
						parent := filepath.Join(base, "parent")
						mkdirMode(parent, 0, 0o755)
						setNamedACL(
							parent,
							"system.posix_acl_default",
							aclUser,
							nobody,
							7,
							5,
							7,
							5,
						)
						return filepath.Join(parent, "data")
					},
					"users other than its owner can change ",
				),
				Entry(
					"of root that holds a directory that an ACL lets another group change",
					func(base string) string {
						data := filepath.Join(base, "data")
						mkdirOf(data, 0)
						kv := filepath.Join(data, "kv")
						mkdirOf(kv, 0)
						setACL(kv, aclGroup, nobody, 7, 7)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"of root whose ACL lets its group change it",
					func(base string) string {
						data := filepath.Join(base, "data")
						mkdirOf(data, 0)
						Expect(os.Chown(data, 0, nobody)).To(Succeed())
						setNamedACL(
							data,
							"system.posix_acl_access",
							aclUser,
							0,
							7,
							7,
							7,
							5,
						)
						return data
					},
					"users other than its owner can change ",
				),
				Entry(
					"of root with a default ACL that lets every user change what root "+
						"makes in it, under a mask with no write",
					func(base string) string {
						data := filepath.Join(base, "data")
						mkdirMode(data, 0, 0o755)
						setNamedACL(
							data,
							"system.posix_acl_default",
							aclUser,
							0,
							7,
							5,
							5,
							7,
						)
						return data
					},
					"users other than its owner can change ",
				),
			)

			DescribeTable(
				"Should run the function as root for a data directory with an ACL that "+
					"lets no other user change it",
				func(group, id, perm, mask int) {
					base := GinkgoT().TempDir()
					Expect(os.Chmod(base, 0o755)).To(Succeed())
					data := filepath.Join(base, "data")
					mkdirOf(data, 0)
					Expect(os.Chown(data, 0, group)).To(Succeed())
					setACL(data, aclUser, id, uint16(perm), uint16(mask))
					Expect(service.AsOwner(data, func() error {
						Expect(os.Geteuid()).To(BeZero())
						return failed
					})).To(MatchError(failed))
				},
				Entry("that names root", 0, 0, 7, 7),
				Entry("that names another user with no write", 0, nobody, 5, 7),
				Entry("whose mask takes the write of another user", 0, nobody, 7, 5),
				// The group bits of the mode are the mask, so they show a write that
				// the
				// group does not have.
				Entry(
					"whose group has no write under a mask with write",
					nobody,
					0,
					7,
					7,
				),
			)

			DescribeTable(
				"Should run the function as the user of a directory that a .. after "+
					"a link reaches",
				func(relative bool) {
					base := GinkgoT().TempDir()
					Expect(os.Chmod(base, 0o755)).To(Succeed())
					far := filepath.Join(base, "far")
					mkdirOf(far, nobody)
					mkdirOf(filepath.Join(far, "inner"), 0)
					mkdirOf(filepath.Join(far, "data"), 0)
					root := filepath.Join(base, "root")
					mkdirMode(root, 0, 0o755)
					mkdirOf(filepath.Join(root, "data"), 0)
					link := filepath.Join(root, "link")
					Expect(os.Symlink(filepath.Join(far, "inner"), link)).To(Succeed())
					dir := link + "/../data"
					if relative {
						GinkgoT().Chdir(root)
						dir = "link/../data"
					}
					var euid int
					Expect(service.AsOwner(dir, func() error {
						euid = os.Geteuid()
						return nil
					})).To(Succeed())
					Expect(euid).To(Equal(nobody))
				},
				Entry("for an absolute path", false),
				Entry("for a relative path", true),
			)

			It("Should run the function as the owner of a directory that a .. after "+
				"two missing directories reaches", func() {
				base := GinkgoT().TempDir()
				Expect(os.Chmod(base, 0o755)).To(Succeed())
				lib := filepath.Join(base, "lib")
				mkdirMode(lib, 0, 0o755)
				open := filepath.Join(base, "open")
				mkdirMode(open, 0, 0o777|os.ModeSticky)
				mkdirOf(filepath.Join(open, "data"), nobody)
				var euid int
				dir := lib + "/missing/inner/../../../open/data"
				Expect(service.AsOwner(dir, func() error {
					euid = os.Geteuid()
					return nil
				})).To(Succeed())
				Expect(euid).To(Equal(nobody))
			})

			It("Should refuse a call inside the function of another call", func() {
				outer, inner := mkdir(), mkdir()
				Expect(service.AsOwner(outer, func() error {
					return service.AsOwner(inner, func() error {
						Fail("the inner function ran")
						return nil
					})
				})).To(MatchError("another call of AsOwner has not returned"))
			})

			It("Should run each function as the owner, or refuse it, when calls start "+
				"at once", func() {
				dir := mkdir()
				groups := MustSucceed(os.Getgroups())
				// Each switch of ids must reach every thread, so held threads make it
				// slow and the calls overlap.
				var held, start, threads, calls sync.WaitGroup
				held.Add(1)
				start.Add(1)
				for range 256 {
					threads.Go(func() {
						runtime.LockOSThread()
						defer runtime.UnlockOSThread()
						held.Wait()
					})
				}
				const count = 32
				var (
					euids [count]int
					errs  [count]error
				)
				for i := range count {
					euids[i] = -1
					calls.Go(func() {
						start.Wait()
						errs[i] = service.AsOwner(dir, func() error {
							euids[i] = os.Geteuid()
							return nil
						})
					})
				}
				start.Done()
				calls.Wait()
				held.Done()
				threads.Wait()
				ran := 0
				for i := range count {
					if errs[i] != nil {
						Expect(errs[i]).To(
							MatchError("another call of AsOwner has not returned"),
						)
						Expect(euids[i]).To(Equal(-1))
						continue
					}
					ran++
					Expect(euids[i]).To(Equal(nobody))
				}
				Expect(ran).To(BeNumerically(">", 0))
				Expect(os.Geteuid()).To(BeZero())
				Expect(os.Getegid()).To(BeZero())
				Expect(os.Getgroups()).To(Equal(groups))
			})

			It("Should run no function on a data directory with a link loop", func() {
				data := filepath.Join(GinkgoT().TempDir(), "data")
				Expect(os.Symlink("data", data)).To(Succeed())
				Expect(service.AsOwner(data, func() error {
					Fail("the function ran")
					return nil
				})).To(MatchError(ContainSubstring("passes more than 40 links")))
			})

			It("Should run the function as the owner of a link in a directory that "+
				"the users of a group can add to", func() {
				base := GinkgoT().TempDir()
				Expect(os.Chmod(base, 0o755)).To(Succeed())
				open := filepath.Join(base, "open")
				mkdirMode(open, 0, 0o770|os.ModeSticky)
				Expect(os.Chown(open, 0, nobody)).To(Succeed())
				disk := filepath.Join(base, "disk")
				mkdirOf(disk, 0)
				data := filepath.Join(open, "data")
				Expect(os.Symlink(disk, data)).To(Succeed())
				Expect(os.Lchown(data, nobody, nobody)).To(Succeed())
				var euid int
				Expect(service.AsOwner(data, func() error {
					euid = os.Geteuid()
					return nil
				})).To(Succeed())
				Expect(euid).To(Equal(nobody))
			})

			It("Should name the command for a data directory below two directories "+
				"of the owner", func() {
				_, home := serviceHome()
				data := filepath.Join(home, "synnax", "data")
				mkdirOf(filepath.Dir(data), nobody)
				mkdirOf(data, nobody)
				lock := filepath.Join(data, "LOCK")
				Expect(os.WriteFile(lock, nil, 0o600)).To(Succeed())
				Expect(service.AsOwner(data, func() error {
					_, err := os.ReadFile(filepath.Clean(lock))
					return err
				})).To(MatchError(ContainSubstring(
					"Run `chown -R nobody " + data + "` as root, then",
				)))
			})

			DescribeTable(
				"Should name the command that gives the owner what root owns",
				func(find func(dir, disk string) (string, string)) {
					dir, disk := mkdir(), mkdir()
					Expect(os.Symlink(disk, filepath.Join(dir, "kv"))).To(Succeed())
					opens, gives := find(dir, disk)
					if opens != gives {
						Expect(os.MkdirAll(gives, 0o700)).To(Succeed())
					}
					Expect(os.WriteFile(opens, nil, 0o600)).To(Succeed())
					opens = strings.Replace(opens, disk, filepath.Join(dir, "kv"), 1)
					Expect(service.AsOwner(dir, func() error {
						_, err := os.ReadFile(filepath.Clean(opens))
						return err
					})).To(SatisfyAll(
						MatchError(fs.ErrPermission),
						MatchError(ContainSubstring(
							"Run `chown -R nobody "+gives+"` as root, then",
						)),
					))
				},
				Entry("for a file", func(dir, _ string) (string, string) {
					return filepath.Join(dir, "LOCK"), filepath.Join(dir, "LOCK")
				}),
				Entry(
					"for a directory and all in it",
					func(dir, _ string) (string, string) {
						backups := filepath.Join(dir, "backups")
						return filepath.Join(backups, "file"), backups
					},
				),
				Entry(
					"for a file in a directory below another directory of the owner",
					func(dir, _ string) (string, string) {
						data := filepath.Join(dir, "data")
						Expect(os.Mkdir(data, 0o700)).To(Succeed())
						Expect(os.Chown(data, nobody, nobody)).To(Succeed())
						return filepath.Join(data, "LOCK"), data
					},
				),
				Entry(
					"for a file of a store on another disk",
					func(_, disk string) (string, string) {
						file := filepath.Join(disk, "CURRENT")
						return file, file
					},
				),
			)

			DescribeTable(
				"Should name no command",
				func(leave func(dir string) string) {
					dir := mkdir()
					path := leave(dir)
					err := service.AsOwner(dir, func() error {
						_, err := os.ReadFile(filepath.Clean(path))
						return err
					})
					Expect(err).To(MatchError(fs.ErrPermission))
					Expect(err).ToNot(MatchError(ContainSubstring("chown")))
				},
				Entry("for a file outside the directory", func(string) string {
					file := filepath.Join(GinkgoT().TempDir(), "file")
					Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
					return file
				}),
				Entry("for a file with another name", func(dir string) string {
					file := filepath.Join(dir, "LOCK")
					Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
					Expect(os.Link(file, filepath.Join(dir, "other"))).To(Succeed())
					return file
				}),
				Entry("for a path that a shell splits", func(dir string) string {
					file := filepath.Join(dir, "a file")
					Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
					return file
				}),
			)
		})
	})

	Describe("DataDir", func() {
		AfterEach(func() { viper.Reset() })

		It("Should return the absolute path of the data flag", func() {
			systemctl.Install("/var/lib/synnax", "/usr/local/bin/synnax", "start")
			viper.Set(cmdstart.FlagData, "data")
			Expect(service.DataDir()).
				To(Equal(filepath.Join(MustSucceed(os.Getwd()), "data")))
		})

		It("Should return the data directory of the service with no data flag", func() {
			systemctl.Install(
				"/var/lib/synnax",
				"/usr/local/bin/synnax",
				"start",
				"--data=/mnt/ssd1",
			)
			Expect(service.DataDir()).To(Equal("/mnt/ssd1"))
		})

		It(
			"Should return the working directory with no data flag and no service",
			func() {
				Expect(service.DataDir()).To(Equal(MustSucceed(os.Getwd())))
			},
		)
	})

	Describe("CertsDir", func() {
		It("Should return no directory when there is no service", func() {
			Expect(service.CertsDir()).To(BeEmpty())
		})

		It("Should return the directory in the config file of the service", func() {
			path := filepath.Join(GinkgoT().TempDir(), "config.yaml")
			Expect(os.WriteFile(path, []byte("certs-dir: /mnt/certs\n"), 0o600)).
				To(Succeed())
			systemctl.Install(
				"/var/lib/synnax",
				"/usr/local/bin/synnax",
				"start",
				"--config="+path,
			)
			Expect(service.CertsDir()).To(Equal("/mnt/certs"))
		})

		It("Should return the directory in the command of the service", func() {
			systemctl.Install(
				"/var/lib/synnax",
				"/usr/local/bin/synnax",
				"start",
				"--certs-dir=certs",
			)
			Expect(service.CertsDir()).To(Equal("/var/lib/synnax/certs"))
		})

		It("Should fail when it cannot read the config file", func() {
			systemctl.Install(
				"/var/lib/synnax",
				"/usr/local/bin/synnax",
				"start",
				"--config="+filepath.Join(GinkgoT().TempDir(), "config.yaml"),
			)
			Expect(service.CertsDir()).Error().To(MatchError(fs.ErrNotExist))
		})
	})

	Describe("FormatStatus", func() {
		format := func(info service.StatusInfo) string {
			cmd := &cobra.Command{}
			buf := new(bytes.Buffer)
			cmd.SetOut(buf)
			service.FormatStatus(cmd, info)
			return buf.String()
		}

		It("Should show a running service with its PID", func() {
			Expect(format(service.StatusInfo{
				Installed:  true,
				State:      "active (running)",
				ProcessID:  42,
				ConfigPath: "/etc/synnax/config.yaml",
				DataDir:    "/var/lib/synnax/data",
			})).To(SatisfyAll(
				ContainSubstring("Status:  active (running) (PID: 42)"),
				ContainSubstring("Data dir:     /var/lib/synnax/data"),
			))
		})

		It("Should show the exit status of a failed service", func() {
			Expect(format(service.StatusInfo{
				Installed:  true,
				State:      "failed (failed)",
				ExitStatus: 1,
				ConfigPath: "/etc/synnax/config.yaml",
				LogFile:    filepath.Join(GinkgoT().TempDir(), "synnax.log"),
			})).To(ContainSubstring("Exit:    Status 1"))
		})

		Describe("Without a log file", func() {
			journalctl := func(script string) {
				GinkgoHelper()
				dir := GinkgoT().TempDir()
				Expect(os.WriteFile(
					filepath.Join(dir, "journalctl"),
					[]byte("#!/bin/sh\n"+script),
					0o755,
				)).To(Succeed())
				GinkgoT().Setenv("PATH", dir)
			}
			stopped := service.StatusInfo{
				Installed:  true,
				State:      "failed (failed)",
				ConfigPath: "/etc/synnax/config.yaml",
			}

			It("Should show the recent warnings and errors from journald", func() {
				journalctl(`[ "$2" = synnax ] && printf 'WARN slow\nERROR failed\n'`)
				Expect(format(stopped)).To(ContainSubstring(
					"Recent warnings/errors:\n  WARN slow\n  ERROR failed\n",
				))
			})

			It("Should show no recent logs when journald fails", func() {
				journalctl("exit 1")
				Expect(format(stopped)).ToNot(ContainSubstring("Recent"))
			})
		})

		It("Should show a service that is not installed", func() {
			Expect(format(service.StatusInfo{ConfigPath: "/etc/synnax/config.yaml"})).
				To(ContainSubstring("Status:  Not installed"))
		})
	})
})
