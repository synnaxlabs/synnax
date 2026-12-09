// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package console

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"path"

	"github.com/gofiber/fiber/v3"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

const updatePath = "/console/update/"

// manifestName is the filename of the Tauri updater manifest of a Console release.
const manifestName = "latest.json"

// manifest is a Tauri updater manifest in the static format.
type manifest struct {
	Version   string              `json:"version"`
	Notes     string              `json:"notes,omitempty"`
	PubDate   string              `json:"pub_date,omitempty"`
	Platforms map[string]platform `json:"platforms"`
}

// platform is the update for one updater target, such as windows-x86_64-msi.
type platform struct {
	Signature string `json:"signature"`
	// MLDSASignature is absent in the manifests of releases that predate it.
	MLDSASignature string `json:"ml_dsa_signature,omitempty"`
	URL            string `json:"url"`
}

// update is the desktop Console update that the Core embeds. It is empty when the Core
// embeds no file that the manifest names.
type update struct {
	fs fs.FS
	// manifest holds the filename in place of each platform URL.
	manifest manifest
	// files holds the name of each file that manifest names.
	files set.Set[string]
}

// openUpdate reads the manifest in fsys and keeps the platforms whose file fsys holds.
func openUpdate(fsys fs.FS) (update, error) {
	data, err := fs.ReadFile(fsys, manifestName)
	if errors.Is(err, fs.ErrNotExist) {
		return update{}, nil
	}
	if err != nil {
		return update{}, err
	}
	var release manifest
	if err = json.Unmarshal(data, &release); err != nil {
		return update{}, errors.Wrap(err, "failed to parse the Console update manifest")
	}
	u := update{fs: fsys, manifest: release, files: set.New[string]()}
	u.manifest.Platforms = make(map[string]platform, len(release.Platforms))
	for target, p := range release.Platforms {
		fileURL, err := url.Parse(p.URL)
		if err != nil {
			return update{}, errors.Wrapf(err, "failed to parse the URL of %s", target)
		}
		name := path.Base(fileURL.Path)
		if _, err = fs.Stat(fsys, name); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return update{}, err
		}
		p.URL = name
		u.manifest.Platforms[target] = p
		u.files.Add(name)
	}
	return u, nil
}

// sendUpdateManifest sends the release manifest with each platform URL pointing at the
// host that the request names. An X-Forwarded-Proto header sets the scheme, so a Core
// behind a TLS proxy names the scheme of the proxy.
func (c *Console) sendUpdateManifest(w http.ResponseWriter, r *http.Request) {
	if len(c.update.files) == 0 {
		http.NotFound(w, r)
		return
	}
	scheme := c.scheme
	if proto := r.Header.Get("X-Forwarded-Proto"); proto == "http" || proto == "https" {
		scheme = proto
	}
	base := scheme + "://" + r.Host + updatePath
	served := c.update.manifest
	served.Platforms = make(map[string]platform, len(c.update.manifest.Platforms))
	for target, p := range c.update.manifest.Platforms {
		p.URL = base + p.URL
		served.Platforms[target] = p
	}
	body, err := json.Marshal(served)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", noStoreCacheControl)
	w.Header().Set("Content-Type", "application/json")
	if _, err = w.Write(body); err != nil {
		zap.S().Debugw("failed to write the update manifest", "error", err)
	}
}

func (c *Console) streamUpdateFile(ctx fiber.Ctx) error {
	name := ctx.Params("name")
	if !c.update.files.Contains(name) {
		return fiber.ErrNotFound
	}
	if err := ctx.SendFile(
		name,
		fiber.SendFile{FS: c.update.fs, CacheDuration: -1},
	); err != nil {
		return err
	}
	ctx.Set(fiber.HeaderCacheControl, noStoreCacheControl)
	ctx.Set("X-Content-Type-Options", "nosniff")
	return nil
}

func (c *Console) sendUpdateFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !c.update.files.Contains(name) {
		http.NotFound(w, r)
		return
	}
	c.sendFile(w, r, c.update.fs, name, noStoreCacheControl)
}
