// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit

import (
	"context"
	"encoding/json/v2"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// tree is the text of each file of a tree, or of one unit, by its path from there.
type tree map[string]string

// unit returns the files of the project in folder by their paths from there, or the
// Global files when folder is empty.
func (t tree) unit(folder string) tree {
	out := make(tree)
	for p, text := range t {
		if folder == "" {
			if !strings.HasPrefix(p, projectsFolder+"/") {
				out[p] = text
			}
		} else if strings.HasPrefix(p, folder+"/") {
			out[below(p, folder)] = text
		}
	}
	return out
}

// in returns t by the paths of its files when t is in folder.
func (t tree) in(folder string) tree {
	return lo.MapKeys(t, func(_, p string) string { return path.Join(folder, p) })
}

// inUse returns the folders that hold a file with records once t has files and lacks
// removed.
func (t tree) inUse(files tree, removed []string) set.Set[string] {
	kept := make(set.Set[string])
	keep := func(p string) {
		name := path.Base(p)
		if name == imex.FolderFilename || isNoRecord(name, false) {
			return
		}
		for dir := path.Dir(p); dir != "." && !kept.Contains(dir); dir = path.Dir(dir) {
			kept.Add(dir)
		}
	}
	gone := set.New(removed...)
	for p := range t {
		if !gone.Contains(p) {
			keep(p)
		}
	}
	for p := range files {
		keep(p)
	}
	return kept
}

// emptied returns the path of the file of each folder above removed that is not in
// kept. Some folders have no such file.
func emptied(kept set.Set[string], removed []string) []string {
	var names []string
	for _, p := range removed {
		for dir := path.Dir(p); dir != "." && !kept.Contains(dir); dir = path.Dir(dir) {
			names = append(names, path.Join(dir, imex.FolderFilename))
		}
	}
	return names
}

// below returns the path p, which is in folder, from there.
func below(p, folder string) string {
	return strings.TrimPrefix(strings.TrimPrefix(p, folder), "/")
}

// differs reports whether t and other hold other text at p, or only one has a file.
func (t tree) differs(other tree, p string) bool {
	a, inT := t[p]
	b, inOther := other[p]
	return inT != inOther || a != b
}

// repository is what the repository of the Core holds of the branch that it follows,
// from the folder of the configuration.
type repository struct {
	git git.Reader
	// folder is the folder of the configuration.
	folder string
	// own is the branch of the Core, theirs the one of the remote as the last fetch
	// left it, and base the last commit that both come from. The Core has no other
	// branch, so each one is empty before the first commit.
	own, theirs, base tree
	// head is what the followed branch holds once a push took the commits of the Core.
	head tree
	lastCommits
}

// lastCommits are the commits that the units last applied or pushed.
type lastCommits struct {
	// commits holds each commit by its project. The zero key is the one of the Global
	// tier.
	commits map[project.Key]commit.Commit
	// claimed are the folders of the projects of commits.
	claimed set.Set[string]
}

// readLastCommits reads the commits of the units as snap holds them.
func (s *Service) readLastCommits(
	ctx context.Context,
	snap gorp.Snapshot,
) (lastCommits, error) {
	var stored []commit.Commit
	if err := s.cfg.Commit.NewRetrieve().
		Entries(&stored).
		Exec(ctx, snap); err != nil {
		return lastCommits{}, err
	}
	l := lastCommits{
		commits: make(map[project.Key]commit.Commit, len(stored)),
		claimed: make(set.Set[string], len(stored)),
	}
	for _, c := range stored {
		if c.Project == nil {
			l.commits[project.Key{}] = c
			continue
		}
		l.commits[*c.Project] = c
		l.claimed.Add(c.Path)
	}
	return l, nil
}

// readRepository reads the branch f as snap holds it.
func (s *Service) readRepository(
	ctx context.Context,
	snap gorp.Snapshot,
	f remote.Followed,
) (*repository, error) {
	r := &repository{git: s.cfg.Git.NewReader(snap), folder: f.Remote.Folder}
	var (
		base  = f.Theirs
		trees = make(map[git.Hash]tree)
		err   error
	)
	if f.Own != f.Theirs && f.Theirs != "" {
		if base, err = r.git.MergeBase(ctx, f.Own, f.Theirs); err != nil {
			return nil, err
		}
	}
	for _, hash := range []git.Hash{f.Own, f.Theirs, base} {
		if _, ok := trees[hash]; ok {
			continue
		}
		if trees[hash], err = r.read(ctx, hash, ""); err != nil {
			return nil, err
		}
	}
	r.own, r.theirs, r.base = trees[f.Own], trees[f.Theirs], trees[base]
	r.head = join(r.base, r.own, r.theirs)
	if text, ok := r.head[imex.FormatFilename]; ok {
		if err = imex.CheckTreeFormat(text); err != nil {
			return nil, errors.Wrap(err, imex.FormatFilename)
		}
	}
	if r.lastCommits, err = s.readLastCommits(ctx, snap); err != nil {
		return nil, err
	}
	// The caller reads the commits of the units by their hashes, also after snap ends.
	r.git = s.cfg.Git.NewReader(s.cfg.DB)
	return r, nil
}

// join returns theirs with the changes from base to own. It returns own when both
// changed one file, because a push then sends own to a branch of its own.
func join(base, own, theirs tree) tree {
	joined := maps.Clone(theirs)
	if joined == nil {
		joined = make(tree, len(own))
	}
	for _, t := range []tree{base, own} {
		for p := range t {
			if !own.differs(base, p) || !own.differs(theirs, p) {
				continue
			}
			if theirs.differs(base, p) {
				return own
			}
			if text, ok := own[p]; ok {
				joined[p] = text
			} else {
				delete(joined, p)
			}
		}
	}
	return joined
}

// read returns the files that the commit hash has in folder, by their paths from there.
// An empty hash has none, and neither does a commit that the Core does not hold.
func (r *repository) read(
	ctx context.Context,
	hash git.Hash,
	folder string,
) (tree, error) {
	if hash == "" {
		return nil, nil
	}
	t, err := readTree(ctx, r.git, hash, r.folder, folder)
	return t, errors.Skip(err, query.ErrNotFound)
}

// readTree returns the files that the commit hash has in folder of the configuration in
// root, by their paths from folder. It returns an error wrapping query.ErrNotFound when
// the Core does not hold the commit.
func readTree(
	ctx context.Context,
	r git.Reader,
	hash git.Hash,
	root, folder string,
) (tree, error) {
	root = path.Join(root, folder)
	files, err := r.Files(ctx, hash, root)
	if err != nil {
		return nil, err
	}
	out := make(tree, len(files))
	for p, text := range files {
		out[below(p, root)] = text
	}
	return out, nil
}

// versions are the files of one unit in the trees of a repository, by their paths from
// the folder of the unit.
type versions struct {
	base, own, theirs, head tree
	// stored are the files at the last commit of the unit.
	stored tree
}

// versionsOf returns the versions of the project p, or of the Global tier when p is
// nil.
func (r *repository) versionsOf(
	ctx context.Context,
	p *project.Project,
) (versions, error) {
	if p == nil {
		stored, err := r.read(ctx, r.commits[project.Key{}].Hash, "")
		if err != nil {
			return versions{}, err
		}
		return versions{
			base:   r.base.unit(""),
			own:    r.own.unit(""),
			theirs: r.theirs.unit(""),
			head:   r.head.unit(""),
			stored: stored.unit(""),
		}, nil
	}
	in := func(t tree) tree {
		if folder := r.folderOf(*p, t); folder != "" {
			return t.unit(folder)
		}
		return nil
	}
	last := r.commits[p.Key]
	stored, err := r.read(ctx, last.Hash, last.Path)
	if err != nil {
		return versions{}, err
	}
	return versions{
		base:   in(r.base),
		own:    in(r.own),
		theirs: in(r.theirs),
		head:   in(r.head),
		stored: stored,
	}, nil
}

// awaitsPush reports whether a commit of the Core that the remote does not have changed
// one of paths.
func (v versions) awaitsPush(paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool {
		return v.own.differs(v.base, p)
	})
}

// isConflict reports whether the remote changed one of paths after the last commit of
// the unit.
func (v versions) isConflict(paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool {
		return v.theirs.differs(v.stored, p)
	})
}

// folderOf returns the folder that p has in t: the one of its last commit, or else one
// whose project file names p and that no other project has. It is empty when t has
// none.
func (l lastCommits) folderOf(p project.Project, t tree) string {
	if c, ok := l.commits[p.Key]; ok {
		if _, ok = t[path.Join(c.Path, projectFile)]; ok {
			return c.Path
		}
	}
	for _, folder := range t.projects(p.Name) {
		if !l.claimed.Contains(folder) {
			return folder
		}
	}
	return ""
}

// projects returns the folders whose project file has name, in order.
func (t tree) projects(name string) []string {
	var folders []string
	for p, text := range t {
		folder := path.Dir(p)
		if path.Base(p) == projectFile && path.Dir(folder) == projectsFolder &&
			nameOf(text) == name {
			folders = append(folders, folder)
		}
	}
	slices.Sort(folders)
	return folders
}

// nameOf returns the name in the text of a project file, or none when it is not valid.
func nameOf(text string) string {
	var named struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(text), &named) != nil {
		return ""
	}
	return named.Name
}

// newFolder returns a folder for a project that the branch does not have: want, or the
// first one with a number that nothing else has.
func (r *repository) newFolder(want string) (string, error) {
	var taken []string
	for folder := range r.claimed {
		taken = append(taken, path.Base(folder))
	}
	for p := range r.head {
		if rest, ok := strings.CutPrefix(p, projectsFolder+"/"); ok {
			name, _, _ := strings.Cut(rest, "/")
			taken = append(taken, name)
		}
	}
	name, err := imex.NewClaims(taken...).Folder(path.Base(want))
	if err != nil {
		return "", err
	}
	return path.Join(projectsFolder, name), nil
}
