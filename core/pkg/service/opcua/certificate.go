// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"bytes"
	"context"
	"encoding/pem"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding"
	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// pemHeader starts each certificate block of a PEM file.
const pemHeader = "-----BEGIN CERTIFICATE-----"

// migrateServerCertificate stores pem, the pinned server certificate of dev, and
// returns its key. It leaves out a broken block after the leaf, which is the only
// certificate that the Driver compares. It returns an empty key when pem is not PEM or
// does not parse, or when its leaf is broken.
func migrateServerCertificate(
	ctx context.Context,
	w certificate.Writer,
	ins alamos.Instrumentation,
	dev device.Device,
	pem string,
) (string, error) {
	if !strings.Contains(pem, pemHeader) {
		return "", nil
	}
	pem, err := dropBrokenBlocks(pem)
	if err != nil {
		return "", errors.Wrapf(err, "server certificate of device %s", dev.Key)
	}
	c := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: dev.Name + " server certificate"},
		Pem:  pem,
	}}
	err = w.Create(ctx, &c, nil)
	if errors.Is(err, validate.ErrValidation) {
		ins.L.Warn(
			"cleared the pinned server certificate of an OPC UA device, since it does "+
				"not parse",
			zap.String("device", dev.Key),
			zap.String("name", dev.Name),
			zap.Error(err),
		)
		return "", nil
	}
	if err != nil {
		return "", errors.Wrapf(err, "server certificate of device %s", dev.Key)
	}
	return c.Base().Key.String(), nil
}

// dropBrokenBlocks returns the PEM blocks of text that can be read. It returns text as
// it is when a broken block comes before the first of them, as the next certificate
// must not take the place of a broken leaf.
func dropBrokenBlocks(text string) (string, error) {
	data := encoding.RemoveBOMs([]byte(text))
	_, rest := pem.Decode(data)
	if _, whole := xpem.DecodeAll(data[:len(data)-len(rest)]); !whole {
		return text, nil
	}
	blocks, _ := xpem.DecodeAll(data)
	var out bytes.Buffer
	if err := xpem.Write(&out, blocks...); err != nil {
		return "", err
	}
	return out.String(), nil
}

// migrateClientCertificate saves path, the client certificate of dev, as a file
// certificate, and returns its key. When keyPath is not empty, the certificate names a
// key file with a new name, and gets a warning that tells an admin to copy keyPath to
// it. It returns an empty key when path is empty.
func migrateClientCertificate(
	ctx context.Context,
	w certificate.Writer,
	statuses status.Writer,
	dev device.Device,
	path, keyPath string,
) (string, error) {
	if path == "" {
		return "", nil
	}
	key := uuid.New()
	file := certificate.FileCertificate{
		Key:  key,
		Name: dev.Name + " client certificate",
		Path: path,
		Rack: dev.Rack,
	}
	if keyPath != "" {
		file.PrivateKeyFile = new(key.String() + ".pem")
	}
	c := certificate.Certificate{Variant: file}
	if err := w.Create(ctx, &c, nil); err != nil {
		return "", errors.Wrapf(err, "client certificate of device %s", dev.Key)
	}
	if keyPath == "" {
		return key.String(), nil
	}
	renamed := status.Status[any]{
		Owner:   new(c.ResourceID()),
		Name:    file.Name,
		Time:    telem.Now(),
		Variant: status.VariantWarning,
		Message: "Private key file renamed",
		Description: "The Driver reads the private key of this certificate from its " +
			"secrets folder now. Copy " + keyPath + " into the secrets folder of the " +
			"Driver as " + *file.PrivateKeyFile + ".",
	}
	if err := statuses.Set(ctx, &renamed); err != nil {
		return "", err
	}
	return key.String(), nil
}
