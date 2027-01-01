// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/core/useConnectModal.css";

import { installation } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useId, useState } from "react";
import * as z from "zod";

import { Address } from "@/platform/address";
import { PlainTextWarning } from "@/platform/core/PlainTextWarning";
import { ProxyReason } from "@/platform/core/ProxyReason";
import { addressOf } from "@/platform/core/token";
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

// The form shows the stored insecure and cnsa2 as one choice. Only the form holds the
// port to the TCP range: older releases stored any positive port, and a stored record
// that fails its schema drops every Core.
const FORM_SCHEMA = Session.Core.coreZ
  .pick({ name: true, host: true })
  .extend({ port: Address.portZ, security: securityZ });

const ZERO_VALUES: z.infer<typeof FORM_SCHEMA> = {
  name: "",
  host: "",
  port: 9090,
  security: "tls",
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

// The width fits the tooltip beside the list.
const CNSA2_TOOLTIP = (
  <Text.Text level="small" color={11} flow style={{ maxWidth: "50rem" }}>
    Uses only CNSA 2.0 algorithms: ML-KEM-1024 and AES-256. The Core must start with{" "}
    <Text.Code>--key-exchange=cnsa2</Text.Code>.
  </Text.Text>
);

interface SecurityFieldProps {
  /** Whether the stored record of the edited Core uses CNSA 2.0. */
  storedCNSA2: boolean;
  /** Why the proxy did not start, if it should have. */
  proxyReason?: Session.Core.TextPart[];
  /** The id of the text that shows proxyReason. */
  proxyReasonID: string;
}

const proxyStatusOf = (security: Security | null): "error" | "warning" =>
  security === "cnsa2" ? "error" : "warning";

interface ProxyStoppedProps {
  id: string;
  reason: Session.Core.TextPart[];
}

/** Says under the row of the security field why CNSA 2.0 cannot connect. */
const ProxyStopped = ({ id, reason }: ProxyStoppedProps): ReactElement => (
  <Input.HelpText
    id={id}
    variant={proxyStatusOf(Form.useFieldValue<Security>(path.security))}
    flow
    className={CSS.BE("connect-core", "proxy-stopped")}
  >
    <ProxyReason parts={reason} />
  </Input.HelpText>
);

/**
 * Only the proxy of the desktop Console offers the CNSA 2.0 algorithms, so the value
 * shows only while the proxy runs, or with the reason it did not start. A Core stored
 * with them keeps the value, so a save does not drop it and the user can pick it again.
 */
const SecurityField = ({
  storedCNSA2,
  proxyReason,
  proxyReasonID,
}: SecurityFieldProps): ReactElement => {
  const security = Form.useFieldValue<Security>(path.security);
  const status = proxyReason == null ? undefined : proxyStatusOf(security);
  const cnsa2 = Session.Runtime.TLS_PROXY != null || proxyReason != null || storedCNSA2;
  return (
    <Form.Field<Security> path={path.security} label="Security" status={status}>
      {(p) => (
        <Select.Simple<Security>
          resourceName="security"
          searchHidden
          triggerProps={{
            ...SECURITY_TRIGGER_PROPS,
            status,
            "aria-describedby": proxyReason == null ? undefined : proxyReasonID,
          }}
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

/** Follows the fields, so the warning shows while the person picks the address. */
const PlainText = (): ReactElement => {
  const host = Form.useFieldValue<string>(path.host);
  const security = Form.useFieldValue<Security>(path.security);
  return <PlainTextWarning host={host ?? ""} insecure={security === "none"} />;
};

interface CertificateProps {
  /** The SHA-256 of the CA certificate that a person accepted for the Core. */
  ca: string;
  onForget: () => void;
}

/** The accepted certificate of a Core, which the Console asks about again once gone. */
const Certificate = ({ ca, onForget }: CertificateProps): ReactElement | null => {
  const security = Form.useFieldValue<Security>(path.security);
  if (security !== "tls") return null;
  return (
    <Flex.Box x align="center" justify="between">
      <Text.Text color={9}>
        Certificate code
        <Text.Code>{installation.certificateCode(ca)}</Text.Code>
      </Text.Text>
      <Button.Button
        variant="outlined"
        size="small"
        onClick={onForget}
        tooltip="Compare the code again at the next login"
      >
        Forget
      </Button.Button>
    </Flex.Box>
  );
};

const Connect = ({ coreKey, close }: Modals.ContentProps<ConnectModalParams, void>) => {
  const dispatch = Session.useDispatch();
  const isEdit = coreKey != null;
  const existing = Session.Core.useSelectState(coreKey);
  const [ca, setCA] = useState(existing?.ca);
  const proxyReason = Session.Core.useProxyReason({ cnsa2: true });
  const proxyReasonID = useId();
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
      ca: security === "tls" ? ca : undefined,
    };
    if (isEdit && existing != null) {
      const { username, password, lastLogin, token } = existing;
      const moved = addressOf(existing) !== addressOf({ ...data, username });
      dispatch(
        Session.Core.set({
          ...data,
          key: coreKey,
          username,
          password,
          lastLogin,
          // a token must never reach an address that did not issue it
          token: moved ? undefined : token,
        }),
      );
    } else dispatch(Session.Core.set({ ...data, username: "", password: "" }));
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
            <Form.Field<number> path={path.port}>
              {(p) => <Address.PortInput {...p} />}
            </Form.Field>
            <SecurityField
              storedCNSA2={isEdit && existing?.cnsa2 === true}
              proxyReason={proxyReason}
              proxyReasonID={proxyReasonID}
            />
          </Flex.Box>
          {proxyReason != null && (
            <ProxyStopped id={proxyReasonID} reason={proxyReason} />
          )}
          <PlainText />
          {ca != null && <Certificate ca={ca} onForget={() => setCA(undefined)} />}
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
