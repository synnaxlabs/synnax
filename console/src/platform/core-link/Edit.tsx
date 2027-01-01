// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, status } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, errors, type record } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";
import type { z } from "zod";

import { Address } from "@/platform/address";
import {
  DEFAULT_PORT,
  formZ as connectFormZ,
  NO_RACK,
} from "@/platform/core-link/connection";
import { reroute } from "@/platform/core-link/pair";
import { Device } from "@/platform/device";
import { Modals } from "@/platform/modals";
import { TLS } from "@/platform/tls";

const formZ = connectFormZ.pick({ address: true, transport: true });

const path = deep.path<z.infer<typeof formZ>>();

interface EditParams {
  link: record.KeyedNamed<link.Key>;
  route: link.DialRoute;
}

const Edit = ({
  link: { key, name },
  route: { address, transport },
  close,
}: Modals.ContentProps<EditParams, void>): ReactElement => {
  const here = Synnax.use();
  const form = Form.use<typeof formZ>({
    schema: formZ,
    values: { address, transport },
  });
  const [variant, setVariant] = useState<status.Variant>("success");
  const [message, setMessage] = useState<string>();
  const handleConnect = async (): Promise<void> => {
    if (variant === "loading" || !form.validate()) return;
    setVariant("loading");
    setMessage(undefined);
    try {
      await reroute({ here, key, ...form.value() });
      close();
    } catch (e) {
      setVariant("error");
      setMessage(errors.fromUnknown(e).message);
    }
  };
  return (
    <Device.ConnectFrame>
      <Modal.Header icon={<Icon.Core />}>{["Edit connection", name]}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formZ> {...form}>
          <Form.Sections>
            <Form.Section title="Connection">
              <Address.Field path={path.address} defaultPort={DEFAULT_PORT} />
            </Form.Section>
            <Form.Section title="Security">
              <TLS.EncryptionField path={path.transport} rack={NO_RACK} name={name} />
            </Form.Section>
          </Form.Sections>
        </Form.Form>
      </Modal.Body>
      <Device.ConnectFooter
        reason={null}
        variant={variant}
        message={message}
        onConnect={() => void handleConnect()}
        onCancel={() => close()}
      />
    </Device.ConnectFrame>
  );
};

/**
 * Opens the dialog that leads a link to a new address of the same Core. It closes once
 * the two are connected there.
 */
export const useEditModal = Modals.create(Edit);
