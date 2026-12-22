// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package release signs release files with the ML-DSA-87 or the Ed25519 release signing
// key, and checks them against both signatures. The seed of the key comes from an
// environment variable or stdin, never from an argument, and the package never writes
// it.
package release

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/sha512"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// seedEnvs are the environment variables that hold the base64 seed of the signing key
// of each algorithm.
var seedEnvs = map[string]string{
	release.MLDSA87: "RELEASE_ML_DSA_KEY",
	release.Ed25519: "RELEASE_ED25519_KEY",
}

const usage = `Usage:
  sign [-alg ML-DSA-87|Ed25519] -kid <id> -version <version> [-name <name>] <file>
      Writes the signed statement of <file> to stdout. The seed comes from
      RELEASE_ML_DSA_KEY or RELEASE_ED25519_KEY, by algorithm, or from stdin when that
      variable is not set.
`

// maxSeedSize is far above the size of a base64 seed, 44 bytes.
const maxSeedSize = 1024

func usageError(stderr io.Writer, msg string) error {
	if _, err := io.WriteString(stderr, usage); err != nil {
		return err
	}
	return errors.Wrap(validate.ErrValidation, msg)
}

// Run signs the file that args name, without the program name.
func Run(
	args []string,
	getenv func(string) string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	flags := flag.NewFlagSet("sign", flag.ContinueOnError)
	flags.SetOutput(stderr)
	alg := flags.String("alg", release.MLDSA87, "algorithm: ML-DSA-87 or Ed25519")
	kid := flags.String("kid", "", "ID of the signing key")
	version := flags.String("version", "", "release version, without a v prefix")
	name := flags.String("name", "", "name of the file in its release")
	if err := flags.Parse(args); err != nil {
		return errors.Wrap(validate.ErrValidation, err.Error())
	}
	if flags.NArg() != 1 || *kid == "" || *version == "" {
		return usageError(stderr, "name -kid, -version, and one file")
	}
	if strings.HasPrefix(*version, "v") {
		return usageError(stderr, "-version must not start with v")
	}
	seedEnv, ok := seedEnvs[*alg]
	if !ok {
		return usageError(stderr, "-alg must be ML-DSA-87 or Ed25519")
	}
	path := flags.Arg(0)
	if *name == "" {
		*name = filepath.Base(path)
	}
	priv, err := readKey(*alg, getenv(seedEnv), seedEnv, stdin)
	if err != nil {
		return err
	}
	s := release.Statement{File: *name, Version: *version}
	if s.SHA512, err = hashFile(path); err != nil {
		return err
	}
	text, err := release.Sign(priv, *kid, s)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, text)
	return err
}

// Verify checks each file that args name, without the program name, against its
// signature files, the path of the file plus .ed25519 and plus .mldsa. The keys of cfg
// must have signed them for the version in args.
func Verify(args []string, cfg release.Config, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	flags.SetOutput(stderr)
	version := flags.String("version", "", "release version, without a v prefix")
	if err := flags.Parse(args); err != nil {
		return errors.Wrap(validate.ErrValidation, err.Error())
	}
	if flags.NArg() == 0 || *version == "" {
		return errors.Wrap(
			validate.ErrValidation,
			"usage: verify -version <version> <file>...",
		)
	}
	for _, path := range flags.Args() {
		if err := verifyFile(cfg, path, *version); err != nil {
			return errors.Wrapf(err, "%s", path)
		}
		if _, err := fmt.Fprintln(stdout, "verified", path); err != nil {
			return err
		}
	}
	return nil
}

func verifyFile(cfg release.Config, path, version string) error {
	s := release.Statement{File: filepath.Base(path), Version: version}
	var err error
	if s.SHA512, err = hashFile(path); err != nil {
		return err
	}
	ed25519Text, err := os.ReadFile(filepath.Clean(path + ".ed25519"))
	if err != nil {
		return err
	}
	mldsaText, err := os.ReadFile(filepath.Clean(path + ".mldsa"))
	if err != nil {
		return err
	}
	return release.Verify(cfg, s, ed25519Text, mldsaText)
}

// readKey reads the base64 seed of a key of alg from env, the value of the variable
// envName, or from stdin when env is empty. An error never holds the seed.
func readKey(
	alg, env, envName string,
	stdin io.Reader,
) (crypto.Signer, error) {
	text := []byte(env)
	if len(text) == 0 {
		var err error
		if text, err = io.ReadAll(io.LimitReader(stdin, maxSeedSize)); err != nil {
			return nil, err
		}
	}
	text = bytes.TrimSpace(text)
	if len(text) == 0 {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"set %s or write the seed to stdin",
			envName,
		)
	}
	size := mldsa.PrivateKeySize
	if alg == release.Ed25519 {
		size = ed25519.SeedSize
	}
	seed := make([]byte, base64.StdEncoding.DecodedLen(len(text)))
	n, err := base64.StdEncoding.Decode(seed, text)
	if err != nil || n != size {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"the seed must be %d bytes in base64",
			size,
		)
	}
	if alg == release.Ed25519 {
		return ed25519.NewKeyFromSeed(seed[:n]), nil
	}
	return mldsa.NewPrivateKey(mldsa.MLDSA87(), seed[:n])
}

func hashFile(path string) (sum [sha512.Size]byte, err error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return sum, err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	hash := sha512.New()
	if _, err = io.Copy(hash, f); err != nil {
		return sum, err
	}
	copy(sum[:], hash.Sum(nil))
	return sum, nil
}
