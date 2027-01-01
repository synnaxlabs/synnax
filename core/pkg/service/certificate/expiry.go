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
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"io/fs"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
	"golang.org/x/crypto/cryptobyte"
	casn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// expiryWarning is how long before a certificate expires that its status becomes a
// warning.
const expiryWarning = 30 * telem.Day

const dateLayout = "January 2, 2006"

// p256Distrust is when Chrome stops trusting a CA with an ECDSA P-256 key.
var p256Distrust = telem.NewTimeStamp(
	time.Date(2027, time.March, 15, 0, 0, 0, 0, time.UTC),
)

// expiryStatus returns the status that reports the validity of c at now, and false when
// the expiry of c is unknown.
func expiryStatus(c Certificate, now telem.TimeStamp) (status.Status[any], bool) {
	details, ok := c.Details()
	if !ok {
		return status.Status[any]{}, false
	}
	s := validityStatus(c.Base().Name, details, now)
	s.Owner = new(c.ResourceID())
	return s, true
}

// hasP256CA reports whether a CA in the leaf-first chain has an ECDSA key on P-256, or
// whether the issuer that the chain leaves out signed its last certificate with one. A
// certificate is a CA when its basic constraints say so. A leaf with a P-256 key under
// another CA is not affected.
func hasP256CA(chain []*x509.Certificate) bool {
	for _, c := range chain {
		if c.IsCA && isP256(c) {
			return true
		}
	}
	return signedByP256(chain[len(chain)-1])
}

func isP256(c *x509.Certificate) bool {
	key, ok := c.PublicKey.(*ecdsa.PublicKey)
	return ok && key.Curve == elliptic.P256()
}

// signedByP256 reports whether the issuer of c signed it with an ECDSA P-256 key. A
// self-signed c has no other issuer. Both integers of an ECDSA signature are less than
// the order of the curve. They fit in 256 bits for P-256, and for a larger curve only
// with a chance of about 2^-256.
func signedByP256(c *x509.Certificate) bool {
	ecdsaSignatures := []x509.SignatureAlgorithm{
		x509.ECDSAWithSHA1,
		x509.ECDSAWithSHA256,
		x509.ECDSAWithSHA384,
		x509.ECDSAWithSHA512,
	}
	if !slices.Contains(ecdsaSignatures, c.SignatureAlgorithm) ||
		bytes.Equal(c.RawIssuer, c.RawSubject) {
		return false
	}
	var (
		sig   = cryptobyte.String(c.Signature)
		inner cryptobyte.String
		r, s  big.Int
	)
	if !sig.ReadASN1(&inner, casn1.SEQUENCE) || !inner.ReadASN1Integer(&r) ||
		!inner.ReadASN1Integer(&s) {
		return false
	}
	return r.BitLen() <= 256 && s.BitLen() <= 256
}

// addP256CA adds to s, the validity status of a certificate at now, the warning that
// its chain holds a CA with an ECDSA P-256 key, which Chrome stops trusting at
// distrust. A validity warning or error keeps its message, as the certificate needs a
// replacement either way, and the description gives both.
func addP256CA(s status.Status[any], now, distrust telem.TimeStamp) status.Status[any] {
	if s.Variant == status.VariantSuccess {
		s.Variant = status.VariantWarning
		s.Message = "CA uses a P-256 key"
	}
	date := distrust.Time().UTC().Format(dateLayout)
	chrome := "Chrome stops trusting these CAs on " + date + ". Before then, get"
	if now >= distrust {
		chrome = "Chrome does not trust these CAs after " + date + ". Get"
	}
	s.Description += " The certificate chain holds a CA with an ECDSA P-256 key. " +
		chrome + " a certificate from a CA that does not use a P-256 key. Google has " +
		"not said if this applies to a CA that your organization installs on its " +
		"computers."
	return s
}

// addReloadError adds to s, the validity status of the certificate that a listener
// presents, the warning that the changed files of the certificate did not load. A
// status that already is a warning or an error keeps its message.
func addReloadError(s status.Status[any], err error) status.Status[any] {
	if s.Variant == status.VariantSuccess {
		s.Variant = status.VariantWarning
		s.Message = "Failed to load new certificate"
	}
	s.Description += " The files of the certificate changed and do not load, so the " +
		"listener keeps the certificate that it has. Fix the files before the Core " +
		"restarts. Error: " + err.Error()
	return s
}

// validityStatus returns the status named name that reports the validity at now of a
// certificate with details.
func validityStatus(
	name string,
	details Details,
	now telem.TimeStamp,
) status.Status[any] {
	date := details.NotAfter.Time().UTC().Format(dateLayout)
	s := status.Status[any]{
		Name:        name,
		Time:        now,
		Variant:     status.VariantSuccess,
		Message:     "Certificate valid",
		Description: "The certificate expires on " + date + ".",
	}
	// A NotAfter past the last time stamp saturates, so its date is not the real one.
	if details.NotAfter == telem.TimeStampMax {
		s.Description = "The certificate does not expire."
	}
	switch {
	case now < details.NotBefore:
		s.Variant = status.VariantWarning
		s.Message = "Certificate not yet valid"
		s.Description = "The certificate becomes valid on " +
			details.NotBefore.Time().UTC().Format(dateLayout) + "."
	case now >= details.NotAfter:
		s.Variant = status.VariantError
		s.Message = "Certificate expired"
		s.Description = "The certificate expired on " + date +
			". Replace it with a new certificate."
	case now >= details.NotAfter.Add(-expiryWarning):
		s.Variant = status.VariantWarning
		s.Message = "Certificate expires soon"
		s.Description = "The certificate expires on " + date +
			". Replace it before then."
	}
	return s
}

// unchanged reports whether next says what prev says, so next needs no write.
func unchanged(next, prev status.Status[any]) bool {
	return next.Variant == prev.Variant && next.Message == prev.Message &&
		next.Description == prev.Description && next.Name == prev.Name
}

// writeExpiry writes the expiry status of each certificate whose status changed.
func (s *Service) writeExpiry(ctx context.Context) error {
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var certs []Certificate
		if err := s.NewRetrieve().Entries(&certs).Exec(ctx, tx); err != nil {
			return err
		}
		now := s.cfg.Now()
		next := make(map[resource.ID]status.Status[any], len(certs))
		for _, c := range certs {
			if st, ok := expiryStatus(c, now); ok {
				next[*st.Owner] = st
			}
		}
		if len(next) == 0 {
			return nil
		}
		var prev []status.Status[any]
		if err := s.cfg.Status.NewRetrieve[any]().
			Where(status.MatchOwners[any](lo.Keys(next)...)).
			Entries(&prev).
			Exec(ctx, tx); err != nil {
			return err
		}
		for _, p := range prev {
			if unchanged(next[*p.Owner], p) {
				delete(next, *p.Owner)
			}
		}
		w := s.cfg.Status.NewWriter(tx)
		for _, c := range certs {
			if st, ok := next[c.ResourceID()]; ok {
				if err := w.Set(ctx, &st); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ownPrefix is the start of the key of the status of each certificate that the node
// presents.
func (s *Service) ownPrefix() string {
	return node.ResourceID(s.cfg.HostKey).String() + ":certificate:"
}

// caPrefix is the start of the key of the status of each CA that the node presents.
func (s *Service) caPrefix() string { return s.ownPrefix() + "ca:" }

// ownCheck is the result of one read of the certificates that the node presents.
type ownCheck struct {
	// next is the expiry status of each certificate that the check read, by key.
	next map[status.Key]status.Status[any]
	// unread holds the status keys of the listener certificates that the check could
	// not read.
	unread set.Set[status.Key]
	// caUnread is true when the check could not read the CA file.
	caUnread bool
}

// readOwn reads each certificate that the node presents and returns its expiry status
// at now: each CA in the CA file, keyed by its fingerprint, and the certificate of each
// listener, keyed by its address. It logs each certificate that it cannot read.
func (s *Service) readOwn(now telem.TimeStamp) ownCheck {
	c := ownCheck{
		next:   make(map[status.Key]status.Status[any]),
		unread: make(set.Set[status.Key]),
	}
	add := func(key, name string, details Details, p256CA bool, reloadErr error) {
		st := validityStatus(name, details, now)
		if p256CA {
			st = addP256CA(st, now, p256Distrust)
		}
		if reloadErr != nil {
			st = addReloadError(st, reloadErr)
		}
		st.Key = key
		c.next[key] = st
	}
	if s.cfg.CA != nil {
		cas, err := s.cfg.CA.LoadCAs()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			c.caUnread = true
			s.cfg.L.Error("failed to read the CA certificates", zap.Error(err))
		}
		for _, ca := range cas {
			details := newDetails(ca)
			add(
				s.caPrefix()+details.Sha256,
				"CA certificate "+details.Sha256[:8],
				details,
				isP256(ca),
				nil,
			)
		}
	}
	for _, l := range s.cfg.Listeners {
		key := s.ownPrefix() + string(l.Address)
		chain, err := readChain(l.Source)
		if err != nil {
			c.unread.Add(key)
			s.cfg.L.Error(
				"failed to read the certificate of a listener",
				zap.Stringer("address", l.Address),
				zap.Error(err),
			)
			continue
		}
		var reloadErr error
		if r, ok := l.Source.(cert.Reloader); ok {
			reloadErr = r.ReloadError()
		}
		add(
			key,
			"Certificate of "+string(l.Address),
			newDetails(chain[0]),
			hasP256CA(chain),
			reloadErr,
		)
	}
	return c
}

// readChain returns the leaf-first chain that src presents to a client that sends no
// server name. It leaves out each intermediate that does not parse, which the TLS
// server still presents, as only the P-256 check reads the intermediates.
func readChain(src cert.Source) ([]*x509.Certificate, error) {
	c, err := src.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		return nil, err
	}
	leaf, err := cert.Leaf(c)
	if err != nil {
		return nil, err
	}
	chain := []*x509.Certificate{leaf}
	for i := 1; i < len(c.Certificate); i++ {
		if ca, err := parseCertificate(c.Certificate[i]); err == nil {
			chain = append(chain, ca)
		}
	}
	return chain, nil
}

// writeOwnExpiry writes the expiry status of each certificate that the node presents
// whose status changed, and deletes the status of each one that it no longer presents.
// The status of a certificate that the check cannot read stays as it is.
func (s *Service) writeOwnExpiry(ctx context.Context) error {
	c := s.readOwn(s.cfg.Now())
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var prev []status.Status[any]
		if err := s.cfg.Status.NewRetrieve[any]().
			WherePrefix(s.ownPrefix()).
			Entries(&prev).
			Exec(ctx, tx); err != nil {
			return err
		}
		var stale []status.Key
		for _, p := range prev {
			n, read := c.next[p.Key]
			kept := c.unread.Contains(p.Key) ||
				(c.caUnread && strings.HasPrefix(p.Key, s.caPrefix()))
			switch {
			case read && unchanged(n, p):
				delete(c.next, p.Key)
			case !read && !kept:
				stale = append(stale, p.Key)
			}
		}
		w := s.cfg.Status.NewWriter(tx)
		if err := w.Delete(ctx, stale...); err != nil {
			return err
		}
		for _, st := range c.next {
			if err := w.Set(ctx, &st); err != nil {
				return err
			}
		}
		return nil
	})
}
