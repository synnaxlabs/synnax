// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil serves real Git repositories over HTTPS and SSH to specs. It uses
// the git command, so a spec sees the protocol of Git itself.
package testutil

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

// Path is the path of a Repository on its servers.
const Path = "/fridge/rig.git"

// Repository is a bare Git repository in a temporary folder.
type Repository struct {
	// root is the folder that the servers serve.
	root string
	// work holds the files of the next commit.
	work string
}

// NewRepository creates an empty repository. The spec that calls it removes it.
func NewRepository() Repository {
	ginkgo.GinkgoHelper()
	r := Repository{root: ginkgo.GinkgoT().TempDir(), work: ginkgo.GinkgoT().TempDir()}
	gomega.Expect(os.MkdirAll(r.dir(), 0o750)).To(gomega.Succeed())
	r.Git(nil, "init", "--quiet", "--bare", "--initial-branch=main")
	// A cleanup after a commit goes on in the background and can outlast the spec.
	r.Git(nil, "config", "maintenance.auto", "false")
	// Without this, Git takes no push over HTTPS.
	r.Git(nil, "config", "http.receivepack", "true")
	return r
}

// Hook makes git run a shell script at the hook with name, such as pre-receive, which
// refuses a push when it fails. The pusher sees what the script prints.
func (r Repository) Hook(name, script string) {
	ginkgo.GinkgoHelper()
	p := filepath.Join(r.dir(), "hooks", name)
	gomega.Expect(os.MkdirAll(filepath.Dir(p), 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o600)).
		To(gomega.Succeed())
	gomega.Expect(os.Chmod(p, 0o700)).To(gomega.Succeed())
}

func (r Repository) dir() string { return filepath.Join(r.root, filepath.FromSlash(Path)) }

// Git runs a git command on the repository with stdin and returns what it prints,
// without the space around it.
func (r Repository) Git(stdin io.Reader, args ...string) string {
	ginkgo.GinkgoHelper()
	return strings.TrimSpace(r.git(stdin, args...))
}

func (r Repository) git(stdin io.Reader, args ...string) string {
	ginkgo.GinkgoHelper()
	var stdout, stderr strings.Builder
	cmd := exec.Command("git", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &stdout, &stderr
	cmd.Env = append(gitEnv(), "GIT_DIR="+r.dir())
	gomega.Expect(cmd.Run()).To(gomega.Succeed(), "%s", &stderr)
	return stdout.String()
}

// gitEnv returns an environment in which git reads no settings of this computer.
func gitEnv() []string {
	return append(
		os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Ada",
		"GIT_AUTHOR_EMAIL=ada@example.com",
		"GIT_COMMITTER_NAME=Ada",
		"GIT_COMMITTER_EMAIL=ada@example.com",
	)
}

// Commit writes files, by path, into a new commit on the branch that is checked out,
// main at first. It returns the hash of the commit.
func (r Repository) Commit(files map[string]string) string {
	ginkgo.GinkgoHelper()
	for name, content := range files {
		p := filepath.Join(r.work, filepath.FromSlash(name))
		gomega.Expect(os.MkdirAll(filepath.Dir(p), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(p, []byte(content), 0o600)).To(gomega.Succeed())
	}
	work := "--work-tree=" + r.work
	r.Git(nil, work, "add", "--all")
	r.Git(nil, work, "commit", "--quiet", "--allow-empty", "--message=Change the rig")
	return r.Git(nil, "rev-parse", "HEAD")
}

// Remove deletes the files at paths in a new commit, as Commit makes it.
func (r Repository) Remove(paths ...string) string {
	ginkgo.GinkgoHelper()
	for _, p := range paths {
		gomega.Expect(os.Remove(filepath.Join(r.work, filepath.FromSlash(p)))).
			To(gomega.Succeed())
	}
	return r.Commit(nil)
}

// CommitLost commits files, then moves the branch back, so that no branch holds the
// commit. A squash merge leaves the commits of a pull request like this. It returns the
// hash of the commit. The repository must hold a commit before.
func (r Repository) CommitLost(files map[string]string) string {
	ginkgo.GinkgoHelper()
	before := r.Git(nil, "rev-parse", "HEAD")
	lost := r.Commit(files)
	r.Git(nil, "update-ref", "HEAD", before)
	return lost
}

// GiveAnyCommit lets the servers give a commit that no branch holds, as GitHub and
// GitLab do. Without it, they give only commits at the head of a branch.
func (r Repository) GiveAnyCommit() {
	ginkgo.GinkgoHelper()
	r.Git(nil, "config", "uploadPack.allowAnySHA1InWant", "true")
}

// Pack returns the pack that Git makes of revisions, as git rev-list reads them.
func (r Repository) Pack(revisions ...string) io.Reader {
	ginkgo.GinkgoHelper()
	return strings.NewReader(r.git(
		strings.NewReader(strings.Join(revisions, "\n")),
		"pack-objects", "--quiet", "--revs", "--stdout",
	))
}

// Objects returns the hash of each object that revision reaches.
func (r Repository) Objects(revision string) []string {
	ginkgo.GinkgoHelper()
	return strings.Fields(r.Git(
		nil, "rev-list", "--objects", "--no-object-names", revision,
	))
}

// Receive stores the objects of a pack and checks that commit and each object that it
// reaches are there.
func (r Repository) Receive(pack io.Reader, commit string) {
	ginkgo.GinkgoHelper()
	r.Git(pack, "index-pack", "--stdin")
	r.Git(nil, "fsck", "--strict", commit)
}

// gitPath returns the path of the git command.
func gitPath() string {
	ginkgo.GinkgoHelper()
	return MustSucceed(exec.LookPath("git"))
}
