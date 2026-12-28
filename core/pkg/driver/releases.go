// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// ReleasesPath is the path under which a Core serves Driver releases. A Driver of
// another minor downloads from it, so the path and the file names under it stay.
const ReleasesPath = "/driver/update/"

// ReleasesDirname is the folder in the data directory of a Core that keeps them.
const ReleasesDirname = "drivers"

const (
	// partialPrefix starts the name of a folder that holds an unchecked download.
	partialPrefix = ".download-"
	// partialAge is far above the time that an Add or a download takes.
	partialAge = 24 * time.Hour
	// keptVersions is how many older versions stay, as many as an undo can reach.
	keptVersions = 3
)

// ReleasesConfig is the configuration for opening Releases.
type ReleasesConfig struct {
	alamos.Instrumentation
	// Version is the Driver release that belongs to this Core. Without one, as in a
	// source build, the Core downloads nothing.
	//
	// [OPTIONAL] - Defaults to version.Driver().
	Version string
	// Dirname is the folder that keeps the files.
	//
	// [REQUIRED]
	Dirname string
	// DownloadDisabled stops the Core from downloading the files of Version that
	// Dirname does not hold.
	//
	// [OPTIONAL] - Defaults to false.
	DownloadDisabled *bool
	// Source is where the files come from, with the keys that check them.
	//
	// [OPTIONAL] - Defaults to release.DefaultConfig.
	Source release.Config
}

var _ config.Config[ReleasesConfig] = ReleasesConfig{}

// Override implements config.Config.
func (c ReleasesConfig) Override(other ReleasesConfig) ReleasesConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Version = override.String(c.Version, other.Version)
	c.Dirname = override.String(c.Dirname, other.Dirname)
	c.DownloadDisabled = override.Nil(c.DownloadDisabled, other.DownloadDisabled)
	if other.Source.URL != "" {
		c.Source = other.Source
	}
	return c
}

// Validate implements config.Config.
func (c ReleasesConfig) Validate() error {
	v := validate.New()
	v.NotEmptyString("dirname", c.Dirname)
	v.NotNil("download_disabled", c.DownloadDisabled)
	v.Exec(c.Source.Validate)
	return v.Error()
}

// Releases serves the files of Driver releases to the Drivers of a Core.
type Releases struct {
	cfg ReleasesConfig
	// ctx ends the downloads when the Releases close.
	ctx    context.Context
	cancel context.CancelFunc
	// downloads lets the requests that wait for one file share one download.
	downloads singleflight.Group
}

var _ http.Handler = (*Releases)(nil)

// OpenReleases opens the Releases in the folder of the config, and removes the versions
// that are too old to keep. It downloads nothing before a Driver asks. The caller must
// close the Releases to end a download.
func OpenReleases(cfgs ...ReleasesConfig) (*Releases, error) {
	cfg, err := config.New(ReleasesConfig{
		Version:          version.Driver(),
		DownloadDisabled: new(false),
		Source:           release.DefaultConfig,
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	r := &Releases{cfg: cfg}
	if err = r.clean(); err != nil {
		cfg.L.Warn("failed to remove old Driver releases", zap.Error(err))
	}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	return r, nil
}

// Close ends a download that is in progress.
func (r *Releases) Close() error {
	r.cancel()
	return nil
}

// ServeHTTP implements http.Handler. It serves each release file in the folder at
// ReleasesPath plus the name of the file, such as synnax-driver-v0.63.0-linux, and its
// signatures at the same name plus release.Ed25519Ext and release.MLDSAExt. The first
// request for a file of the Core's own version downloads the file. It answers 404 for
// any other file that the folder does not hold.
func (r *Releases) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	name := strings.TrimPrefix(req.URL.Path, ReleasesPath)
	f, err := r.open(name)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, release.ErrNotFound) {
		http.NotFound(w, req)
		return
	}
	if err != nil {
		r.cfg.L.Warn("failed to serve a Driver release",
			zap.String("file", name), zap.Error(err))
		// The route needs no login, so the answer does not show the error.
		http.Error(w, "The Core could not get this file. Read its log for the cause.",
			http.StatusBadGateway)
		return
	}
	defer func() {
		if err := f.Close(); err != nil {
			r.cfg.L.Warn("failed to close a Driver release", zap.Error(err))
		}
	}()
	info, err := f.Stat()
	if err != nil {
		r.cfg.L.Warn("failed to read a Driver release", zap.Error(err))
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, req, "", info.ModTime(), f)
}

// open opens the file called name, and downloads its set first when it belongs to the
// version of the Core and the folder does not hold it.
func (r *Releases) open(name string) (*os.File, error) {
	file, err := release.ParseName(
		strings.TrimSuffix(
			strings.TrimSuffix(name, release.Ed25519Ext),
			release.MLDSAExt,
		),
	)
	if err != nil || file.Product != release.Driver {
		return nil, os.ErrNotExist
	}
	path := filepath.Join(setDir(file), name)
	f, err := os.OpenInRoot(r.cfg.Dirname, path)
	if !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	if file.Version != r.cfg.Version || version.IsDev(file.Version) ||
		*r.cfg.DownloadDisabled {
		return nil, os.ErrNotExist
	}
	// The requests share a failure too, so a Core with no internet answers all of them
	// after one attempt.
	if _, err, _ = r.downloads.Do(file.Name(), func() (any, error) {
		return nil, r.download(file)
	}); err != nil {
		return nil, err
	}
	return os.OpenInRoot(r.cfg.Dirname, path)
}

// download downloads the set of file, unless the folder already holds it.
func (r *Releases) download(file release.File) error {
	_, err := os.Stat(filepath.Join(r.cfg.Dirname, setDir(file)))
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r.cfg.L.Info("downloading a Driver release", zap.String("file", file.Name()))
	return place(r.cfg.Dirname, file, func(dst string) error {
		return release.DownloadSigned(r.ctx, r.cfg.Source, file, dst)
	})
}

// ReleaseFiles is the content of a Driver release file and of its two signature files.
type ReleaseFiles struct {
	// Binary is the release file.
	Binary io.Reader
	// Ed25519 is the Ed25519 signature file.
	Ed25519 io.Reader
	// MLDSA is the ML-DSA signature file.
	MLDSA io.Reader
}

// AddRelease copies src, the files of file, to dirname, and checks the copy. The first
// files in dirname stay when it already holds the ones of file. It returns an error
// that wraps release.ErrSignature when a signature does not match.
func AddRelease(
	cfg release.Config,
	dirname string,
	file release.File,
	src ReleaseFiles,
) error {
	return place(dirname, file, func(dst string) error {
		dir, err := os.OpenRoot(filepath.Dir(dst))
		if err != nil {
			return err
		}
		name := filepath.Base(dst)
		if err = errors.Join(
			copySynced(dir, name, src.Binary),
			copySynced(dir, name+release.Ed25519Ext, src.Ed25519),
			copySynced(dir, name+release.MLDSAExt, src.MLDSA),
			dir.Close(),
		); err != nil {
			return err
		}
		// The check reads the copy, so nobody can change the files after it.
		_, err = release.Check(cfg, dst)
		return err
	})
}

// copySynced copies src to a new file called name in dir, and waits for the disk.
func copySynced(dir *os.Root, name string, src io.Reader) error {
	out, err := dir.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, fs.UserRW)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, src); err == nil {
		err = out.Sync()
	}
	return errors.Combine(err, out.Close())
}

// setDir returns the folder of the binary of file and its signatures.
func setDir(f release.File) string { return filepath.Join(f.Version, f.Name()) }

// place calls fill with the path of the binary in a new temporary folder of dirname,
// then renames that folder to the set of file. The rename puts all three files in place
// at once, and fails when the set is there. Then the first set stays: both passed the
// same check, so they hold the same release.
func place(dirname string, file release.File, fill func(dst string) error) (err error) {
	set := filepath.Join(dirname, setDir(file))
	if err = os.MkdirAll(dirname, fs.UserRWX); err != nil {
		return err
	}
	partial, err := os.MkdirTemp(dirname, partialPrefix)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, os.RemoveAll(partial)) }()
	if err = fill(filepath.Join(partial, file.Name())); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(set), fs.UserRWX); err != nil {
		return err
	}
	if err = os.Rename(partial, set); err == nil {
		return nil
	}
	if _, statErr := os.Stat(set); statErr == nil {
		return nil
	}
	return err
}

// clean removes from the folder all but keptVersions of the versions that are older
// than the one of the Core, and each temporary folder older than partialAge.
func (r *Releases) clean() error {
	entries, err := os.ReadDir(r.cfg.Dirname)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var older []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, partialPrefix) {
			if err = r.cleanPartial(entry); err != nil {
				return err
			}
		} else if version.Valid(name) &&
			version.Compare(name, r.cfg.Version) < 0 {
			older = append(older, name)
		}
	}
	slices.SortFunc(older, version.Compare)
	for _, name := range older[:max(len(older)-keptVersions, 0)] {
		if err = os.RemoveAll(filepath.Join(r.cfg.Dirname, name)); err != nil {
			return err
		}
	}
	return nil
}

// cleanPartial removes a temporary folder older than partialAge. A younger one can
// belong to an AddRelease or a download that goes on.
func (r *Releases) cleanPartial(entry os.DirEntry) error {
	info, err := entry.Info()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || time.Since(info.ModTime()) <= partialAge {
		return err
	}
	return os.RemoveAll(filepath.Join(r.cfg.Dirname, entry.Name()))
}
