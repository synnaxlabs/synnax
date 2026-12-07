// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package release makes the ML-DSA-87 release signing key and signs release files with
// it. The seed of the key comes from an environment variable or stdin, never from an
// argument, and the package never writes it except when it makes a new key.
package release

import (
	"bytes"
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

// seedEnv is the environment variable that holds the base64 seed of the signing key.
const seedEnv = "RELEASE_ML_DSA_KEY"

const usage = `Usage:
  sign key
      Writes a new seed to stdout and its public key to stderr.
  sign sign -kid <id> -version <version> [-name <name>] <file>
      Writes the signed statement of <file> to stdout. The seed comes from ` +
	seedEnv + `,
      or from stdin when ` + seedEnv + ` is not set.
`

// maxSeedSize is far above the size of a base64 seed, 44 bytes.
const maxSeedSize = 1024

// Run runs the command that args name, without the program name. getenv reads an
// environment variable.
func Run(
	args []string,
	getenv func(string) string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	if len(args) == 0 {
		return usageError(stderr, "name a command")
	}
	switch args[0] {
	case "key":
		return newKey(stdout, stderr)
	case "sign":
		return sign(args[1:], getenv, stdin, stdout, stderr)
	default:
		return usageError(stderr, fmt.Sprintf("unknown command %q", args[0]))
	}
}

func usageError(stderr io.Writer, msg string) error {
	if _, err := io.WriteString(stderr, usage); err != nil {
		return err
	}
	return errors.Wrap(validate.ErrValidation, msg)
}

func newKey(stdout, stderr io.Writer) error {
	priv, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(
		stdout,
		base64.StdEncoding.EncodeToString(priv.Bytes()),
	); err != nil {
		return err
	}
	_, err = fmt.Fprintf(
		stderr,
		"public key: %s\n",
		base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
	)
	return err
}

func sign(
	args []string,
	getenv func(string) string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	flags := flag.NewFlagSet("sign", flag.ContinueOnError)
	flags.SetOutput(stderr)
	kid := flags.String("kid", "", "ID of the signing key")
	version := flags.String("version", "", "release version, without a v prefix")
	name := flags.String("name", "", "name of the file in its release")
	if err := flags.Parse(args); err != nil {
		return errors.Wrap(validate.ErrValidation, err.Error())
	}
	if flags.NArg() != 1 || *kid == "" || *version == "" {
		return usageError(stderr, "sign needs -kid, -version, and one file")
	}
	if strings.HasPrefix(*version, "v") {
		return usageError(stderr, "-version must not start with v")
	}
	path := flags.Arg(0)
	if *name == "" {
		*name = filepath.Base(path)
	}
	priv, err := readKey(getenv, stdin)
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

// readKey reads the base64 seed from seedEnv, or from stdin when seedEnv is empty. An
// error never holds the seed.
func readKey(getenv func(string) string, stdin io.Reader) (*mldsa.PrivateKey, error) {
	text := []byte(getenv(seedEnv))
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
			seedEnv,
		)
	}
	seed := make([]byte, base64.StdEncoding.DecodedLen(len(text)))
	n, err := base64.StdEncoding.Decode(seed, text)
	if err != nil || n != mldsa.PrivateKeySize {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"the seed must be %d bytes in base64",
			mldsa.PrivateKeySize,
		)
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
