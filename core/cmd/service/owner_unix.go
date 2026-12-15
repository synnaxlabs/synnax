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
// other than root can change a directory of root on the way to dir, dir, or a directory
// in it, or if a user other than root and the user of dir owns one of them. The
// directories of the user of dir are its own to share.
//
// On Linux, the access ACL and the default ACL of a directory count with its mode bits.
// On other systems, only the mode bits count.
//
// On Linux, AsOwner switches the real and effective ids, so a process that f starts
// also runs as that user. It returns an error and does not run f when a thread of the
// process holds an ambient capability, which such a process would keep, or when a
// thread keeps a capability after the switch. On macOS and other systems, it switches
// only the effective ids, and a process that f starts keeps root as its real user.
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
	o, at, err := changer(dir)
	if err != nil {
		return err
	}
	if err = checkIn(at, dir, o); err != nil {
		return err
	}
	if o == nil {
		return f()
	}
	return o.advise(dir, o.run(f))
}

// idLock keeps calls of AsOwner from overlapping. The ids that AsOwner changes belong
// to the whole process, so no instance can own the lock, as with syscall.ForkLock.
var idLock sync.Mutex

// maxLinks is the most links that a path can pass on Linux.
const maxLinks = 40

// changer returns the user of the data directory dir: the first user other than root
// that can change a directory on the way to dir, or dir itself. A user can change a
// directory that it owns, and a file that it owns in a directory with the sticky bit.
// changer returns no user when only root can change each. It also returns the path of
// dir with no links, or "" when dir does not exist. It follows each link on the way,
// and returns an error when a user other than root can change a directory of root on
// the way or dir, or when a user other than root and the user of dir owns one of them.
func changer(dir string) (*owner, string, error) {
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
		st := fileStatus(info)
		name, ok := w.pop()
		if !ok {
			// The walk checked the last directory that exists before the names
			// that do not.
			if w.missing > 0 {
				return w.user, "", nil
			}
			if err = w.own(st, w.at, true); err != nil {
				return nil, "", err
			}
			if st.Uid == 0 {
				if err = checkShared(w.at, info, dir); err != nil {
					return nil, "", err
				}
			}
			return w.user, w.at, nil
		}
		if err = w.own(st, w.at, false); err != nil {
			return nil, "", err
		}
		if err = w.enter(info, name); err != nil {
			return nil, "", err
		}
	}
}

// way is a walk from the root directory to the data directory dir. at is the directory
// that it reached, and names are the names that it still has to enter. missing counts
// the directories below at that do not exist yet. user is the first user other than
// root that can change a directory that the way passed.
type way struct {
	dir     string
	at      string
	names   []string
	links   int
	missing int
	user    *owner
}

// own makes the user of st, the status of the file at path, the user of the way when
// the way has none. It returns an error when that user is neither root nor the user of
// the way. end is true when path is the data directory.
func (w *way) own(st *syscall.Stat_t, path string, end bool) error {
	if st.Uid == 0 || (w.user != nil && int(st.Uid) == w.user.uid) {
		return nil
	}
	o, err := lookupOwner(st)
	if err != nil {
		return err
	}
	if w.user == nil {
		w.user = &o
		return nil
	}
	if end {
		return errors.Newf(
			"%s owns the data directory %s, but %s can change a directory on the way "+
				"to it. Give all of it to one user, then run this command again",
			o.name,
			w.dir,
			w.user.name,
		)
	}
	return errors.Newf(
		"%s owns %s on the way to the data directory %s, but %s can change a directory "+
			"before it. Give all of it to one user, then run this command again",
		o.name,
		path,
		w.dir,
		w.user.name,
	)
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

// enter moves the way to name in w.at, the directory that info describes. In a
// directory of root that other users can change, it makes the user that owns name the
// user of the way, and returns an error when name does not exist or the directory has
// no sticky bit. A name that does not exist stands for a directory that root or the
// user of the way makes, so the names after it stay in that directory until a ..
// leaves it.
func (w *way) enter(info fs.FileInfo, name string) error {
	if w.missing > 0 {
		if name == ".." {
			w.missing--
		} else {
			w.missing++
		}
		return nil
	}
	if name == ".." {
		w.at = filepath.Dir(w.at)
		return nil
	}
	next := filepath.Join(w.at, name)
	entry, err := os.Lstat(next)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	if fileStatus(info).Uid == 0 {
		sh, err := shared(w.at, info)
		if err != nil {
			return err
		}
		if sh {
			if missing || info.Mode()&fs.ModeSticky == 0 {
				return errShared(w.at, w.dir)
			}
			if err = w.own(fileStatus(entry), next, false); err != nil {
				return err
			}
		}
	}
	if missing {
		w.missing = 1
		return nil
	}
	if entry.Mode()&fs.ModeSymlink == 0 {
		w.at = next
		return nil
	}
	return w.follow(next)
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

// checkIn returns an error when a user other than root and o can change a directory
// in at, the path with no links of the data directory dir, or a directory on the way
// to the target of a link in at, or in that target. o is nil when only root can change
// dir. An empty path holds nothing.
func checkIn(at, dir string, o *owner) error {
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
					return checkEntry(entry, path, dir, o)
				}
				user, target, err := changer(path)
				if err != nil {
					return err
				}
				if user != nil && (o == nil || user.uid != o.uid) {
					return errChanger(*user, path, dir, o)
				}
				return walk(target)
			},
		)
	}
	return walk(at)
}

// checkEntry returns an error when entry, at path in the data directory dir, is a
// directory that a user other than root and o can change.
func checkEntry(entry fs.DirEntry, path, dir string, o *owner) error {
	if !entry.IsDir() {
		return nil
	}
	info, err := entry.Info()
	if err != nil {
		return errors.Skip(err, fs.ErrNotExist)
	}
	st := fileStatus(info)
	if st.Uid == 0 {
		return checkShared(path, info, dir)
	}
	if o != nil && int(st.Uid) == o.uid {
		return nil
	}
	user, err := lookupOwner(st)
	if err != nil {
		return err
	}
	return errChanger(user, path, dir, o)
}

// errChanger returns the error for path, in the data directory dir, that user can
// change. o is the user that the command runs as on dir, and nil for root.
func errChanger(user owner, path, dir string, o *owner) error {
	if o == nil {
		return errors.Newf(
			"%s can change %s, but root owns the data directory %s. Give all of it to "+
				"one user, then run this command again",
			user.name,
			path,
			dir,
		)
	}
	return errors.Newf(
		"%s can change %s, but the command runs as %s on the data directory %s. Give "+
			"all of it to one user, then run this command again",
		user.name,
		path,
		o.name,
		dir,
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
	back, err := o.become()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, back()) }()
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
