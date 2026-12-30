// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oidc

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/user"
)

// Writer creates and deletes links in one transaction. It makes no identity check and
// ends no sessions: the caller authorizes the change and revokes the sessions of
// deleted links.
type Writer struct {
	svc *Service
	tx  gorp.Tx
}

// Create links account to u and returns the link. It returns a validation error when u
// already has a link for the account's issuer or another user holds the account.
// [ErrorProvider] gives each case its own wire type.
func (w Writer) Create(
	ctx context.Context,
	u user.Key,
	account Account,
) (Link, error) {
	l := Link{
		Key:     uuid.New(),
		User:    u,
		Issuer:  account.Issuer,
		Account: account.ID,
		Label:   account.Label,
	}
	if err := l.Validate(); err != nil {
		return Link{}, err
	}
	if err := w.refuseLinked(ctx, u, account); err != nil {
		return Link{}, err
	}
	if err := w.svc.table.NewCreate().Entry(&l).Exec(ctx, w.tx); err != nil {
		return Link{}, err
	}
	return l, w.svc.unlinked.NewDelete().
		Where(gorp.MatchKeys[string, *UnlinkedAccount](accountKey(l.Issuer, l.Account))).
		Exec(ctx, w.tx)
}

// accountKey returns the key of an [UnlinkedAccount]. An issuer is a URL, so it holds
// no space.
func accountKey(issuer, account string) string { return issuer + " " + account }

// Reset removes each link of u. Unlike after [Writer.Delete], a later login with one of
// the accounts creates no second user while u exists. The person logs in with the
// account again once an invite or u links it.
func (w Writer) Reset(ctx context.Context, u user.Key) error {
	var links []Link
	if err := w.svc.NewRetrieve().
		Where(MatchUsers(u)).
		Entries(&links).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	unlinked := lo.Map(links, func(l Link, _ int) *UnlinkedAccount {
		return &UnlinkedAccount{Key: accountKey(l.Issuer, l.Account), User: u}
	})
	if err := w.svc.unlinked.NewCreate().
		Entries(&unlinked).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.Delete(ctx, lo.Map(links, func(l Link, _ int) LinkKey { return l.Key })...)
}

// Delete removes the links with the given keys. Unknown keys are ignored.
func (w Writer) Delete(ctx context.Context, keys ...LinkKey) error {
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[LinkKey, *Link](keys...)).
		Exec(ctx, w.tx)
}

// refuseLinked returns errProviderLinked or errAccountLinked when account cannot link
// to u.
func (w Writer) refuseLinked(ctx context.Context, u user.Key, account Account) error {
	held, err := w.svc.NewRetrieve().
		Where(MatchIssuers(account.Issuer)).
		Where(MatchUsers(u)).
		Exists(ctx, w.tx)
	if err != nil {
		return err
	}
	if held {
		return errProviderLinked
	}
	taken, err := w.svc.NewRetrieve().
		Where(MatchIssuers(account.Issuer)).
		Where(MatchAccounts(account.ID)).
		Exists(ctx, w.tx)
	if err != nil {
		return err
	}
	if taken {
		return errAccountLinked
	}
	return nil
}
