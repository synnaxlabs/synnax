// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package macos_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/macos"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/synnax/pkg/manager/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestMacOS(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service macOS Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// contract is what the management tool relies on. The specs of the tool read the same
// file.
type contract struct {
	Socket   string   `json:"socket"`
	Right    string   `json:"right"`
	Requests []string `json:"requests"`
}

func readContract() contract {
	GinkgoHelper()
	var contracts struct {
		MacOS contract `json:"macos"`
	}
	Expect(json.Unmarshal(
		MustSucceed(os.ReadFile("../../../../testdata/manager/requests.json")),
		&contracts,
	)).To(Succeed())
	return contracts.MacOS
}

// bundle is the folder of the management tool.
const bundle = "Synnax Core Manager.app"

// newTool returns the management tool of a computer whose files are in root. The tool
// refuses each call while root holds the file "refuse".
func newTool(root string, host macos.Host) manager.Tool {
	GinkgoHelper()
	return manager.Tool{
		FS: testutil.PackTool("0.64.0", fmt.Appendf(nil, `#!/bin/sh
if [ -e '%s/refuse' ]; then echo no rights; exit 1; fi
`, root)),
		Dir:     filepath.Join(root, "Applications"),
		Staging: filepath.Join(host.Dir(), "manager"),
	}
}

// held returns a function that keeps the file or folder at path in its place until the
// function that it returns.
func held(path func() string) func(SpecContext) (func(), context.Context) {
	return func(ctx SpecContext) (func(), context.Context) {
		return Hold(path()), ctx
	}
}

// launchctlScript acts like launchctl for the jobs that the specs use. A file "slow"
// makes a stop return before the job ends, and the file "stuck" makes it never end. The
// file "raced" makes another start load a job just before the one of the spec. The file
// "user" refuses to enable a job, as for a user who is no administrator.
const launchctlScript = `#!/bin/sh
state='%s'
label=${2#system/}
[ "$1" = print ] || echo "$*" >> "$state/calls"
case "$1" in
print)
    if [ -f "$state/slowing" ]; then
        rm "$state/slowing" "$state/$label.loaded"
        exit 0
    fi
    [ -f "$state/$label.loaded" ] || exit 113 ;;
bootstrap)
    label=$(basename "$3" .plist)
    if [ -f "$state/$label.disabled" ]; then echo "Service is disabled"; exit 5; fi
    [ -f "$3" ] || { echo "No such file"; exit 5; }
    if [ -f "$state/raced" ]; then touch "$state/$label.loaded"; fi
    if [ -f "$state/$label.loaded" ]; then echo "Input/output error"; exit 5; fi
    touch "$state/$label.loaded" ;;
bootout)
    if [ -f "$state/stuck" ]; then exit 36; fi
    if [ -f "$state/slow" ]; then mv "$state/slow" "$state/slowing"; exit 36; fi
    rm "$state/$label.loaded" ;;
disable) touch "$state/$label.disabled" ;;
enable)
    if [ -f "$state/user" ]; then
        echo "Could not enable service: 1: Operation not permitted"
        exit 1
    fi
    rm -f "$state/$label.disabled" ;;
esac
`

// launchctl is a fake launchctl in dir.
type launchctl struct{ dir string }

func newLaunchctl() launchctl {
	GinkgoHelper()
	l := launchctl{dir: GinkgoT().TempDir()}
	Expect(os.WriteFile(
		l.path(),
		fmt.Appendf(nil, launchctlScript, l.dir),
		0o755,
	)).To(Succeed())
	return l
}

func (l launchctl) path() string { return filepath.Join(l.dir, "launchctl") }

// loaded returns the path of the file that says that launchd has the job with label.
func (l launchctl) loaded(label string) string {
	return filepath.Join(l.dir, label+".loaded")
}

// disabled returns the path of the file that says that the job with label is off.
func (l launchctl) disabled(label string) string {
	return filepath.Join(l.dir, label+".disabled")
}

// set makes the file name, which changes what the fake does.
func (l launchctl) set(name string) {
	GinkgoHelper()
	Expect(os.WriteFile(filepath.Join(l.dir, name), nil, 0o600)).To(Succeed())
}

// calls returns the changes that the fake received, and forgets them.
func (l launchctl) calls() []string {
	GinkgoHelper()
	path := filepath.Join(l.dir, "calls")
	data := MustSucceed(os.ReadFile(filepath.Clean(path)))
	Expect(os.Remove(path)).To(Succeed())
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// coreScript acts like a Core whose updates always work. It writes its arguments and
// what it reads to files, and whether launchd would end it with the job that started
// it.
const coreScript = `#!/bin/sh
state='%s'
[ "$(ps -o pgid= -p $$ | tr -d ' ')" = $$ ] && echo "own group" > "$state/group"
cat > "$state/input"
case "$*" in *"--answer -") echo ok >&0 ;; esac
echo "$*" > "$state/args.new"
mv "$state/args.new" "$state/args"
`

// core is a fake Core in dir.
type core struct{ dir string }

// newCore replaces the Core at binary with a fake one.
func newCore(binary string) core {
	GinkgoHelper()
	c := core{dir: GinkgoT().TempDir()}
	Expect(os.WriteFile(binary, fmt.Appendf(nil, coreScript, c.dir), 0o755)).
		To(Succeed())
	return c
}

// args waits until the fake ends, returns its arguments, and forgets them.
func (c core) args() string {
	GinkgoHelper()
	path := filepath.Join(c.dir, "args")
	Eventually(path).WithTimeout(time.Minute).Should(BeAnExistingFile())
	args := strings.TrimSpace(c.read("args"))
	Expect(os.Remove(path)).To(Succeed())
	return args
}

// read returns the content of the file name of the fake.
func (c core) read(name string) string {
	GinkgoHelper()
	return string(MustSucceed(os.ReadFile(filepath.Join(c.dir, filepath.Clean(name)))))
}

// securityScript acts like the security program for the right that the management tool
// asks for. It gives the right to an authorization of 32 times the letter "a", and
// waits for the rest of a shorter one.
const securityScript = `#!/bin/sh
state='%s' right='%s'
case "$*" in
"-q authorize -i $right")
    while [ "$(wc -c < "$state/authorization" 2>/dev/null || echo 0)" -lt 32 ]; do
        head -c 32 >> "$state/authorization"
    done
    grep -q '^a\{32\}$' "$state/authorization"
    result=$?
    rm "$state/authorization"
    exit $result ;;
"authorizationdb write $right")
    if [ -f "$state/refuse" ]; then echo "NO (-60005)"; exit 255; fi
    cat > "$state/rule" ;;
"authorizationdb read $right")
    [ -f "$state/rule" ] || exit 255 ;;
"authorizationdb remove $right")
    rm "$state/rule" ;;
*) exit 2 ;;
esac
`

// security is a fake security program in dir.
type security struct{ dir string }

func newSecurity() security {
	GinkgoHelper()
	s := security{dir: GinkgoT().TempDir()}
	Expect(os.WriteFile(
		s.path(),
		fmt.Appendf(nil, securityScript, s.dir, readContract().Right),
		0o755,
	)).To(Succeed())
	return s
}

func (s security) path() string { return filepath.Join(s.dir, "security") }

// rule returns the path of the rule that the fake received.
func (s security) rule() string { return filepath.Join(s.dir, "rule") }
