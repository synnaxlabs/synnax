// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build unix

package service

import (
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/synnaxlabs/x/errors"
)

// AsOwner runs f as the user that owns the directory dir, when root runs the command
// and another user owns dir. f then has the access of that user, and each file that it
// writes belongs to that user, as a file that the Core service writes does. In every
// other case, AsOwner only runs f.
//
// The whole process is that user until f returns. AsOwner returns an error when the
// process cannot become root again, also after an f that succeeds.
func AsOwner(dir string, f func() error) error {
	if os.Geteuid() != 0 {
		return f()
	}
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return f()
	}
	if err != nil {
		return err
	}
	if fileStatus(info).Uid == 0 {
		return f()
	}
	o, err := lookupOwner(info)
	if err != nil {
		return err
	}
	return o.advise(dir, o.run(f))
}

// owner is the user that owns a data directory, with the groups that a service of that
// user has.
type owner struct {
	name     string
	uid, gid int
	groups   []int
}

// noGroup is the group of the user nobody on most systems. It owns no file.
const noGroup = 65534

func lookupOwner(info fs.FileInfo) (owner, error) {
	st := fileStatus(info)
	id := strconv.FormatUint(uint64(st.Uid), 10)
	account, err := user.LookupId(id)
	if _, unknown := errors.AsType[user.UnknownUserIdError](err); unknown {
		// A container can run the Core as a user with no account. It then takes the
		// group of the directory, unless that is root.
		gid := int(st.Gid)
		if gid == 0 {
			gid = noGroup
		}
		return owner{name: id, uid: int(st.Uid), gid: gid, groups: []int{gid}}, nil
	}
	if err != nil {
		return owner{}, err
	}
	o := owner{name: account.Username, uid: int(st.Uid)}
	if o.gid, err = strconv.Atoi(account.Gid); err != nil {
		return owner{}, err
	}
	ids, err := account.GroupIds()
	if err != nil {
		return owner{}, err
	}
	for _, id := range ids {
		group, err := strconv.Atoi(id)
		if err != nil {
			return owner{}, err
		}
		o.groups = append(o.groups, group)
	}
	// macOS refuses more groups.
	if runtime.GOOS == "darwin" {
		o.groups = o.groups[:min(len(o.groups), 16)]
	}
	return o, nil
}

// run runs f as o and returns its error. It returns an error when the process cannot
// become o, and then does not run f, or when it cannot become root again.
func (o owner) run(f func() error) (err error) {
	gid := os.Getegid()
	groups, err := syscall.Getgroups()
	if err != nil {
		return err
	}
	// Only root can set the groups, so the user changes last, and back first. The saved
	// user ID stays root, which lets the process become root again.
	if err = syscall.Setgroups(o.groups); err != nil {
		return errors.Wrapf(err, "failed to take the groups of %s", o.name)
	}
	defer func() {
		err = errors.Join(err, errors.Wrap(
			errors.Join(
				syscall.Seteuid(0),
				syscall.Setegid(gid),
				syscall.Setgroups(groups),
			),
			"failed to run as root again",
		))
	}()
	if err = syscall.Setegid(o.gid); err != nil {
		return errors.Wrapf(err, "failed to take the group of %s", o.name)
	}
	if err = syscall.Seteuid(o.uid); err != nil {
		return errors.Wrapf(err, "failed to run as %s", o.name)
	}
	return f()
}

// plainWord matches a user name or a path that a shell reads as one word.
var plainWord = regexp.MustCompile(`^[\w./+-]+$`)

// advise adds to err, an error of a function that ran as o on the data directory dir,
// the command that gives o the files that o could not open. An earlier command that ran
// as root can leave such files, and they stop the Core too.
func (o owner) advise(dir string, err error) error {
	path, ok := deniedPath(err)
	if !ok {
		return err
	}
	if path, ok = o.foreign(dir, path); !ok {
		return err
	}
	return errors.Wrapf(
		err,
		"%s does not own all of %s. Run `chown -R %s %s` as root, then run this "+
			"command again",
		o.name,
		path,
		o.name,
		path,
	)
}

// foreign returns the highest file or directory on the way to path that is directly in
// a directory of o, when another user owns path or a directory that holds it. One
// command then gives o all of it. It returns false when there is none, when the result
// holds more than the data directory dir, or when a plain command cannot give it to o
// alone, as for a file with several names.
func (o owner) foreign(dir, path string) (string, bool) {
	// chown -R follows no link, so the result names the real place of the file.
	dir, dirErr := filepath.EvalSymlinks(dir)
	path, err := filepath.EvalSymlinks(path)
	if err = errors.Join(dirErr, err); err != nil {
		return "", false
	}
	st, err := ownerOf(path)
	if err != nil || (st.Mode&syscall.S_IFMT != syscall.S_IFDIR && st.Nlink > 1) {
		return "", false
	}
	var (
		found string
		other bool
	)
	for parent := filepath.Dir(path); parent != path; parent = filepath.Dir(path) {
		in, err := ownerOf(parent)
		if err != nil {
			return "", false
		}
		other = other || int(st.Uid) != o.uid
		if other && int(in.Uid) == o.uid {
			found = path
		}
		path, st = parent, in
	}
	plain := plainWord.MatchString(o.name) && plainWord.MatchString(found)
	return found, plain && !strings.HasPrefix(dir, found+"/")
}

// deniedPath returns the path of the file that err says the process may not open or
// move, or of its directory when the file does not exist.
func deniedPath(err error) (string, bool) {
	if !errors.Is(err, fs.ErrPermission) {
		return "", false
	}
	var path string
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		path = pathErr.Path
	} else if linkErr, ok := errors.AsType[*os.LinkError](err); ok {
		path = linkErr.Old
	}
	if !filepath.IsAbs(path) {
		return "", false
	}
	if _, err = os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		path = filepath.Dir(path)
	}
	return path, true
}

func ownerOf(path string) (*syscall.Stat_t, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	return fileStatus(info), nil
}

func fileStatus(info fs.FileInfo) *syscall.Stat_t {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		panic(fmt.Sprintf("file info of %s is a %T", info.Name(), info.Sys()))
	}
	return st
}
