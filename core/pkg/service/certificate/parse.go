// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate

import (
	"bytes"
	"crypto"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/crypto/cryptobyte"
	casn1 "golang.org/x/crypto/cryptobyte/asn1"
)

const (
	damagedCertificate = "is damaged or incomplete. Copy the whole certificate again."
	privateKeyInChain  = "contains a private key. Remove it, and keep only certificates."
	damagedKey         = "is damaged or incomplete. Copy the whole private key again."
	protectedKey       = "has a password. Remove the password from the key first."
	unsupportedKey     = "is not a supported type. " +
		"Use an RSA, ECDSA, Ed25519, or seed-only ML-DSA key in PKCS #8 format."
)

// parseChain parses the leaf-first chain of CERTIFICATE blocks in text. It returns the
// chain encoded again as PEM, so no text outside the blocks is kept, and the leaf. It
// returns a validation error when text holds no certificate, a block of another type, a
// broken block, or a certificate that does not parse.
func parseChain(text string) (string, *x509.Certificate, error) {
	var (
		out           bytes.Buffer
		leaf          *x509.Certificate
		data          = removeBOMs([]byte(text))
		blocks, whole = xpem.DecodeAll(data)
	)
	for _, block := range blocks {
		if strings.HasSuffix(block.Type, "PRIVATE KEY") {
			return "", nil, pemError(privateKeyInChain)
		}
		if block.Type != "CERTIFICATE" {
			return "", nil, pemError(
				"contains a block of type %s. Remove it, and keep only certificates.",
				block.Type,
			)
		}
		cert, err := parseCertificate(block.Bytes)
		if err != nil {
			return "", nil, validate.PathedError(
				validate.WithCause(err, damagedCertificate),
				"pem",
			)
		}
		if leaf == nil {
			leaf = cert
		}
		if err := pem.Encode(&out, &pem.Block{
			Type:  "CERTIFICATE",
			Bytes: block.Bytes,
		}); err != nil {
			return "", nil, err
		}
	}
	if !whole {
		if beginsPrivateKey.Match(data) {
			return "", nil, pemError(privateKeyInChain)
		}
		return "", nil, pemError(damagedCertificate)
	}
	if leaf == nil {
		return "", nil, pemError(
			"must be PEM text that starts with -----BEGIN CERTIFICATE-----",
		)
	}
	return out.String(), leaf, nil
}

// removeBOMs removes each byte order mark of data. Files that are joined can leave one
// before any block, and pem.Decode does not find a block after a mark on its line.
func removeBOMs(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\ufeff"), nil)
}

// ParseDetails returns the details of the leaf of the certificate chain in data. data
// is DER when it starts as a DER certificate does, with a SEQUENCE and a long-form
// length. Other data is PEM when it holds a CERTIFICATE block, else DER. The leaf is
// the first CERTIFICATE block, and blocks of other types are skipped. It returns an
// error when a certificate does not parse, or when PEM data holds a broken block.
func ParseDetails(data []byte) (Details, error) {
	if isDER(data) {
		leaf, err := parseCertificate(data)
		if err != nil {
			return Details{}, err
		}
		return newDetails(leaf), nil
	}
	data = removeBOMs(data)
	blocks, whole := xpem.DecodeAll(data)
	if !whole {
		return Details{}, pemError(damagedCertificate)
	}
	var leaf *x509.Certificate
	for _, block := range blocks {
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := parseCertificate(block.Bytes)
		if err != nil {
			return Details{}, err
		}
		if leaf == nil {
			leaf = cert
		}
	}
	if leaf == nil {
		var err error
		if leaf, err = parseCertificate(data); err != nil {
			return Details{}, err
		}
	}
	return newDetails(leaf), nil
}

// parseCertificate parses the DER certificate der. When Go refuses it, such as for a
// "_" in a PrintableString name, it reads only the names, the validity, the key, the
// basic constraints, and an ECDSA signature. A name value that Go refuses then keeps
// its bytes when they are UTF-8, and is left out when they are not. The result then
// holds only Raw, RawIssuer, RawSubject, Issuer, Subject, NotBefore, NotAfter,
// PublicKey, IsCA, BasicConstraintsValid, SignatureAlgorithm, and Signature. It
// returns the error of x509.ParseCertificate when der does not hold the names, the
// validity, and the key.
func parseCertificate(der []byte) (*x509.Certificate, error) {
	cert, err := x509.ParseCertificate(der)
	if err == nil {
		return cert, nil
	}
	if cert, ok := readParts(der); ok {
		return cert, nil
	}
	return nil, err
}

func readParts(der []byte) (*x509.Certificate, bool) {
	var (
		input                                 = cryptobyte.String(der)
		outer, tbs, validity, issuer, subject cryptobyte.String
		key                                   cryptobyte.String
	)
	if !input.ReadASN1(&outer, casn1.SEQUENCE) || !input.Empty() ||
		!outer.ReadASN1(&tbs, casn1.SEQUENCE) ||
		!tbs.SkipOptionalASN1(casn1.Tag(0).Constructed().ContextSpecific()) ||
		!tbs.SkipASN1(casn1.INTEGER) ||
		!tbs.SkipASN1(casn1.SEQUENCE) ||
		!tbs.ReadASN1Element(&issuer, casn1.SEQUENCE) ||
		!tbs.ReadASN1(&validity, casn1.SEQUENCE) ||
		!tbs.ReadASN1Element(&subject, casn1.SEQUENCE) ||
		!tbs.ReadASN1Element(&key, casn1.SEQUENCE) {
		return nil, false
	}
	cert := &x509.Certificate{Raw: der}
	var ok bool
	if cert.Issuer, ok = readName(issuer); !ok {
		return nil, false
	}
	if cert.Subject, ok = readName(subject); !ok {
		return nil, false
	}
	if cert.NotBefore, ok = readTime(&validity); !ok {
		return nil, false
	}
	if cert.NotAfter, ok = readTime(&validity); !ok {
		return nil, false
	}
	// x509.ParseCertificate also leaves the key nil for a type that it cannot read.
	if pub, err := x509.ParsePKIXPublicKey(key); err == nil {
		cert.PublicKey = pub
	}
	cert.RawIssuer, cert.RawSubject = issuer, subject
	cert.IsCA, cert.BasicConstraintsValid = readBasicConstraints(tbs)
	cert.SignatureAlgorithm, cert.Signature = readECDSASignature(outer)
	return cert, true
}

// readBasicConstraints reads the basic constraints from the fields of a TBS
// certificate that follow its key. It returns whether the certificate is a CA, and
// whether it has basic constraints that read.
func readBasicConstraints(tbs cryptobyte.String) (isCA, ok bool) {
	var (
		extensions, list cryptobyte.String
		present          bool
	)
	if !tbs.SkipOptionalASN1(casn1.Tag(1).ContextSpecific()) ||
		!tbs.SkipOptionalASN1(casn1.Tag(2).ContextSpecific()) ||
		!tbs.ReadOptionalASN1(
			&extensions,
			&present,
			casn1.Tag(3).Constructed().ContextSpecific(),
		) || !present || !extensions.ReadASN1(&list, casn1.SEQUENCE) {
		return false, false
	}
	basicConstraints := asn1.ObjectIdentifier{2, 5, 29, 19}
	for !list.Empty() {
		var (
			extension, value, constraints cryptobyte.String
			id                            asn1.ObjectIdentifier
		)
		if !list.ReadASN1(&extension, casn1.SEQUENCE) ||
			!extension.ReadASN1ObjectIdentifier(&id) {
			return false, false
		}
		if !id.Equal(basicConstraints) {
			continue
		}
		if !extension.SkipOptionalASN1(casn1.BOOLEAN) ||
			!extension.ReadASN1(&value, casn1.OCTET_STRING) ||
			!value.ReadASN1(&constraints, casn1.SEQUENCE) {
			return false, false
		}
		if !constraints.PeekASN1Tag(casn1.BOOLEAN) {
			return false, true
		}
		return constraints.ReadASN1Boolean(&isCA) && isCA, true
	}
	return false, false
}

// readECDSASignature reads the signature algorithm and the signature that follow the
// TBS certificate in outer. It returns x509.UnknownSignatureAlgorithm and no signature
// for an algorithm other than ECDSA.
func readECDSASignature(outer cryptobyte.String) (x509.SignatureAlgorithm, []byte) {
	var (
		algorithm cryptobyte.String
		id        asn1.ObjectIdentifier
		signature asn1.BitString
	)
	if !outer.ReadASN1(&algorithm, casn1.SEQUENCE) ||
		!algorithm.ReadASN1ObjectIdentifier(&id) ||
		!outer.ReadASN1BitString(&signature) {
		return x509.UnknownSignatureAlgorithm, nil
	}
	ecdsa := map[string]x509.SignatureAlgorithm{
		"1.2.840.10045.4.1":   x509.ECDSAWithSHA1,
		"1.2.840.10045.4.3.2": x509.ECDSAWithSHA256,
		"1.2.840.10045.4.3.3": x509.ECDSAWithSHA384,
		"1.2.840.10045.4.3.4": x509.ECDSAWithSHA512,
	}
	algo, ok := ecdsa[id.String()]
	if !ok {
		return x509.UnknownSignatureAlgorithm, nil
	}
	return algo, signature.RightAlign()
}

func readTime(der *cryptobyte.String) (time.Time, bool) {
	var (
		t  time.Time
		ok bool
	)
	switch {
	case der.PeekASN1Tag(casn1.UTCTime):
		ok = der.ReadASN1UTCTime(&t)
	case der.PeekASN1Tag(casn1.GeneralizedTime):
		ok = der.ReadASN1GeneralizedTime(&t)
	}
	return t, ok
}

func readName(der cryptobyte.String) (pkix.Name, bool) {
	var rdns pkix.RDNSequence
	if !der.ReadASN1(&der, casn1.SEQUENCE) {
		return pkix.Name{}, false
	}
	for !der.Empty() {
		var (
			set cryptobyte.String
			rdn pkix.RelativeDistinguishedNameSET
		)
		if !der.ReadASN1(&set, casn1.SET) {
			return pkix.Name{}, false
		}
		for !set.Empty() {
			var (
				atv, value cryptobyte.String
				tag        casn1.Tag
				attr       pkix.AttributeTypeAndValue
			)
			if !set.ReadASN1(&atv, casn1.SEQUENCE) ||
				!atv.ReadASN1ObjectIdentifier(&attr.Type) ||
				!atv.ReadAnyASN1Element(&value, &tag) {
				return pkix.Name{}, false
			}
			var ok bool
			if attr.Value, ok = nameValue(value, tag); ok {
				rdn = append(rdn, attr)
			}
		}
		rdns = append(rdns, rdn)
	}
	var name pkix.Name
	name.FillFromRDNSequence(&rdns)
	return name, true
}

// nameValue returns the value of a name attribute from its DER element. A string reads
// as x509.ParseCertificate reads it, and another type keeps its DER, which
// pkix.Name.String prints as hex as Go does. A string that Go refuses keeps its bytes
// when they are UTF-8, and nameValue returns false when they are not.
func nameValue(element cryptobyte.String, tag casn1.Tag) (any, bool) {
	content := element
	if !content.ReadASN1(&content, tag) {
		return nil, false
	}
	switch tag {
	case casn1.T61String:
		// Go reads T.61 as Latin-1.
		out := make([]byte, 0, len(content))
		for _, b := range content {
			out = utf8.AppendRune(out, rune(b))
		}
		return string(out), true
	case casn1.PrintableString:
		if !slices.ContainsFunc(content, func(b byte) bool { return !isPrintable(b) }) {
			return string(content), true
		}
	case casn1.UTF8String:
		return string(content), utf8.Valid(content)
	case casn1.Tag(asn1.TagBMPString):
		if s, ok := readBMP(content); ok {
			return s, true
		}
	case casn1.IA5String:
		if !slices.ContainsFunc(
			content,
			func(b byte) bool { return b > unicode.MaxASCII },
		) {
			return string(content), true
		}
	case casn1.Tag(asn1.TagNumericString):
		if !slices.ContainsFunc(content, func(b byte) bool {
			return (b < '0' || b > '9') && b != ' '
		}) {
			return string(content), true
		}
	default:
		return asn1.RawValue{FullBytes: element}, true
	}
	return string(content), utf8.Valid(content)
}

// isPrintable reports whether x509.ParseCertificate accepts b in a PrintableString.
func isPrintable(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' ||
		'\'' <= b && b <= ')' || '+' <= b && b <= '/' ||
		b == ' ' || b == ':' || b == '=' || b == '?' || b == '*' || b == '&'
}

// readBMP reads a BMPString as x509.ParseCertificate does. It returns false for a
// string that Go refuses.
func readBMP(b []byte) (string, bool) {
	if len(b)%2 != 0 {
		return "", false
	}
	b = bytes.TrimSuffix(b, []byte{0, 0})
	points := make([]uint16, 0, len(b)/2)
	for i := 0; i < len(b); i += 2 {
		p := uint16(b[i])<<8 | uint16(b[i+1])
		if p == 0xfffe || p == 0xffff || (p >= 0xfdd0 && p <= 0xfdef) ||
			(p >= 0xd800 && p <= 0xdfff) {
			return "", false
		}
		points = append(points, p)
	}
	return string(utf16.Decode(points)), true
}

// isDER reports whether data starts with a SEQUENCE tag and a long-form length of one
// to four bytes, as every DER certificate does. No text starts that way, so a DER
// certificate that holds PEM text in an extension is never read as PEM.
func isDER(data []byte) bool {
	return len(data) >= 2 && data[0] == 0x30 && data[1] >= 0x81 && data[1] <= 0x84
}

func pemError(format string, args ...any) error {
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, format, args...),
		"pem",
	)
}

// checkPrivateKey returns a validation error unless key holds a PEM private key that
// matches leaf, and no broken block. It skips the blocks before the key, such as EC
// PARAMETERS.
func checkPrivateKey(leaf *x509.Certificate, key []byte) error {
	blocks, whole := xpem.DecodeAll(key)
	i := slices.IndexFunc(blocks, func(b *pem.Block) bool {
		return strings.HasSuffix(b.Type, "PRIVATE KEY")
	})
	if !whole && (i >= 0 || beginsPrivateKey.Match(key)) {
		return keyError(damagedKey)
	}
	if i < 0 {
		return keyError(
			"must be PEM text with a line such as -----BEGIN PRIVATE KEY-----",
		)
	}
	priv, err := parsePrivateKey(blocks[i])
	if err != nil {
		return validate.PathedError(err, "private_key_pem")
	}
	if !samePublicKey(priv.Public(), leaf.PublicKey) {
		return keyError("does not match the certificate")
	}
	return nil
}

// beginsPrivateKey matches the first line of a PEM private key of any type.
var beginsPrivateKey = regexp.MustCompile(`-----BEGIN ([A-Z0-9]+ )*PRIVATE KEY-----`)

// parsePrivateKey returns the key in block, or a validation error that says why the
// Core cannot use it.
func parsePrivateKey(block *pem.Block) (crypto.Signer, error) {
	// A PKCS #1 or SEC 1 key with a password names its cipher in a header.
	if block.Type == "ENCRYPTED PRIVATE KEY" || block.Headers["DEK-Info"] != "" {
		return nil, validate.Errorf(protectedKey)
	}
	key, err := xpem.ToPrivateKey(block)
	if err != nil {
		// ToPrivateKey refuses the type of the block before it reads the key. Any
		// other key that is one whole DER value is complete, so its type is refused.
		if errors.Is(err, validate.ErrValidation) || isWholeDER(block.Bytes) {
			return nil, validate.WithCause(err, unsupportedKey)
		}
		return nil, validate.WithCause(err, damagedKey)
	}
	// An X25519 key parses but cannot sign.
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, validate.Errorf(unsupportedKey)
	}
	return signer, nil
}

// isWholeDER reports whether b is one DER value with nothing cut and nothing after it.
func isWholeDER(b []byte) bool {
	var v asn1.RawValue
	rest, err := asn1.Unmarshal(b, &v)
	return err == nil && len(rest) == 0
}

func keyError(msg string) error {
	return validate.PathedError(
		errors.Wrap(validate.ErrValidation, msg),
		"private_key_pem",
	)
}

// samePublicKey reports whether a and b are the same public key.
func samePublicKey(a, b crypto.PublicKey) bool {
	pub, ok := a.(interface {
		Equal(other crypto.PublicKey) bool
	})
	return ok && pub.Equal(b)
}

// timeStamp converts t to a TimeStamp, saturating at its bounds: a certificate may use
// a date such as 9999-12-31 that a TimeStamp cannot hold.
func timeStamp(t time.Time) telem.TimeStamp {
	if t.After(telem.TimeStampMax.Time()) {
		return telem.TimeStampMax
	}
	if t.Before(telem.TimeStampMin.Time()) {
		return telem.TimeStampMin
	}
	return telem.NewTimeStamp(t)
}

func newDetails(leaf *x509.Certificate) Details {
	sum1 := sha1.Sum(leaf.Raw)
	sum256 := sha256.Sum256(leaf.Raw)
	return Details{
		Subject:   leaf.Subject.String(),
		Issuer:    leaf.Issuer.String(),
		NotBefore: timeStamp(leaf.NotBefore),
		NotAfter:  timeStamp(leaf.NotAfter),
		Sha1:      hex.EncodeToString(sum1[:]),
		Sha256:    hex.EncodeToString(sum256[:]),
	}
}
