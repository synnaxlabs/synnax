// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package release downloads the files of a Synnax release and checks their signatures.
package release

import (
	"context"
	"crypto/mldsa"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/crypto/blake2b"
)

// Config sets where Download gets release files and the keys that check them.
type Config struct {
	// URL is the base URL of the release files: <URL>/<product>/v<version>/<name> holds
	// a File, the same URL plus .sig holds its minisign signature, and the same URL
	// plus .mldsa holds its ML-DSA signature.
	URL string
	// PublicKeys are the minisign public keys that check each signature. A signature
	// passes when any one of them checks it.
	PublicKeys []string
	// MLDSAKeys are the base64 ML-DSA-87 public keys that check each ML-DSA signature,
	// keyed by key ID. A signature passes when one statement in it is signed by the
	// key of its key ID.
	MLDSAKeys map[string]string
	// StallTimeout is how long Download waits for data before it fails.
	StallTimeout time.Duration
}

// placeholderMLDSAKey stands in for the public key of the ML-DSA release signing key
// until that key exists. Its seed was thrown away, so no file passes its check.
const placeholderMLDSAKey = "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" +
	"w5JYFw0die4uPvbT"

// DefaultConfig gets the files of the Synnax releases on GitHub. Its minisign keys are
// the updater signing keys, 7B5E66A4F279E515 and C845FA55E317C720.
var DefaultConfig = Config{
	URL: "https://github.com/synnaxlabs/synnax/releases/download",
	PublicKeys: []string{
		"RWQV5XnypGZee6srtdT2W0j01RTgCv5QJtt1kpgMiwLJFuyO4f4ptFyf",
		"RWQgxxfjVfpFyJKxsLvQ4hcTpvkSs4DJq0kIvcvdk49PTCCkovyHWZr1",
	},
	MLDSAKeys:    map[string]string{"1": placeholderMLDSAKey},
	StallTimeout: time.Minute,
}

// Validate returns an error when c has no URL, no minisign or ML-DSA public keys, a
// public key that does not parse, or a stall timeout that is not positive.
func (c Config) Validate() error {
	v := validate.New("release.Config")
	v.NotEmptyString("url", c.URL)
	v.NotEmptySlice("public_keys", c.PublicKeys)
	for i, text := range c.PublicKeys {
		_, err := parsePublicKey(text)
		v.Ternary(
			fmt.Sprintf("public_keys.%d", i),
			err != nil,
			"must be a minisign public key",
		)
	}
	v.Ternary("mldsa_keys", len(c.MLDSAKeys) == 0, "must not be empty")
	for _, kid := range slices.Sorted(maps.Keys(c.MLDSAKeys)) {
		_, err := parseMLDSAKey(c.MLDSAKeys[kid])
		v.Ternary(
			"mldsa_keys."+kid,
			err != nil,
			"must be a base64 ML-DSA-87 public key",
		)
	}
	v.Positive("stall_timeout", c.StallTimeout)
	return v.Error()
}

// Product is a Synnax product that has release files.
type Product string

const (
	// Core is the Synnax Core.
	Core Product = "core"
	// Driver is the Synnax Driver.
	Driver Product = "driver"
)

// Platform is an operating system that release files run on.
type Platform string

const (
	// Linux is Linux on x86-64.
	Linux Platform = "linux"
	// MacOS is macOS.
	MacOS Platform = "macos"
	// Windows is Windows on x86-64.
	Windows Platform = "windows"
	// NILinuxRT is NI Linux Real-Time.
	NILinuxRT Platform = "nilinuxrt"
)

// File is the binary of a product release for one platform.
type File struct {
	// Product is the product that the file belongs to.
	Product Product
	// Version is the release version without a "v" prefix, such as 0.61.0.
	Version string
	// Platform is the operating system that the file runs on.
	Platform Platform
}

// Name returns the name of the file in its release, such as synnax-v0.61.0-linux or
// synnax-driver-v0.61.0-windows.exe.
func (f File) Name() string {
	prefix := "synnax"
	if f.Product == Driver {
		prefix = "synnax-driver"
	}
	name := fmt.Sprintf("%s-v%s-%s", prefix, f.Version, f.Platform)
	if f.Platform == Windows {
		name += ".exe"
	}
	return name
}

var (
	// ErrNotFound is returned when a release has no file of the given name.
	ErrNotFound = errors.Wrap(query.ErrNotFound, "release file not found")
	// ErrSignature is returned when a file does not match its signature.
	ErrSignature = errors.New("release file does not match its signature")
)

const (
	// maxSignatureSize is far above the size of a signature file, about 500 bytes.
	maxSignatureSize = 4096
	// maxMLDSASize is far above the size of an ML-DSA statement, about 6.5 kB.
	maxMLDSASize = 32 << 10
)

// Download downloads file to dst, with mode 0600, and checks it against both of its
// signatures. The minisign signature file holds the base64 text of a minisign
// signature, as the Tauri signer writes it, and its trusted comment must name the file.
// A key of cfg.PublicKeys must check it. The ML-DSA signature file holds statements,
// one per line, and one of them must be signed by the key of cfg.MLDSAKeys that its
// key ID names, with the name, version, and SHA-512 hash of the file. A file of a
// release that has no ML-DSA signature fails with ErrSignature. Download returns the
// error of cfg.Validate first. On any error, Download removes dst.
func Download(ctx context.Context, cfg Config, file File, dst string) (err error) {
	if err = cfg.Validate(); err != nil {
		return err
	}
	keys := make([]publicKey, len(cfg.PublicKeys))
	for i, text := range cfg.PublicKeys {
		if keys[i], err = parsePublicKey(text); err != nil {
			return err
		}
	}
	mldsaKeys := make(map[string]*mldsa.PublicKey, len(cfg.MLDSAKeys))
	for kid, text := range cfg.MLDSAKeys {
		if mldsaKeys[kid], err = parseMLDSAKey(text); err != nil {
			return err
		}
	}
	name := file.Name()
	url := fmt.Sprintf("%s/%s/v%s/%s", cfg.URL, file.Product, file.Version, name)
	encoded, err := fetchSignature(ctx, url+".sig", maxSignatureSize, cfg.StallTimeout)
	if err != nil {
		return err
	}
	sig, err := decodeSignature(encoded)
	if err != nil || !sig.names(name) {
		return errors.Wrapf(ErrSignature, "%s", url)
	}
	statements, err := fetchSignature(
		ctx,
		url+".mldsa",
		maxMLDSASize,
		cfg.StallTimeout,
	)
	if errors.Is(err, ErrNotFound) {
		return errors.Wrapf(
			ErrSignature,
			"%s has no ML-DSA signature, so the release predates ML-DSA signatures",
			url,
		)
	}
	if err != nil {
		return err
	}
	hash, err := blake2b.New512(nil)
	if err != nil {
		return err
	}
	sha := sha512.New()
	body, err := fetch(ctx, url, cfg.StallTimeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, body.Close()) }()
	f, err := os.OpenFile(
		filepath.Clean(dst),
		os.O_CREATE|os.O_WRONLY|os.O_TRUNC,
		0o600,
	)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, os.Remove(dst))
		}
	}()
	_, err = io.Copy(f, io.TeeReader(body, io.MultiWriter(hash, sha)))
	if err = errors.Combine(err, f.Close()); err != nil {
		return err
	}
	sum := hash.Sum(nil)
	if !slices.ContainsFunc(keys, func(key publicKey) bool {
		return sig.verify(key, sum)
	}) {
		return errors.Wrapf(ErrSignature, "%s", url)
	}
	want := Statement{File: name, Version: file.Version}
	copy(want.SHA512[:], sha.Sum(nil))
	if err = verifyStatement(mldsaKeys, statements, want); err != nil {
		return errors.Wrapf(err, "%s", url)
	}
	return nil
}

// fetchSignature returns the body of the signature file at url. It fails with
// ErrSignature when the body is larger than limit.
func fetchSignature(
	ctx context.Context,
	url string,
	limit int64,
	stall time.Duration,
) ([]byte, error) {
	body, err := fetch(ctx, url, stall)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err = errors.Combine(err, body.Close()); err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.Wrapf(ErrSignature, "%s is larger than %d bytes", url, limit)
	}
	return b, nil
}

// parseMLDSAKey parses the base64 text of an ML-DSA-87 public key.
func parseMLDSAKey(text string) (*mldsa.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, err
	}
	return mldsa.NewPublicKey(mldsa.MLDSA87(), b)
}

// fetch returns the body of url. The request fails when no data arrives for stall.
func fetch(
	ctx context.Context,
	url string,
	stall time.Duration,
) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(stall, func() {
		cancel(errors.Newf("failed to download %s: no data for %s", url, stall))
	})
	r := &stallReader{cancel: cancel, timer: timer, stall: stall}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.Combine(err, r.Close())
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.Combine(err, r.Close())
	}
	if r.ReadCloser, err = body(res, url); err != nil {
		return nil, errors.Combine(err, r.Close())
	}
	return r, nil
}

// body returns the body of res when its status is OK. Otherwise, it closes the body.
func body(res *http.Response, url string) (io.ReadCloser, error) {
	var err error
	switch res.StatusCode {
	case http.StatusOK:
		return res.Body, nil
	case http.StatusNotFound:
		err = errors.Wrapf(ErrNotFound, "%s", url)
	default:
		err = errors.Newf("failed to download %s: %s", url, res.Status)
	}
	return nil, errors.Combine(err, res.Body.Close())
}

// stallReader reads a response body and cancels its request when no data arrives for
// stall.
type stallReader struct {
	io.ReadCloser
	cancel context.CancelCauseFunc
	timer  *time.Timer
	stall  time.Duration
}

func (r *stallReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.timer.Reset(r.stall)
	}
	return n, err
}

func (r *stallReader) Close() (err error) {
	r.timer.Stop()
	r.cancel(nil)
	if r.ReadCloser != nil {
		err = r.ReadCloser.Close()
	}
	return err
}
