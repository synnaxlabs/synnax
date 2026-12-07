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
  type device,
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
import { Device as PDevice, Flux } from "@synnaxlabs/pluto";
import { deep, primitive, verbs } from "@synnaxlabs/x";
import { useState } from "react";

import {
  DriverCertificate,
  ServerCertificate,
} from "@/feature/opcua/device/Certificate";
import { commandTimeout } from "@/feature/opcua/device/commandTimeout";
import { Endpoints } from "@/feature/opcua/device/Endpoints";
import {
  type CertificateInfo,
  TEST_CONNECTION_COMMAND_TYPE,
  testConnectionResponseZ,
} from "@/feature/opcua/device/scan";
import { sendScanCommand } from "@/feature/opcua/device/scanCommand";
import {
  SelectSecurityMode,
  type SelectSecurityModeProps,
} from "@/feature/opcua/device/SelectSecurityMode";
import { SelectSecurityPolicy } from "@/feature/opcua/device/SelectSecurityPolicy";
import {
  BASIC128_RSA15_SECURITY_POLICY,
  BASIC256_SECURITY_POLICY,
  BASIC256_SHA256_SECURITY_POLICY,
  type ConnectionConfig,
  type Device,
  INTEGRATION_KEY,
  NO_SECURITY_MODE,
  NO_SECURITY_POLICY,
  SCHEMAS,
  type SecurityMode,
  type SecurityPolicy,
  ZERO_PROPERTIES,
} from "@/feature/opcua/device/types";
import { Analytics } from "@/platform/analytics";
import { Certificate } from "@/platform/certificate";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";

const path = deep.path<Device>();

const DEFAULT_NAME = "OPC UA server";

const INITIAL_VALUES: Device = {
  key: "",
  name: DEFAULT_NAME,
  make: "opc",
  model: "OPC UA server",
  location: "",
  properties: ZERO_PROPERTIES,
  rack: 0,
  configured: true,
};

const useForm = PDevice.createForm(SCHEMAS, INITIAL_VALUES);

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<
  PDevice.RetrieveQuery,
  PDevice.FormSchema<typeof SCHEMAS>
>) => set(path.location, get(path.properties.connection.endpoint).value);

type ClientCertificateSource = "driver" | "certificate";

interface GrantItems {
  secrets: secret.Key[];
  certificates: certificate.Key[];
}

/**
 * @returns the secrets and certificates that the Driver reads to connect: the password,
 * and the client certificate as a file or the secret that holds its private key. An
 * unsecured connection presents no client certificate.
 */
const retrieveGrantItems = async (
  client: Synnax,
  { password, clientCertificate, securityPolicy }: ConnectionConfig,
): Promise<GrantItems> => {
  const secrets = primitive.isZero(password) ? [] : [password];
  if (primitive.isZero(clientCertificate) || securityPolicy === NO_SECURITY_POLICY)
    return { secrets, certificates: [] };
  const c = await client.certificates.retrieve(clientCertificate);
  if (c.source === "file") return { secrets, certificates: [c.key] };
  if (c.privateKey == null)
    throw new Error(`Certificate ${c.name} has no private key.`);
  return { secrets: [...secrets, c.privateKey], certificates: [] };
};

interface TrustParams {
  /** The device, empty for a device not yet saved. */
  device: device.Key;
  /** The current server certificate of the device, empty for none. */
  current: certificate.Key;
  /** The name of a new certificate. */
  name: string;
  /** The certificate that the server offered, as PEM. */
  pem: string;
}

/**
 * Saves the certificate that the server offered and resolves to its key. It replaces
 * the PEM of the current certificate when that certificate is stored, has no private
 * key, and no other record uses it. Otherwise it creates a new certificate.
 */
const { useUpdate: useTrust } = Flux.createUpdate<TrustParams, certificate.Key>({
  name: "server certificate",
  verbs: verbs.SAVE,
  update: async ({ client, data: { device: key, current, name, pem } }) => {
    if (!primitive.isZero(current)) {
      const c = await client.certificates.retrieve({
        key: current,
        includeUses: true,
      });
      const onlyThisDevice = (c.uses ?? []).every(
        (id) => id.type === "device" && id.key === key,
      );
      if (c.source === "stored" && c.privateKey == null && onlyThisDevice) {
        await client.certificates.replacePem(c.key, pem);
        return c.key;
      }
    }
    return (await client.certificates.create({ name, source: "stored", pem })).key;
  },
});

const DEPRECATED_SECURITY_POLICIES = new Set<SecurityPolicy>([
  BASIC256_SECURITY_POLICY,
  BASIC128_RSA15_SECURITY_POLICY,
]);

export const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps) => {
  const { capture } = Analytics.use();
  const [serverCertificateOffer, setServerCertificateOffer] =
    useState<CertificateInfo | null>(null);
  const [clientCertificateRejection, setClientCertificateRejection] = useState<
    string | null
  >(null);
  const [clientCertificateSource, setClientCertificateSource] =
    useState<ClientCertificateSource | null>(null);

  const beforeSave = async ({
    client,
    get,
    set,
  }: Flux.FormBeforeSaveParams<
    PDevice.RetrieveQuery,
    PDevice.FormSchema<typeof SCHEMAS>
  >) => {
    setServerCertificateOffer(null);
    setClientCertificateRejection(null);
    const connection = get(path.properties.connection).value;
    const scanStatus = await sendScanCommand(client, get(path.rack).value, {
      type: TEST_CONNECTION_COMMAND_TYPE,
      timeout: commandTimeout(connection),
      args: { connection },
      ...(await retrieveGrantItems(client, connection)),
    });
    if (scanStatus.variant === "error") {
      const reply = testConnectionResponseZ.safeParse(scanStatus.details?.data);
      if (reply.success && reply.data.serverCertificate != null)
        setServerCertificateOffer(reply.data.serverCertificate);
      else if (reply.success && reply.data.clientCertificateRejected === true)
        setClientCertificateRejection(scanStatus.description);
      else throw status.toError(scanStatus);
      // The certificate fields show the details, so the footer keeps only the message.
      throw status.toError({ ...scanStatus, description: "" });
    }
    // Since we just scanned successfully, we create a default healthy status for the
    // device that can then be overwritten by the scanner if we lose connection.
    const devStatus: device.Status = status.create<typeof device.statusDetailsZ>({
      name: get(path.name).value,
      message: "Server connected",
      variant: "success",
      details: {
        rack: get(path.rack).value,
        connected: true,
      },
    });
    set(path.status, devStatus, { notifyOnChange: false, markTouched: false });
    return true;
  };

  const {
    form,
    save,
    status: stat,
    variant,
  } = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...INITIAL_VALUES, rack: defaultRack ?? 0 },
    beforeValidate,
    beforeSave,
    afterSave: ({ get }) => {
      if (deviceKey == null) capture("device_connected", { integration: "opcua" });
      close(get(path.key).value);
    },
  });
  const rackKey = Form.useFieldValue(path.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "OPC UA",
    rack: rackKey,
  });

  const { get: getField, set: setField } = form;
  const hasSecurity =
    Form.useFieldValue(path.properties.connection.securityMode, { ctx: form }) !=
    NO_SECURITY_MODE;
  const clientCertificate = Form.useFieldValue(
    path.properties.connection.clientCertificate,
    { ctx: form },
  );
  const serverCertificate = Form.useFieldValue(
    path.properties.connection.serverCertificate,
    { ctx: form },
  );
  const serverCertificateTrusted = !primitive.isZero(serverCertificate);
  // An empty client certificate selects the Driver certificate, so a device that names
  // one has chosen it until the user picks again.
  const source =
    clientCertificateSource ??
    (primitive.isZero(clientCertificate) ? "driver" : "certificate");

  const handleSourceChange = (next: ClientCertificateSource) => {
    setClientCertificateSource(next);
    setClientCertificateRejection(null);
    if (next === "driver") setField(path.properties.connection.clientCertificate, "");
  };

  const handleEndpointSelect = (mode: SecurityMode, policy: SecurityPolicy) => {
    setField(path.properties.connection.securityMode, mode);
    setField(path.properties.connection.securityPolicy, policy);
  };

  const { update: trust } = useTrust({
    afterSuccess: ({ data }) => {
      setField(path.properties.connection.serverCertificate, data);
      save();
    },
  });
  const handleTrust = (offer: CertificateInfo) =>
    trust({
      device: getField(path.key).value,
      current: serverCertificate,
      name: `${getField(path.name).value || DEFAULT_NAME} server certificate`,
      pem: offer.pem,
    });

  const renderSecurityMode = ({
    onChange,
    ...rest
  }: SelectSecurityModeProps & { onChange: (v: SecurityMode) => void }) => {
    const handleChange = (mode: SecurityMode) => {
      onChange(mode);
      const policyPath = path.properties.connection.securityPolicy;
      // Security mode None pairs only with policy None, and every other mode with a
      // policy other than None.
      if (mode === NO_SECURITY_MODE) setField(policyPath, NO_SECURITY_POLICY);
      else if (getField(policyPath).value === NO_SECURITY_POLICY)
        setField(policyPath, BASIC256_SHA256_SECURITY_POLICY);
    };
    return (
      <Flex.Box x justify="between" align="start" grow>
        <SelectSecurityMode {...rest} onChange={handleChange} />
        <Endpoints rack={rackKey} onSelect={handleEndpointSelect} />
      </Flex.Box>
    );
  };

  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Logo.OPCUA />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large">
        <Form.Form<PDevice.FormSchema<typeof SCHEMAS>> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            padHelpText={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <Form.TextField
                path={path.properties.connection.endpoint}
                label="Endpoint"
                padHelpText={false}
                inputProps={ENDPOINT_INPUT_PROPS}
              />
              <PlatformDevice.RackField integration={INTEGRATION_KEY} />
              <Form.Field
                path={path.properties.connection.username}
                label="Username"
                padHelpText={false}
              >
                {renderLogin}
              </Form.Field>
            </Form.Section>
            <Form.Section title="Security">
              <Form.Field
                path={path.properties.connection.securityMode}
                label="Mode"
                padHelpText={false}
              >
                {renderSecurityMode}
              </Form.Field>
              {hasSecurity && (
                <Form.Field
                  path={path.properties.connection.securityPolicy}
                  label="Policy"
                  padHelpText={false}
                >
                  {renderSecurityPolicy}
                </Form.Field>
              )}
              {hasSecurity && (
                <>
                  <Input.Item
                    label="Client certificate"
                    status={clientCertificateRejection == null ? undefined : "error"}
                    helpText={clientCertificateRejection ?? undefined}
                  >
                    <Flex.Box y gap={2}>
                      <Select.Buttons<ClientCertificateSource>
                        value={source}
                        onChange={handleSourceChange}
                      >
                        <Select.Item<ClientCertificateSource> itemKey="driver">
                          Driver certificate
                        </Select.Item>
                        <Select.Item<ClientCertificateSource> itemKey="certificate">
                          Saved certificate
                        </Select.Item>
                      </Select.Buttons>
                      {source === "driver" && <DriverCertificate rack={rackKey} />}
                    </Flex.Box>
                  </Input.Item>
                  {source === "certificate" && (
                    <DeviceCertificateField
                      path={path.properties.connection.clientCertificate}
                      label="Certificate"
                      role="client certificate"
                      padHelpText={false}
                      privateKeyRequired
                    />
                  )}
                  <DeviceCertificateField
                    path={path.properties.connection.serverCertificate}
                    label="Server certificate"
                    role="server certificate"
                    padHelpText={false}
                    allowNone
                  />
                  {(serverCertificateOffer != null || !serverCertificateTrusted) && (
                    <Form.Aligned>
                      <ServerCertificate
                        trusted={serverCertificateTrusted}
                        offer={serverCertificateOffer}
                        onTrust={handleTrust}
                      />
                    </Form.Aligned>
                  )}
                  <ValidationField />
                </>
              )}
            </Form.Section>
            <Form.Section title="Advanced">
              <Flex.Box x>
                <Form.TimeSpanField
                  path={path.properties.connection.clientTimeoutMs}
                  label="Request timeout"
                  unit={TimeSpan.MILLISECOND}
                  bounds={TIMING_BOUNDS}
                  padHelpText={false}
                />
                <Form.TimeSpanField
                  path={path.properties.connection.sessionTimeoutMs}
                  label="Session timeout"
                  unit={TimeSpan.MILLISECOND}
                  bounds={TIMING_BOUNDS}
                  padHelpText={false}
                />
                <Form.TimeSpanField
                  path={path.properties.connection.secureChannelLifetimeMs}
                  label="Channel lifetime"
                  unit={TimeSpan.MILLISECOND}
                  bounds={TIMING_BOUNDS}
                  padHelpText={false}
                />
              </Flex.Box>
              <ReadNodeTimeoutField />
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

export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  INTEGRATION_KEY,
);

const SecurityPolicyField = ({ value, onChange }: Input.Control<SecurityPolicy>) => (
  <>
    <SelectSecurityPolicy value={value} onChange={onChange} />
    {DEPRECATED_SECURITY_POLICIES.has(value) && (
      <Input.HelpText variant="warning">
        Use only if the server supports nothing newer.
      </Input.HelpText>
    )}
  </>
);

const renderSecurityPolicy = Component.renderProp(SecurityPolicyField);

/** The username, with the password secret beside it at the same width. */
const LoginField = ({ value, onChange }: Input.Control<string | undefined>) => {
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  return (
    <div className={CSS.BE("opc-connect", "login")}>
      <Input.Text value={value ?? ""} onChange={onChange} placeholder="Anonymous" />
      <Secret.Field
        path={path.properties.connection.password}
        label="Password"
        defaultName={`${name || DEFAULT_NAME} password`}
        rack={rack}
        padHelpText={false}
        allowNone
      />
    </div>
  );
};

const renderLogin = Component.renderProp(LoginField);

interface DeviceCertificateFieldProps extends Omit<
  Certificate.FieldProps,
  "defaultName" | "rack"
> {
  /** What a new certificate is to the device, such as "server certificate". */
  role: string;
}

/** A certificate field whose new certificate starts with the name of the device. */
const DeviceCertificateField = ({ role, ...rest }: DeviceCertificateFieldProps) => {
  const name = Form.useFieldValue(path.name);
  const rack = Form.useFieldValue(path.rack);
  return (
    <Certificate.Field
      {...rest}
      defaultName={`${name || DEFAULT_NAME} ${role}`}
      rack={rack}
    />
  );
};

const VALIDATION_PATH = path.properties.connection.certificateValidationDisabled;

const ValidationField = () => {
  const disabled = Form.useFieldValue(VALIDATION_PATH);
  return (
    <Form.CheckboxField
      path={VALIDATION_PATH}
      label="Validate server certificate"
      inverted
      helpText="Turn off only to troubleshoot. The Driver then accepts any server certificate."
      status={disabled ? "warning" : undefined}
    />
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

const TIMING_BOUNDS = { lower: TimeSpan.MILLISECOND };

const checkReadNodeTimeout = (span: TimeSpan): string | null =>
  span.lessThan(TimeSpan.SECOND) ? "Node read timeout must be 1s or more" : null;

/** Stores nanoseconds, and reads a number typed alone as seconds. */
const ReadNodeTimeoutField = () => (
  <Form.Field<number>
    path={path.properties.connection.readNodeTimeout}
    label="Node read timeout"
    helpText="The longest time to read the details of one node."
  >
    {({ value, onChange, ...p }) => (
      <Input.TimeSpan
        {...p}
        inline
        unit={TimeSpan.SECOND}
        precision={TimeSpan.NANOSECOND}
        value={value}
        onChange={onChange}
        check={checkReadNodeTimeout}
      />
    )}
  </Form.Field>
);
