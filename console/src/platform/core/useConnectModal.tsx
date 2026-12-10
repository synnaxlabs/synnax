// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { CSS as PCSS } from "@synnaxlabs/lyra/css";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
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

const securityZ = z.enum(["none", "tls", "cnsa2"]);
type Security = z.infer<typeof securityZ>;

// The form shows the stored insecure and cnsa2 as one choice.
const FORM_SCHEMA = Session.Core.coreZ
  .pick({ name: true, host: true, port: true })
  .extend({ security: securityZ });

const ZERO_VALUES: z.infer<typeof FORM_SCHEMA> = {
  name: "",
  host: "",
  port: 9090,
  security: "none",
};

const securityOf = ({
  insecure,
  cnsa2,
}: Pick<Session.Core.Core, "insecure" | "cnsa2">): Security =>
  insecure ? "none" : cnsa2 ? "cnsa2" : "tls";

// Fits the longest value, so the row keeps its layout when the value changes.
const SECURITY_WIDTH = "24rem";
const SECURITY_TRIGGER_PROPS = { style: { width: SECURITY_WIDTH } };
// The list has no search, so it needs no room for one and matches the trigger.
const SECURITY_DIALOG_PROPS = { style: { minWidth: 0 } };

// Lyra's Text is a flex box, so a sentence with inline code is a plain paragraph. The
// width fits the tooltip beside the list.
const CNSA2_TOOLTIP = (
  <p
    className={PCSS.cls(
      PCSS.B("text"),
      PCSS.BM("text", "small"),
      PCSS.M("color", "11"),
    )}
    style={{ maxWidth: "50rem" }}
  >
    Uses only CNSA 2.0 algorithms: ML-KEM-1024 and AES-256. The Core must start with{" "}
    <code
      className={PCSS.cls(
        PCSS.B("text"),
        PCSS.BM("text", "small"),
        PCSS.BM("text", "code"),
      )}
      style={{ whiteSpace: "nowrap" }}
    >
      --key-exchange=cnsa2
    </code>
    .
  </p>
);

/**
 * Only the desktop Console has the proxy that offers the CNSA 2.0 algorithms. In a
 * browser, a Core that already uses them keeps the value, so a save does not drop it.
 */
const SecurityField = (): ReactElement => {
  const security = Form.useFieldValue(path.security);
  const cnsa2 = Session.Runtime.ENGINE === "tauri" || security === "cnsa2";
  return (
    <Form.Field<Security> path={path.security} label="Security">
      {(p) => (
        <Select.Simple<Security>
          resourceName="security"
          searchHidden
          triggerProps={SECURITY_TRIGGER_PROPS}
          dialogProps={SECURITY_DIALOG_PROPS}
          {...p}
        >
          <Select.Item itemKey="none">None</Select.Item>
          <Select.Item itemKey="tls">TLS</Select.Item>
          {cnsa2 && (
            <Select.Item
              itemKey="cnsa2"
              tooltip={CNSA2_TOOLTIP}
              tooltipLocation="right"
            >
              TLS (CNSA 2.0)
            </Select.Item>
          )}
        </Select.Simple>
      )}
    </Form.Field>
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
            security: securityOf(existing),
          }
        : { ...ZERO_VALUES },
  });

  // A record is an address-book entry: reachability is proven later at login, so a
  // save must not wait on (or be gated by) a live connectivity check.
  const handleSubmit = (): void => {
    if (!methods.validate()) return;
    const { security, ...address } = methods.value();
    const data = {
      ...address,
      insecure: security === "none",
      cnsa2: security === "cnsa2",
    };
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
            <SecurityField />
          </Flex.Box>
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
