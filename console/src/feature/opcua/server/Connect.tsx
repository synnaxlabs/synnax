// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/device/Connect.css";

import {
  type certificate,
  type opcua,
  type secret,
  status,
  type Synnax,
  TimeSpan,
} from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Flux } from "@synnaxlabs/pluto";
import { deep, verbs } from "@synnaxlabs/x";
import { useState } from "react";

import { NETWORK as DEVICE_NETWORK } from "@/feature/opcua/device/network";
import {
  type CertificateInfo,
  TEST_CONNECTION_COMMAND_TYPE,
  testConnectionResponseZ,
} from "@/feature/opcua/device/scan";
import { sendScanCommand } from "@/feature/opcua/device/scanCommand";
import { INTEGRATION_KEY } from "@/feature/opcua/device/types";
import {
  type FormQuery,
  type formSchema,
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/opcua/server/form";
import { Security } from "@/feature/opcua/server/Security";
import { Analytics } from "@/platform/analytics";
import { Certificate } from "@/platform/certificate";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";

const path = deep.path<FormValues>();

const CLIENT_CERTIFICATE = deep.variant(
  path.connection.security,
  "mode",
  "sign",
).clientCertificate;
const TRUST = deep.variant(path.connection.security, "mode", "sign").serverTrust;
const PINNED = deep.variant(TRUST, "type", "pinned").certificate;
const REQUIRED = { variant: "error", message: "Certificate is required" } as const;
const USERNAME = deep.variant(path.connection.auth, "type", "username");
const CERTIFICATE_LOGIN = deep.variant(path.connection.auth, "type", "certificate");

type FormParams = Flux.FormBeforeSaveParams<FormQuery, typeof formSchema>;

interface GrantItems {
  secrets: secret.Key[];
  certificates: certificate.Key[];
}

const addCertificate = async (
  client: Synnax,
  key: certificate.Key,
  items: GrantItems,
): Promise<void> => {
  const c = await client.certificates.retrieve(key);
  if (c.source === "file") items.certificates.push(c.key);
  else if (c.privateKey == null)
    throw new Error(`Certificate ${c.name} has no private key.`);
  else items.secrets.push(c.privateKey);
};

/**
 * @returns the secrets and certificates that the Driver reads to connect: the password,
 * the login certificate, and the client certificate of a secured connection.
 */
const retrieveGrantItems = async (
  client: Synnax,
  { auth, security }: opcua.server.Connection,
): Promise<GrantItems> => {
  const items: GrantItems = { secrets: [], certificates: [] };
  if (auth.type === "username" && auth.password != null)
    items.secrets.push(auth.password);
  if (auth.type === "certificate")
    await addCertificate(client, auth.certificate, items);
  if (security.mode !== "none" && security.clientCertificate != null)
    await addCertificate(client, security.clientCertificate, items);
  return items;
};

const MARGIN = TimeSpan.seconds(2);

/** The Driver may wait the client timeout once to connect and once for the request. */
const commandTimeout = ({ clientTimeout }: opcua.server.Connection): TimeSpan =>
  new TimeSpan(clientTimeout).mult(2).add(MARGIN);

// The secret and certificate fields hold an empty key for none. An empty password is
// no password, and an empty saved client or pinned certificate is one the user has not
// picked.
const checkEmptyKeys = (params: FormParams): boolean => {
  const { get, set, setStatus, validate } = params;
  const auth = get(path.connection.auth).value;
  if (auth.type === "username" && auth.password === "")
    set(path.connection.auth, { type: "username", username: auth.username });
  const security = get(path.connection.security).value;
  if (security.mode === "none") return true;
  const { clientCertificate, serverTrust } = security;
  const clientEmpty = clientCertificate === "";
  const pinnedEmpty = serverTrust.type === "pinned" && serverTrust.certificate === "";
  if (!clientEmpty && !pinnedEmpty) return true;
  validate();
  if (clientEmpty) setStatus(CLIENT_CERTIFICATE, REQUIRED);
  if (pinnedEmpty) setStatus(PINNED, REQUIRED);
  Form.focusFirstError(params);
  return false;
};

interface TrustParams {
  /** The name of the new certificate. */
  name: string;
  /** The certificate that the server offered, as PEM. */
  pem: string;
}

/**
 * Saves the certificate that the server offered as a new stored certificate, so the
 * certificate that a stored server pins stays as it is until a save passes its test.
 * The form deletes the new certificate when that save fails, and deletes the old pin
 * once the save passes and nothing else uses it.
 */
const { useUpdate: useTrust } = Flux.createUpdate<TrustParams, certificate.Certificate>(
  {
    name: "server certificate",
    verbs: verbs.SAVE,
    update: async ({ client, data: { name, pem } }) =>
      await client.certificates.set({ name, source: "stored", pem }),
  },
);

/** @returns the certificate that the stored server pins, or null for none. */
const retrievePin = async (
  client: Synnax,
  key: opcua.server.Key,
): Promise<certificate.Key | null> => {
  const { security } = (await client.opcua.servers.retrieve({ key })).connection;
  if (security.mode === "none" || security.serverTrust.type !== "pinned") return null;
  return security.serverTrust.certificate;
};

/** Deletes the certificate when nothing uses it. */
const deleteUnused = async (client: Synnax, key: certificate.Key): Promise<void> => {
  const { uses } = await client.certificates.retrieve({ key, includeUses: true });
  if (uses == null || uses.length === 0) await client.certificates.delete(key);
};

/** A failed test that the certificate fields explain. */
interface Failure {
  /** The connection that the test failed for. */
  connection: opcua.server.Connection;
  /** The certificate that the server presented. */
  offer?: CertificateInfo;
  /** Why the server rejected the client certificate. */
  rejection?: string;
}

/** The connect form of a typed OPC UA server. */
const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps) => {
  const { capture } = Analytics.use();
  const [failure, setFailure] = useState<Failure | null>(null);

  const testConnection = async ({ client, get }: FormParams): Promise<boolean> => {
    setFailure(null);
    const connection = get(path.connection).value;
    const rack = get(path.rack).value;
    const res = await sendScanCommand(client, rack, {
      type: TEST_CONNECTION_COMMAND_TYPE,
      timeout: commandTimeout(connection),
      args: { serverConnection: connection },
      ...(await retrieveGrantItems(client, connection)),
    });
    if (res.variant !== "error") {
      if (
        get(path.rack).value !== rack ||
        !deep.equal(get(path.connection).value, connection)
      )
        throw new Error(
          "The connection changed during the test. Connect again to test it.",
        );
      return true;
    }
    const reply = testConnectionResponseZ.safeParse(res.details?.data);
    if (reply.success && reply.data.serverCertificate != null)
      setFailure({ connection, offer: reply.data.serverCertificate });
    else if (reply.success && reply.data.clientCertificateRejected === true)
      setFailure({ connection, rejection: res.description });
    else throw status.toError(res);
    // The certificate fields show the details, so the footer keeps only the message.
    throw status.toError({ ...res, description: "" });
  };

  const query: FormQuery | null = deviceKey == null ? null : { key: deviceKey };
  const {
    form,
    save,
    saveAsync,
    status: stat,
    variant,
  } = useForm({
    query,
    initialValues: { ...ZERO_FORM_VALUES, rack: defaultRack ?? 0 },
    beforeValidate: checkEmptyKeys,
    beforeSave: testConnection,
    afterSave: ({ get }) => {
      if (deviceKey == null) capture("device_connected", { integration: "opcua" });
      close(get(path.key).value);
    },
  });
  const rack = Form.useFieldValue(path.rack, { ctx: form });
  const { update: trust } = useTrust({
    afterSuccess: async ({ client, data }) => {
      const prev = form.get(TRUST).value;
      const stored = deviceKey == null ? null : await retrievePin(client, deviceKey);
      form.set(TRUST, { type: "pinned", certificate: data.key });
      if (!(await saveAsync())) {
        form.set(TRUST, prev);
        await client.certificates.delete(data.key);
        return;
      }
      if (stored != null) await deleteUnused(client, stored);
    },
  });
  const handleTrust = ({ pem }: CertificateInfo) => {
    // The offer goes away, so a second click cannot save a second certificate.
    setFailure(null);
    trust({ name: `${form.get(path.name).value} server certificate`, pem });
  };
  const connection = Form.useFieldValue(path.connection, { ctx: form });
  // A failure shows only while the connection is the one that the test failed for.
  const shown =
    failure != null && deep.equal(failure.connection, connection) ? failure : null;
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "OPC UA",
    rack,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.OPCUA />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            padHelpText={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <Form.TextField
                path={path.connection.endpoint}
                label="Endpoint"
                padHelpText={false}
                inputProps={ENDPOINT_INPUT_PROPS}
              />
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
              <Form.Field path={path.connection.auth} label="Login" padHelpText={false}>
                {renderAuth}
              </Form.Field>
            </Form.Section>
            <Form.Section title="Security">
              <Security
                offer={shown?.offer ?? null}
                onTrust={handleTrust}
                rejection={shown?.rejection ?? null}
              />
            </Form.Section>
            <Form.Section title="Advanced">
              <Flex.Box x>
                <TimeoutField
                  path={path.connection.clientTimeout}
                  label="Request timeout"
                  lower={TimeSpan.milliseconds(100)}
                />
                <TimeoutField
                  path={path.connection.sessionTimeout}
                  label="Session timeout"
                  lower={TimeSpan.SECOND}
                />
                <TimeoutField
                  path={path.connection.secureChannelLifetime}
                  label="Channel lifetime"
                  lower={TimeSpan.SECOND}
                />
              </Flex.Box>
            </Form.Section>
          </Form.Sections>
        </Form.Form>
      </Modal.Body>
      <PlatformDevice.ConnectFooter
        reason={reason}
        variant={variant}
        message={stat.description}
        onConnect={() => save()}
        onCancel={() => close()}
        onBack={onBack}
      />
    </PlatformDevice.ConnectFrame>
  );
};

/** The connect form of a typed OPC UA server. */
export const NETWORK: PlatformDevice.Network = { ...DEVICE_NETWORK, Connect };

/** Opens the connect form of a new typed OPC UA server, or of the one with the key. */
export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  INTEGRATION_KEY,
);

type AuthType = opcua.server.Auth["type"];

const AUTH_DEFAULTS: Record<AuthType, opcua.server.Auth> = {
  anonymous: { type: "anonymous" },
  username: { type: "username", username: "" },
  certificate: { type: "certificate", certificate: "" },
};

/** Picks how the Driver logs in, with the fields of that login beside it. */
const AuthField = ({ value, onChange }: Input.Control<opcua.server.Auth>) => {
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  return (
    <>
      <Select.Buttons<AuthType>
        value={value.type}
        onChange={(type: AuthType) => onChange(AUTH_DEFAULTS[type])}
      >
        <Select.Item<AuthType> itemKey="anonymous">Anonymous</Select.Item>
        <Select.Item<AuthType> itemKey="username">User name</Select.Item>
        <Select.Item<AuthType> itemKey="certificate">Certificate</Select.Item>
      </Select.Buttons>
      {value.type === "username" && (
        <div className={CSS.BE("opc-connect", "login")}>
          <Form.TextField
            path={USERNAME.username}
            showLabel={false}
            padHelpText={false}
            inputProps={USERNAME_INPUT_PROPS}
          />
          <Secret.Field
            path={deep.present(USERNAME.password)}
            label="Password"
            defaultName={`${name} password`}
            rack={rack}
            padHelpText={false}
            allowNone
          />
        </div>
      )}
      {value.type === "certificate" && (
        <Certificate.Field
          path={CERTIFICATE_LOGIN.certificate}
          label="User certificate"
          defaultName={`${name} user certificate`}
          rack={rack}
          padHelpText={false}
          privateKeyRequired
        />
      )}
    </>
  );
};

const renderAuth = Component.renderProp(AuthField);

interface TimeoutFieldProps {
  path: deep.Target<number>;
  label: string;
  /** The shortest timeout that the Core accepts. */
  lower: TimeSpan;
}

/** Stores nanoseconds, and reads a number typed alone as seconds. */
const TimeoutField = ({ path: fieldPath, label, lower }: TimeoutFieldProps) => {
  const check = (span: TimeSpan): string | null =>
    span.lessThan(lower) ? `${label} must be ${lower.toString()} or more` : null;
  return (
    <Form.Field<number> path={fieldPath} label={label} padHelpText={false}>
      {({ value, onChange, ...rest }) => (
        <Input.TimeSpan
          {...rest}
          inline
          unit={TimeSpan.SECOND}
          precision={TimeSpan.NANOSECOND}
          value={value}
          onChange={onChange}
          check={check}
        />
      )}
    </Form.Field>
  );
};

const HEADER = ["Device", "Connect", "OPC UA server"];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  placeholder: "Server name",
  "aria-label": "Name",
} as const;

const ENDPOINT_INPUT_PROPS = {
  placeholder: "opc.tcp://localhost:4840",
  autoFocus: true,
} as const;

const USERNAME_INPUT_PROPS = { placeholder: "User name", "aria-label": "User name" };
