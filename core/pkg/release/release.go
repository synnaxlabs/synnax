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
	"crypto/sha512"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Config sets where Download gets release files and the keys that check them.
type Config struct {
	// URL is the base URL of the release files: <URL>/<product>/v<version>/<name> holds
	// a File, the same URL plus .ed25519 holds its Ed25519 signature, and the same URL
	// plus .mldsa holds its ML-DSA signature.
	URL string
	// Ed25519Keys are the base64 raw Ed25519 public keys that check each Ed25519
	// signature, keyed by key ID. A signature passes when one statement in it is signed
	// by the key of its key ID.
	Ed25519Keys map[string]string
	// MLDSAKeys are the base64 ML-DSA-87 public keys that check each ML-DSA signature,
	// keyed by key ID. A signature passes when one statement in it is signed by the key
	// of its key ID.
	MLDSAKeys map[string]string
	// StallTimeout is how long Download waits for data before it fails.
	StallTimeout time.Duration
}

// mlDSAKey is the public key of the ML-DSA-87 release signing key, with key ID 1.
const mlDSAKey = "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" +
	"+4ptRWPDwfvabp71"

// ed25519Key is the public key of the Ed25519 release signing key, with key ID 1.
const ed25519Key = "wgkDiRGa4D0nkhcFBL81lK7EPCUzXLSZBrn7dwtSbpU="

// DefaultConfig gets the files of the Synnax releases on GitHub.
var DefaultConfig = Config{
	URL:          "https://github.com/synnaxlabs/synnax/releases/download",
	Ed25519Keys:  map[string]string{"1": ed25519Key},
	MLDSAKeys:    map[string]string{"1": mlDSAKey},
	StallTimeout: time.Minute,
}

// Validate returns an error when c has no URL, no Ed25519 or ML-DSA public keys, a
// public key that does not parse, or a stall timeout that is not positive.
func (c Config) Validate() error {
	v := validate.New()
	v.NotEmptyString("url", c.URL)
	validateKeys(v, "ed25519_keys", c.Ed25519Keys, parseEd25519Key, Ed25519)
	validateKeys(v, "mldsa_keys", c.MLDSAKeys, parseMLDSAKey, MLDSA87)
	v.Positive("stall_timeout", c.StallTimeout)
	return v.Error()
}

func validateKeys(
	v *validate.Validator,
	field string,
	keys map[string]string,
	parse func(string) (verifier, error),
	alg string,
) {
	v.Ternary(field, len(keys) == 0, "must not be empty")
	for _, kid := range slices.Sorted(maps.Keys(keys)) {
		_, err := parse(keys[kid])
		v.Ternary(
			field+"."+kid,
			err != nil,
			"must be a base64 "+alg+" public key",
		)
	}
}

// parseKeys parses the public keys of alg in keys, keyed by key ID.
func parseKeys(
	alg string,
	keys map[string]string,
	parse func(string) (verifier, error),
) (keyring, error) {
	ring := keyring{alg: alg, keys: make(map[string]verifier, len(keys))}
	for kid, text := range keys {
		var err error
		if ring.keys[kid], err = parse(text); err != nil {
			return keyring{}, err
		}
	}
	return ring, nil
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
	// Ed25519Ext is what the name of a file gains in the name of its Ed25519 signature.
	Ed25519Ext = ".ed25519"
	// MLDSAExt is what the name of a file gains in the name of its ML-DSA signature.
	MLDSAExt = ".mldsa"
)

// ErrName is returned when a name is not the name of a release file.
var ErrName = errors.Wrap(validate.ErrValidation, "not the name of a release file")

// platforms are the platforms that release files run on.
var platforms = []Platform{Linux, MacOS, Windows, NILinuxRT}

// ParseName returns the File whose Name is name. It returns an error that wraps ErrName
// when no File has that name.
func ParseName(name string) (File, error) {
	for _, product := range []Product{Driver, Core} {
		for _, platform := range platforms {
			// The name of a File with an empty version gives what is around it.
			before, after, _ := strings.Cut(
				File{Product: product, Platform: platform}.Name(), "-v-",
			)
			v, ok := strings.CutPrefix(name, before+"-v")
			if !ok {
				continue
			}
			if v, ok = strings.CutSuffix(v, "-"+after); ok && version.Valid(v) {
				return File{Product: product, Version: v, Platform: platform}, nil
			}
		}
	}
	return File{}, errors.Wrapf(ErrName, "%s", name)
}

// Check checks the release file at path against the two signature files beside it, whose
// names are path plus Ed25519Ext and MLDSAExt, and returns the File that its name gives.
// It returns an error that wraps ErrName for another name, and ErrSignature when a
// signature file is missing or does not match.
func Check(cfg Config, path string) (file File, err error) {
	if file, err = ParseName(filepath.Base(path)); err != nil {
		return File{}, err
	}
	var signed signatures
	if signed.ed25519, err = readStatements(path + Ed25519Ext); err != nil {
		return File{}, err
	}
	if signed.mldsa, err = readStatements(path + MLDSAExt); err != nil {
		return File{}, err
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return File{}, err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	hash := sha512.New()
	if _, err = io.Copy(hash, f); err != nil {
		return File{}, err
	}
	want := Statement{File: file.Name(), Version: file.Version}
	copy(want.SHA512[:], hash.Sum(nil))
	if err = verify(cfg, signed, want); err != nil {
		return File{}, err
	}
	return file, nil
}

// maxStatementsSize is far above the size of an ML-DSA statement, about 6.5 kB, and of
// an Ed25519 statement, about 300 bytes.
const maxStatementsSize = 32 << 10

// Download downloads file to dst, with mode 0600, and checks it against both of its
// signatures. The Ed25519 and the ML-DSA signature files each hold statements, one per
// line, and one statement in each must be signed by the key of cfg.Ed25519Keys or
// cfg.MLDSAKeys that its key ID names, with the name, version, and SHA-512 hash of the
// file. A file of a release that has no Ed25519 or no ML-DSA signature fails with
// ErrSignature. Download returns the error of cfg.Validate first. On any error,
// Download removes dst.
func Download(ctx context.Context, cfg Config, file File, dst string) error {
	_, err := download(ctx, cfg, file, dst)
	return err
}

// DownloadSigned downloads file to dst as Download does, and writes its signatures to dst
// plus Ed25519Ext and dst plus MLDSAExt, where Check finds them. On any error, it
// removes the three.
func DownloadSigned(
	ctx context.Context,
	cfg Config,
	file File,
	dst string,
) (err error) {
	signed, err := download(ctx, cfg, file, dst)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			for _, ext := range []string{"", Ed25519Ext, MLDSAExt} {
				err = errors.Combine(err, os.RemoveAll(dst+ext))
			}
		}
	}()
	if err = writeStatements(dst+Ed25519Ext, signed.ed25519); err != nil {
		return err
	}
	return writeStatements(dst+MLDSAExt, signed.mldsa)
}

// download does the work of Download, and returns the signatures that it checked.
func download(
	ctx context.Context,
	cfg Config,
	file File,
	dst string,
) (signed signatures, err error) {
	if err = cfg.Validate(); err != nil {
		return signatures{}, err
	}
	name := file.Name()
	url := fmt.Sprintf("%s/%s/v%s/%s", cfg.URL, file.Product, file.Version, name)
	// The file comes first, so a version or platform with no release fails with
	// ErrNotFound and not with ErrSignature.
	hash := sha512.New()
	body, err := fetch(ctx, url, cfg.StallTimeout)
	if err != nil {
		return signatures{}, err
	}
	defer func() { err = errors.Combine(err, body.Close()) }()
	signed, err = fetchSignatures(ctx, url, cfg.StallTimeout)
	if err != nil {
		return signatures{}, err
	}
	f, err := os.OpenFile(
		filepath.Clean(dst),
		os.O_CREATE|os.O_WRONLY|os.O_TRUNC,
		0o600,
	)
	if err != nil {
		return signatures{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, os.Remove(dst))
		}
	}()
	if _, err = io.Copy(f, io.TeeReader(body, hash)); err == nil {
		// A rename can outlive a power loss that drops the content.
		err = f.Sync()
	}
	if err = errors.Combine(err, f.Close()); err != nil {
		return signatures{}, err
	}
	want := Statement{File: name, Version: file.Version}
	copy(want.SHA512[:], hash.Sum(nil))
	if err = verify(cfg, signed, want); err != nil {
		return signatures{}, errors.Wrapf(err, "%s", url)
	}
	return signed, nil
}

// signatures holds the statements of each signature of a file.
type signatures struct{ ed25519, mldsa []byte }

// verify checks that one statement of each signature is want, signed by a key of cfg.
func verify(cfg Config, signed signatures, want Statement) error {
	ed25519Keys, err := parseKeys(Ed25519, cfg.Ed25519Keys, parseEd25519Key)
	if err != nil {
		return err
	}
	mldsaKeys, err := parseKeys(MLDSA87, cfg.MLDSAKeys, parseMLDSAKey)
	if err != nil {
		return err
	}
	if err = verifyStatement(ed25519Keys, signed.ed25519, want); err != nil {
		return err
	}
	return verifyStatement(mldsaKeys, signed.mldsa, want)
}

// readStatements returns the content of the signature file at path. It fails with
// ErrSignature when there is no such file or it is larger than maxStatementsSize.
func readStatements(path string) (b []byte, err error) {
	f, err := os.Open(filepath.Clean(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.Wrapf(
			ErrSignature,
			"%s is missing. Download it from the releases page to the same folder",
			path,
		)
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	if b, err = io.ReadAll(io.LimitReader(f, maxStatementsSize+1)); err != nil {
		return nil, err
	}
	if len(b) > maxStatementsSize {
		return nil, errors.Wrapf(
			ErrSignature, "%s is larger than %d bytes", path, maxStatementsSize,
		)
	}
	return b, nil
}

// writeStatements writes b to a new signature file at path, and waits for the disk.
func writeStatements(path string, b []byte) error {
	f, err := os.OpenFile(
		filepath.Clean(path), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600,
	)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	return errors.Combine(err, f.Close())
}

// fetchSignatures returns the statements of both signatures of the file at url. It
// fails as fetchStatements does.
func fetchSignatures(
	ctx context.Context,
	url string,
	stall time.Duration,
) (signatures, error) {
	ed25519, err := fetchStatements(ctx, url, Ed25519Ext, "Ed25519", stall)
	if err != nil {
		return signatures{}, err
	}
	mldsa, err := fetchStatements(ctx, url, MLDSAExt, "ML-DSA", stall)
	if err != nil {
		return signatures{}, err
	}
	return signatures{ed25519: ed25519, mldsa: mldsa}, nil
}

// fetchStatements returns the body of the signature file at url plus ext, which holds
// the statements of the signature that kind names. It fails with ErrSignature when the
// release has no such file or the body is larger than maxStatementsSize.
func fetchStatements(
	ctx context.Context,
	url, ext, kind string,
	stall time.Duration,
) ([]byte, error) {
	b, err := fetchSignature(ctx, url+ext, maxStatementsSize, stall)
	if errors.Is(err, ErrNotFound) {
		return nil, errors.Wrapf(
			ErrSignature,
			"%s has no %s signature; install it by hand with --file",
			url,
			kind,
		)
	}
	return b, err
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

// fetch returns the body of url. The request fails when no response arrives for stall,
// or when no data arrives for stall after a read of the body starts.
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
	// The caller may wait before its first read, so the wait for data starts there.
	r.timer.Stop()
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
	cancel  context.CancelCauseFunc
	timer   *time.Timer
	stall   time.Duration
	reading bool
}

func (r *stallReader) Read(p []byte) (int, error) {
	if !r.reading {
		r.reading = true
		r.timer.Reset(r.stall)
	}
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
