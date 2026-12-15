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
	"sync"
	"syscall"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// AsOwner runs f as the user of the data directory dir, when root runs the command and
// that user is not root. The user of dir is the first user other than root that can
// change a directory on the way to dir, or dir itself. f then has the access of that
// user, and each file that it writes belongs to that user, as a file that the Core
// service writes does. AsOwner only runs f when another user runs the command, or when
// only root can change dir and the directories in it.
//
// When root runs the command, AsOwner returns an error and does not run f if a user
// other than root can change a directory of root on the way to dir, if a user other
// than root and the user of dir owns dir, or if root owns dir and another user can
// change a directory in it.
//
// On Linux, the access ACL and the default ACL of a directory count with its mode bits.
// On other systems, only the mode bits count.
//
// The whole process is that user until f returns, so AsOwner returns an error, and does
// not run f, while another call has not returned, as inside the function of that call.
// It also returns an error when the process cannot become root again, also after an f
// that succeeds.
func AsOwner(dir string, f func() error) error {
	if !idLock.TryLock() {
		return errors.New("another call of AsOwner has not returned")
	}
	defer idLock.Unlock()
	if os.Geteuid() != 0 {
		return f()
	}
	st, at, err := changer(dir)
	if err != nil {
		return err
	}
	if st == nil {
		if err = rootOnly(at, dir); err != nil {
			return err
		}
		return f()
	}
	o, err := lookupOwner(st)
	if err != nil {
		return err
	}
	if err = o.checkData(dir); err != nil {
		return err
	}
	return o.advise(dir, o.run(f))
}

// idLock keeps calls of AsOwner from overlapping. The ids that AsOwner changes belong
// to the whole process, so no instance can own the lock, as with syscall.ForkLock.
var idLock sync.Mutex

// maxLinks is the most links that a path can pass on Linux.
const maxLinks = 40

// changer returns the status of the first directory on the way to dir, or of dir, that
// a user other than root can change. A user can change a directory that it owns, and a
// file that it owns in a directory with the sticky bit. When only root can change each,
// changer returns the path of dir with no links, or "" when dir does not exist. It
// follows each link on the way, and returns an error when a user other than root can
// change a directory of root on the way.
func changer(dir string) (*syscall.Stat_t, string, error) {
	if !filepath.IsAbs(dir) {
		wd, err := os.Getwd()
		if err != nil {
			return nil, "", err
		}
		// A clean would drop a ".." that the walk must take from the real directory,
		// after the link before it.
		dir = wd + "/" + dir
	}
	w := &way{dir: dir, at: "/", names: strings.Split(dir, "/")}
	for {
		info, err := os.Lstat(w.at)
		if err != nil {
			return nil, "", err
		}
		if st := fileStatus(info); st.Uid != 0 {
			return st, "", nil
		}
		name, ok := w.pop()
		if !ok {
			if w.missing > 0 {
				return nil, "", nil
			}
			if err = checkShared(w.at, info, dir); err != nil {
				return nil, "", err
			}
			return nil, w.at, nil
		}
		st, err := w.enter(info, name)
		if st != nil || err != nil {
			return st, "", err
		}
	}
}

// way is a walk from the root directory to the data directory dir. at is the directory
// that it reached, and names are the names that it still has to enter. missing counts
// the directories below at that do not exist yet.
type way struct {
	dir     string
	at      string
	names   []string
	links   int
	missing int
}

// pop returns the next name on the way, and false at its end.
func (w *way) pop() (string, bool) {
	for len(w.names) > 0 {
		name := w.names[0]
		w.names = w.names[1:]
		if name != "" && name != "." {
			return name, true
		}
	}
	return "", false
}

// enter moves the way to name in w.at, a directory that only its owner root and the
// users that info allows can change. It returns the status of name when a user other
// than root can change it. A name that does not exist stands for a directory that root
// makes, so the names after it stay in that directory until a .. leaves it.
func (w *way) enter(info fs.FileInfo, name string) (*syscall.Stat_t, error) {
	if w.missing > 0 {
		if name == ".." {
			w.missing--
		} else {
			w.missing++
		}
		return nil, nil
	}
	if name == ".." {
		w.at = filepath.Dir(w.at)
		return nil, nil
	}
	next := filepath.Join(w.at, name)
	entry, err := os.Lstat(next)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return nil, err
	}
	sh, err := shared(w.at, info)
	if err != nil {
		return nil, err
	}
	if sh {
		if missing || info.Mode()&fs.ModeSticky == 0 {
			return nil, errShared(w.at, w.dir)
		}
		if st := fileStatus(entry); st.Uid != 0 {
			return st, nil
		}
	}
	if missing {
		w.missing = 1
		return nil, nil
	}
	if entry.Mode()&fs.ModeSymlink == 0 {
		w.at = next
		return nil, nil
	}
	return nil, w.follow(next)
}

// follow puts the target of the link at path in front of the names on the way.
func (w *way) follow(path string) error {
	if w.links++; w.links > maxLinks {
		return errors.Newf("%s passes more than %d links", w.dir, maxLinks)
	}
	target, err := os.Readlink(path)
	if err != nil {
		return err
	}
	if filepath.IsAbs(target) {
		w.at = "/"
	}
	w.names = append(strings.Split(target, "/"), w.names...)
	return nil
}

// shared reports whether users other than root and the owner of the directory info at
// path can change the files in it: any user, the users of a group other than root's, or
// a user or group that an ACL of it names.
func shared(path string, info fs.FileInfo) (bool, error) {
	perm := info.Mode().Perm()
	if perm&0o002 != 0 {
		return true, nil
	}
	st := fileStatus(info)
	byACL, ok, err := aclShared(path, st)
	if err != nil || byACL || ok {
		return byACL, err
	}
	return perm&0o020 != 0 && st.Gid != 0, nil
}

// checkShared returns errShared when shared reports the directory info at path in the
// data directory dir.
func checkShared(path string, info fs.FileInfo, dir string) error {
	sh, err := shared(path, info)
	if err != nil || !sh {
		return err
	}
	return errShared(path, dir)
}

func errShared(at, dir string) error {
	return errors.Newf(
		"users other than its owner can change %s, so root runs no command on %s",
		at,
		dir,
	)
}

// rootOnly returns an error when a user other than root can change a directory in at,
// the path with no links of the data directory dir, or a directory on the way to the
// target of a link in at, or in that target. An empty path holds nothing.
func rootOnly(at, dir string) error {
	seen := make(set.Set[string])
	var walk func(from string) error
	walk = func(from string) error {
		if from == "" || seen.Contains(from) {
			return nil
		}
		seen.Add(from)
		return filepath.WalkDir(
			from,
			func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return errors.Skip(err, fs.ErrNotExist)
				}
				if entry.Type()&fs.ModeSymlink == 0 {
					return checkEntry(entry, path, dir)
				}
				st, target, err := changer(path)
				if err != nil {
					return err
				}
				if st != nil {
					return errChanger(st, path, dir)
				}
				return walk(target)
			},
		)
	}
	return walk(at)
}

// checkEntry returns an error when entry, at path in the data directory dir of root, is
// a directory that a user other than root can change.
func checkEntry(entry fs.DirEntry, path, dir string) error {
	if !entry.IsDir() {
		return nil
	}
	info, err := entry.Info()
	if err != nil {
		return errors.Skip(err, fs.ErrNotExist)
	}
	if st := fileStatus(info); st.Uid != 0 {
		return errChanger(st, path, dir)
	}
	return checkShared(path, info, dir)
}

// errChanger returns the error for path, in the data directory dir of root, that the
// user of st can change.
func errChanger(st *syscall.Stat_t, path, dir string) error {
	o, err := lookupOwner(st)
	if err != nil {
		return err
	}
	return errors.Newf(
		"%s can change %s, but root owns the data directory %s. Give all of it to one "+
			"user, then run this command again",
		o.name,
		path,
		dir,
	)
}

// checkData returns an error when a user other than root and o owns the data directory
// dir.
func (o owner) checkData(dir string) error {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	st := fileStatus(info)
	if st.Uid == 0 || int(st.Uid) == o.uid {
		return nil
	}
	data, err := lookupOwner(st)
	if err != nil {
		return err
	}
	return errors.Newf(
		"%s owns the data directory %s, but %s can change a directory on the way to it. "+
			"Give all of it to one user, then run this command again",
		data.name,
		dir,
		o.name,
	)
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

func lookupOwner(st *syscall.Stat_t) (owner, error) {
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
// a directory of o, when another user owns path or a directory that holds it. The way
// goes up to the data directory dir, or to the target of a link in dir, such as a store
// on another disk. One command then gives o all of it. It returns false when there is
// none, when path is in neither, or when a plain command cannot give it to o alone, as
// for a file with several names.
func (o owner) foreign(dir, path string) (string, bool) {
	// chown -R follows no link, so the result names the real place of the file.
	dir, dirErr := filepath.EvalSymlinks(dir)
	path, err := filepath.EvalSymlinks(path)
	if err = errors.Join(dirErr, err); err != nil {
		return "", false
	}
	top, ok := storeOf(dir, path)
	if !ok {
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
	for {
		parent := filepath.Dir(path)
		in, err := ownerOf(parent)
		if err != nil {
			return "", false
		}
		other = other || int(st.Uid) != o.uid
		if other && int(in.Uid) == o.uid {
			found = path
		}
		if path == top || parent == path {
			break
		}
		path, st = parent, in
	}
	plain := plainWord.MatchString(o.name) && plainWord.MatchString(found)
	return found, plain && !strings.HasPrefix(dir, found+"/")
}

// storeOf returns dir, a real data directory, or the real target of a link in dir, that
// holds the real path path. It returns the deepest one, and false when none holds path.
func storeOf(dir, path string) (string, bool) {
	tops := []string{dir}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink == 0 {
			continue
		}
		target, err := filepath.EvalSymlinks(filepath.Join(dir, entry.Name()))
		if err == nil {
			tops = append(tops, target)
		}
	}
	var top string
	for _, t := range tops {
		if (path == t || strings.HasPrefix(path, t+"/")) && len(t) > len(top) {
			top = t
		}
	}
	return top, top != ""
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
