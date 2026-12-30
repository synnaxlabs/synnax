// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

// Package older finds the data of a Core that a person started by hand, and sends it to
// the installed Core. It has the rights of the person, and it changes nothing in the
// folder of that Core.
package older

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// oldConfigPath is the config file that a Core up to 0.62 reads by default. On
	// Windows, it is on the current disk of the Core.
	oldConfigPath = "/usr/local/synnax/config.yaml"
	// dataName is the folder that a Core uses by default, in its working folder.
	dataName = "synnax-data"
)

// Config says where Find looks.
type Config struct {
	// Home is the home folder of the person.
	//
	// [REQUIRED]
	Home string
	// ConfigPath is the config file that a Core up to 0.62 reads by default.
	//
	// [REQUIRED]
	ConfigPath string
	// Places are where Find searches for folders with the default name.
	//
	// [OPTIONAL]
	Places Places
	// Processes returns the processes that can be a Core.
	//
	// [REQUIRED]
	Processes func(context.Context) ([]Process, error)
	// Installed are the data folders of the installed Core, which do not count.
	//
	// [OPTIONAL]
	Installed []string
	// Timeout is how long each source of folders, and the size of a folder, may take.
	//
	// [REQUIRED]
	Timeout time.Duration
	// AccessTimeout is how long each first look into a folder may take. macOS asks the
	// person before a program can open some folders.
	//
	// [REQUIRED]
	AccessTimeout time.Duration
}

// System returns the config that searches this computer for the user of this process.
func System() (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, err
	}
	places, err := systemPlaces()
	if err != nil {
		return Config{}, err
	}
	return Config{
		Home:          home,
		ConfigPath:    oldConfigPath,
		Places:        places,
		Processes:     systemProcesses,
		Timeout:       10 * time.Second,
		AccessTimeout: time.Minute,
	}, nil
}

func (c Config) validate() error {
	v := validate.New()
	v.NotEmptyString("home", c.Home)
	v.NotEmptyString("config_path", c.ConfigPath)
	v.NotNil("processes", c.Processes)
	v.Positive("timeout", c.Timeout)
	v.Positive("access_timeout", c.AccessTimeout)
	return v.Error()
}

// Find returns each folder with the data of a Core that a person started by hand. The
// ones that a Core works with now come first, then the ones with the latest use. The
// folders of the installed Core and of the Core of Synnax Desktop do not count.
//
// What fails or takes too long hides nothing else: Find writes a warning to out. When
// it found no folder, it returns the errors instead.
func Find(
	ctx context.Context,
	out io.Writer,
	cfg Config,
) ([]installation.OlderData, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	candidates, problems := cfg.ask(ctx, append(cfg.known(), source{
		does: "search for folders named " + dataName,
		find: cfg.findFolders,
	}))
	folders := make([]*folder, len(candidates))
	unread := make([]error, len(candidates))
	var wg sync.WaitGroup
	for i, from := range candidates {
		wg.Go(func() {
			var err error
			folders[i], err = cfg.look(ctx, from)
			if folders[i] != nil && err == nil {
				err = cfg.weigh(ctx, folders[i])
			}
			unread[i] = errors.Wrapf(err, "failed to read all of %s", from.path)
		})
	}
	wg.Wait()
	problems = errors.Join(problems, errors.Join(unread...))
	found := lo.Map(cfg.older(folders), func(f *folder, _ int) installation.OlderData {
		return f.record()
	})
	if problems == nil {
		return found, nil
	}
	if len(found) == 0 {
		return nil, problems
	}
	_, err := fmt.Fprintf(out, "Warning: the list can miss a folder: %v\n", problems)
	if err != nil {
		return nil, err
	}
	return found, nil
}

// candidate is a folder that can hold the data of a Core.
type candidate struct {
	path string
	// settings is nil when the settings of the Core are not known.
	settings *settings
	// process is nil when no Core that runs named the folder.
	process *uint32
	// desktop is whether the folder belongs to the Core of Synnax Desktop.
	desktop bool
}

// merge adds what o knows about the same folder to c.
func (c *candidate) merge(o candidate) {
	if c.settings == nil {
		c.settings = o.settings
	}
	if c.process == nil {
		c.process = o.process
	}
	c.desktop = c.desktop || o.desktop
}

// source is a way to find folders. It can give candidates and then fail.
type source struct {
	find func(ctx context.Context, found func(candidate)) error
	does string
}

// known returns the sources that know the settings of a Core. The first one knows the
// most about a folder.
func (c Config) known() []source {
	return []source{
		{does: "look for a Core that runs", find: c.findCores},
		{does: "read the config file of an older Core", find: c.findConfigFiles},
	}
}

// ask asks each source, and returns each path once. A source that fails or takes too
// long still gives what it found.
func (c Config) ask(
	ctx context.Context,
	sources []source,
) (all []candidate, problems error) {
	lists := make([]list, len(sources))
	failed := make([]error, len(sources))
	var wg sync.WaitGroup
	for i, s := range sources {
		wg.Go(func() {
			_, err := within(
				ctx,
				c.Timeout,
				func(ctx context.Context) (struct{}, error) {
					return struct{}{}, s.find(ctx, lists[i].add)
				},
			)
			failed[i] = errors.Wrapf(err, "failed to %s", s.does)
		})
	}
	wg.Wait()
	for i := range lists {
		for _, found := range lists[i].read() {
			same := slices.IndexFunc(all, func(a candidate) bool {
				return a.path == found.path
			})
			if same < 0 {
				all = append(all, found)
			} else {
				all[same].merge(found)
			}
		}
	}
	return all, errors.Join(failed...)
}

// list collects candidates, also while a source that takes too long still adds to it.
type list struct {
	mu    sync.Mutex
	found []candidate
}

func (l *list) add(c candidate) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.found = append(l.found, c)
}

func (l *list) read() []candidate {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.found)
}

// errSlow marks the error of within for a limit that passed.
var errSlow = errors.New("it took too long")

// within returns what do returns, or an error when do takes longer than limit. A call
// of the operating system can hang, such as on a disk of the network, and then do goes
// on in the background.
func within[T any](
	ctx context.Context,
	limit time.Duration,
	do func(context.Context) (T, error),
) (T, error) {
	type result struct {
		value T
		err   error
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	results := make(chan result, 1)
	go func() {
		value, err := do(limited)
		results <- result{value: value, err: err}
	}()
	var r result
	select {
	case r = <-results:
	case <-limited.Done():
		r.err = limited.Err()
	}
	if errors.Is(r.err, context.DeadlineExceeded) && ctx.Err() == nil {
		r.err = errors.Mark(errors.Newf("it took longer than %s", limit), errSlow)
	}
	return r.value, r.err
}

// older returns each folder once, in the order for the person, without nil and without
// the folders of the installed Core and of the Core of Synnax Desktop.
func (c Config) older(folders []*folder) []*folder {
	unique := make([]*folder, 0, len(folders))
	for _, f := range folders {
		if f == nil {
			continue
		}
		// Two paths can name one folder, such as through a link.
		same := slices.IndexFunc(unique, func(u *folder) bool {
			return os.SameFile(u.info, f.info)
		})
		if same < 0 {
			unique = append(unique, f)
		} else {
			unique[same].merge(f.candidate)
		}
	}
	unique = slices.DeleteFunc(unique, func(f *folder) bool {
		return f.desktop || c.isInstalled(f)
	})
	slices.SortFunc(unique, func(a, b *folder) int {
		if a.running() != b.running() {
			return lo.Ternary(a.running(), -1, 1)
		}
		if order := b.written.Compare(a.written); order != 0 {
			return order
		}
		return strings.Compare(a.path, b.path)
	})
	return unique
}

// isInstalled reports whether the installed Core has its data in f.
func (c Config) isInstalled(f *folder) bool {
	return slices.ContainsFunc(c.Installed, f.isAt)
}

// resolve returns the absolute form of a path that a Core got, or false when that needs
// the working folder dir of the Core, which is empty when it is not known.
func resolve(dir, path string) (string, bool) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), true
	}
	if dir == "" {
		return "", false
	}
	if path != "" && os.IsPathSeparator(path[0]) {
		// On Windows, such a path is on the current disk.
		return filepath.Join(filepath.VolumeName(dir), path), true
	}
	return filepath.Join(dir, path), true
}
