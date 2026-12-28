// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package firewall lets other computers reach a program through Windows Firewall.
package firewall

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// Rules are the two rules of Windows Firewall that let other computers connect to a
// program with TCP: any computer on a private or a domain network, and only the
// computers of the same subnet on a public one. Windows calls a network public when it
// cannot identify it, and a network of hardware with no gateway often is.
//
// The rules name the program and not its ports, so they stay right when the ports
// change, and they open nothing for another program. Rules does not read or change a
// rule with another name.
type Rules struct {
	// Name is the start of the name of each rule.
	Name string
	// Program is the absolute path of the program, which has to exist.
	Program string
}

func (r Rules) known() string  { return r.Name + " (private and domain networks)" }
func (r Rules) public() string { return r.Name + " (public networks, same subnet)" }

// Set adds the rules with open, or replaces the ones that are there, and removes them
// without. The process needs the rights of an administrator. The function that Set
// returns puts back what was there. When Set fails to add a rule, it leaves none.
func (r Rules) Set(ctx context.Context, open bool) (undo func() error, err error) {
	existed, err := r.exist(ctx)
	if err != nil {
		return nil, err
	}
	if err = r.set(ctx, open); err != nil {
		return nil, err
	}
	return func() error { return r.set(context.WithoutCancel(ctx), existed) }, nil
}

func (r Rules) set(ctx context.Context, open bool) error {
	if err := r.Close(ctx); err != nil || !open {
		return err
	}
	// Windows Firewall cannot resolve a short name such as SYNNAX~1 in the folder of a
	// user, because its service does not have the rights of this process.
	program, err := filepath.EvalSymlinks(r.Program)
	if err != nil {
		return err
	}
	err = errors.Combine(
		add(ctx, program, r.known(), "profile=private,domain", "remoteip=any"),
		add(ctx, program, r.public(), "profile=public", "remoteip=localsubnet"),
	)
	if err != nil {
		return errors.Combine(err, r.Close(ctx))
	}
	return nil
}

// Close removes the rules. It does nothing when there are none. The process needs the
// rights of an administrator.
func (r Rules) Close(ctx context.Context) error {
	for _, name := range []string{r.known(), r.public()} {
		exists, err := ruleExists(ctx, name)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err = netsh(ctx, "delete", "rule", "name="+name, "dir=in"); err != nil {
			return err
		}
	}
	return nil
}

// exist reports whether both rules are there.
func (r Rules) exist(ctx context.Context) (bool, error) {
	known, err := ruleExists(ctx, r.known())
	if err != nil || !known {
		return false, err
	}
	return ruleExists(ctx, r.public())
}

func add(ctx context.Context, program, name string, scope ...string) error {
	return netsh(ctx, append([]string{
		"add", "rule", "name=" + name, "dir=in", "action=allow", "protocol=TCP",
		"program=" + program, "enable=yes",
	}, scope...)...)
}

// ruleExists reports whether there is an incoming rule with the given name. netsh
// answers in the language of Windows, and only its exit code tells.
func ruleExists(ctx context.Context, name string) (bool, error) {
	err := netsh(ctx, "show", "rule", "name="+name, "dir=in")
	if _, failed := errors.AsType[*exec.ExitError](err); failed {
		return false, nil
	}
	return err == nil, err
}

// netsh changes or reads the rules of Windows Firewall. Its error holds the reason that
// netsh gives, without the help on the command that comes after an empty line.
func netsh(ctx context.Context, args ...string) error {
	// Windows gives the folder, so no other program with the name can start instead.
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(
		ctx,
		filepath.Join(dir, "netsh.exe"),
		append([]string{"advfirewall", "firewall"}, args...)...,
	).CombinedOutput()
	text := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
	reason, _, _ := strings.Cut(text, "\n\n")
	return errors.Wrapf(err, "Windows Firewall: %s", reason)
}
