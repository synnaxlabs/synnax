// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// host is a record with an address.
type host struct {
	Key     string `json:"key"`
	Address string `json:"address"`
}

func (h *host) GorpKey() string { return h.Key }

func (h *host) EncodeOrc(w *orc.Writer) error {
	w.String(h.Key)
	w.String(h.Address)
	return nil
}

func (h *host) DecodeOrc(r *orc.Reader) (err error) {
	if h.Key, err = r.String(); err != nil {
		return err
	}
	h.Address, err = r.String()
	return err
}

var _ = Describe("Redirected", func() {
	It("Should return what a write redirects and roll the write back", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		hosts := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *host]{
			DB: db, Name: "device",
		}))
		Expect(hosts.NewCreate().
			Entry(&host{Key: "a", Address: "plant"}).
			Exec(ctx, db)).To(Succeed())
		match := gorp.MatchKeys[string, *host]("a")
		id := resource.ID{Type: resource.TypeDevice, Key: "a"}
		d := secret.NewDestination(
			resource.TypeDevice,
			hosts,
			func(id resource.ID) (string, error) { return id.Key, nil },
			func(*host) {},
		)
		Expect(secrettestutil.Redirected(ctx, db, d, id, func(tx gorp.Tx) error {
			return hosts.NewUpdate().Where(match).
				ChangeErr(func(_ gorp.Context, h *host) (*host, error) {
					h.Address = "other"
					return h, nil
				}).
				Exec(ctx, tx)
		})).To(ConsistOf(id))
		var stored host
		Expect(gorp.BindValue(hosts.NewRetrieve().Where(match), &stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Address).To(Equal("plant"))
	})
})

var _ = Describe("NewCipher", func() {
	It("Should open what it seals, only with the same associated data", func() {
		aead := secrettestutil.NewCipher()
		sealed := aead.Seal(nil, nil, []byte("hunter2"), []byte("a"))
		Expect(aead.Open(nil, nil, sealed, []byte("a"))).To(Equal([]byte("hunter2")))
		Expect(aead.Open(nil, nil, sealed, []byte("b"))).Error().
			To(MatchError(ContainSubstring("message authentication failed")))
		Expect(secrettestutil.NewCipher().Open(nil, nil, sealed, []byte("a"))).
			Error().
			To(MatchError(ContainSubstring("message authentication failed")))
	})
})

var _ = Describe("OpenService", func() {
	It("Should open a service that stores and resolves secrets", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		r := secrettestutil.CoreRack.ResourceID()
		svc := secrettestutil.OpenService(ctx, db)
		s := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{Name: "Key"}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s, []byte("hunter2"))
		})).To(Succeed())
		cmd := task.Command{
			Task: uuid.New(),
			Type: "test_connection",
			Key:  "cmd",
			Args: msgpack.EncodedJSON{"host": "plc"},
		}
		g := grant.Grant{Subject: r, Command: cmd, Secrets: []secret.Key{s.Base().Key}}
		key := MustSucceed(svc.Grant(ctx, db, g))
		spent, values := MustSucceed2(svc.Resolve(ctx, r, cmd.Task, key))
		Expect(spent.Command).To(Equal(cmd))
		Expect(values).To(Equal(map[secret.Key][]byte{s.Base().Key: []byte("hunter2")}))
	})
})
