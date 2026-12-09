// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import * as z from "zod";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

const path = deep.path<z.infer<typeof FORM_SCHEMA>>();

export interface ConnectModalParams {
  /** The Core being edited. Absent when adding a new one. */
  coreKey?: string;
}

// The form asks whether the Core uses TLS, the opposite of the stored insecure.
const FORM_SCHEMA = Session.Core.coreZ
  .pick({ name: true, host: true, port: true })
  .extend({ secure: z.boolean(), cnsa2: z.boolean() });

const ZERO_VALUES: z.infer<typeof FORM_SCHEMA> = {
  name: "",
  host: "",
  port: 9090,
  secure: false,
  cnsa2: false,
};

/**
 * CNSA 2.0 applies only to TLS, and only the desktop Console has the proxy that offers
 * its algorithms.
 */
const CNSA2Field = (): ReactElement => {
  const secure = Form.useFieldValue(path.secure);
  return (
    <Form.CheckboxField
      path={path.cnsa2}
      label="CNSA 2.0"
      visible={Session.Runtime.ENGINE === "tauri" && secure}
    />
  );
};

const Connect = ({ coreKey, close }: Modals.ContentProps<ConnectModalParams, void>) => {
  const dispatch = Session.useDispatch();
  const isEdit = coreKey != null;
  const existing = Session.Core.useSelectState(coreKey);
  const methods = Form.use<typeof FORM_SCHEMA>({
    schema: FORM_SCHEMA,
    values:
      isEdit && existing != null
        ? {
            name: existing.name,
            host: existing.host,
            port: existing.port,
            secure: !existing.insecure,
            cnsa2: existing.cnsa2,
          }
        : { ...ZERO_VALUES },
  });

  // A record is an address-book entry: reachability is proven later at login, so a
  // save must not wait on (or be gated by) a live connectivity check.
  const handleSubmit = (): void => {
    if (!methods.validate()) return;
    const { secure, cnsa2, ...address } = methods.value();
    const data = { ...address, insecure: !secure, cnsa2: secure && cnsa2 };
    if (isEdit && existing != null)
      dispatch(
        Session.Core.set({
          ...data,
          key: coreKey,
          username: existing.username,
          password: existing.password,
          lastLogin: existing.lastLogin,
        }),
      );
    else dispatch(Session.Core.set({ ...data, username: "", password: "" }));
    close();
  };

  return (
    <Modal.Frame className={CSS.B("connect-core")}>
      <Modal.Header icon={<Icon.Core />}>Connect a Core</Modal.Header>
      <Form.Form<typeof FORM_SCHEMA> {...methods}>
        <Modal.Body gap="tiny" align="stretch">
          <Form.TextField
            path={path.name}
            inputProps={{
              autoFocus: true,
              variant: "text",
              level: "h2",
              placeholder: "Core name",
              grow: true,
            }}
          />
          <Flex.Box x align="stretch">
            <Form.TextField path={path.host} grow />
            <Form.NumericField path={path.port} />
            <Form.CheckboxField path={path.secure} />
          </Flex.Box>
          <CNSA2Field />
        </Modal.Body>
      </Form.Form>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            onClick={handleSubmit}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
            variant="filled"
          >
            {isEdit ? "Save" : "Connect"}
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useConnectModal = Modals.create<ConnectModalParams>(Connect);
