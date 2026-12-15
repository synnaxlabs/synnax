// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"slices"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

// The algorithm IDs of minisign. A public key always has keyAlgorithm. A signature has
// prehashAlgorithm when it signs the BLAKE2b-512 hash of the file, the only kind that
// Download accepts.
var (
	keyAlgorithm     = []byte("Ed")
	prehashAlgorithm = []byte("ED")
)

const (
	keyIDSize = 8
	// keySize is the size of a decoded public key: algorithm, key ID, and key.
	keySize = 2 + keyIDSize + ed25519.PublicKeySize
	// signatureSize is the size of a decoded file signature: algorithm, key ID, and
	// signature.
	signatureSize = 2 + keyIDSize + ed25519.SignatureSize
)

// publicKey is a minisign public key.
type publicKey struct {
	id  [keyIDSize]byte
	key ed25519.PublicKey
}

// parsePublicKey parses the base64 text of a minisign public key, with or without its
// untrusted comment line. Like minisign, it reads only the first line of the key.
func parsePublicKey(text string) (publicKey, error) {
	lines := strings.SplitN(text, "\n", 2)
	text = lines[0]
	if len(lines) == 2 && strings.HasPrefix(lines[0], "untrusted comment: ") {
		text = lines[1]
	}
	b, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return publicKey{}, err
	}
	if len(b) != keySize || !bytes.Equal(b[:2], keyAlgorithm) {
		return publicKey{}, errors.New("invalid minisign public key")
	}
	k := publicKey{key: ed25519.PublicKey(b[2+keyIDSize:])}
	copy(k.id[:], b[2:])
	return k, nil
}

// signature is a minisign signature of a prehashed file.
type signature struct {
	keyID          [keyIDSize]byte
	file           []byte
	trustedComment string
	global         []byte
}

// decodeSignature decodes a signature file: the base64 text of the four lines of a
// minisign signature. The lines are the untrusted comment, the file signature, the
// trusted comment, and the global signature of the file signature and trusted comment.
func decodeSignature(encoded []byte) (signature, error) {
	text, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil {
		return signature{}, err
	}
	lines := strings.SplitN(string(text), "\n", 4)
	if len(lines) != 4 {
		return signature{}, errors.New("invalid minisign signature")
	}
	untrusted := strings.TrimRight(lines[0], "\r")
	trusted, ok := strings.CutPrefix(
		strings.TrimRight(lines[2], "\r"),
		"trusted comment: ",
	)
	if !ok || !strings.HasPrefix(untrusted, "untrusted comment: ") {
		return signature{}, errors.New("invalid minisign signature comment")
	}
	file, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil {
		return signature{}, err
	}
	global, err := base64.StdEncoding.DecodeString(lines[3])
	if err != nil {
		return signature{}, err
	}
	if len(file) != signatureSize ||
		!bytes.Equal(file[:2], prehashAlgorithm) ||
		len(global) != ed25519.SignatureSize {
		return signature{}, errors.New("invalid minisign signature")
	}
	s := signature{
		file:           file[2+keyIDSize:],
		trustedComment: trusted,
		global:         global,
	}
	copy(s.keyID[:], file[2:])
	return s, nil
}

// names reports whether the trusted comment of s names the file name, so a signed file
// of another product, platform, or version fails. verify authenticates the comment.
func (s signature) names(name string) bool {
	return slices.Contains(strings.Split(s.trustedComment, "\t"), "file:"+name)
}

// verify reports whether key signed hash, the BLAKE2b-512 hash of a file, and the
// trusted comment of s.
func (s signature) verify(key publicKey, hash []byte) bool {
	return s.keyID == key.id &&
		ed25519.Verify(key.key, hash, s.file) &&
		ed25519.Verify(
			key.key,
			slices.Concat(s.file, []byte(s.trustedComment)),
			s.global,
		)
}
