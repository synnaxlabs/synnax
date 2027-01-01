// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type certificate,
  type opcua,
  status,
  type Synnax,
  TimeSpan,
} from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Certificate as PCertificate, Flux } from "@synnaxlabs/pluto";
import { deep, verbs } from "@synnaxlabs/x";

import { NETWORK as DEVICE_NETWORK } from "@/feature/opcua/device/network";
import {
  type CertificateInfo,
  SCAN_TYPE,
  testConnectionResponseZ,
} from "@/feature/opcua/device/scan";
import { INTEGRATION_KEY } from "@/feature/opcua/device/types";
import { commandTimeout, grantSources } from "@/feature/opcua/server/command";
import {
  type FormQuery,
  type formSchema,
  type FormValues,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/opcua/server/form";
import { Security } from "@/feature/opcua/server/Security";
import { Certificate } from "@/platform/certificate";
import { Device } from "@/platform/device";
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

const TIMING_PATHS = [
  path.connection.clientTimeout,
  path.connection.sessionTimeout,
  path.connection.secureChannelLifetime,
];

const summarizeTiming: Form.OptionalSectionProps["summarize"] = (get) => {
  const [request, session, channel] = TIMING_PATHS.map((path) =>
    new TimeSpan(get(path).value).toString(),
  );
  return `${request} request, ${session} session, ${channel} channel`;
};

type FormParams = Flux.FormBeforeSaveParams<FormQuery, typeof formSchema>;

// The certificate fields hold an empty key for none: a saved client or pinned
// certificate that the user has not picked.
const checkEmptyKeys = (params: FormParams): boolean => {
  const { get, setStatus, validate } = params;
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
 * The form deletes the new certificate when that save fails, and keeps the old pin.
 */
const { useUpdate: useTrust } = Flux.createUpdate<TrustParams, certificate.Certificate>(
  {
    name: "server certificate",
    verbs: verbs.SAVE,
    update: async ({ client, data: { name, pem } }) =>
      await client.certificates.create(
        { name, source: "stored", pem },
        { renameIfTaken: true },
      ),
  },
);

/** Why a certificate made a test fail. The certificate fields show the details. */
interface CertificateProblem {
  /** The certificate that the server presented, which the Driver does not trust. */
  offer?: CertificateInfo;
  /** Why the server rejected the client certificate. */
  rejection?: string;
}

class CertificateError extends Error implements status.Custom {
  readonly problem: CertificateProblem;

  constructor(message: string, problem: CertificateProblem) {
    super(message);
    this.problem = problem;
  }

  // The Security section explains the problem, so the message needs no description.
  toStatus() {
    return { message: this.message, description: "" };
  }
}

const test = async (
  client: Synnax,
  { rack, connection }: FormValues,
): Promise<void> => {
  const res = await Device.sendScanCommand(
    client,
    { type: SCAN_TYPE, rack },
    {
      type: Device.TEST_CONNECTION_COMMAND_TYPE,
      timeout: commandTimeout(connection),
      args: { serverConnection: connection },
      sources: grantSources(connection),
    },
  );
  if (res.variant !== "error") return;
  const { data } = testConnectionResponseZ.safeParse(res.details?.data);
  if (data?.serverCertificate != null)
    throw new CertificateError(res.message, { offer: data.serverCertificate });
  if (data?.clientCertificateRejected === true)
    throw new CertificateError(res.message, { rejection: res.description });
  throw status.toError(res);
};

const useConnectForm = Device.createUseConnectForm({
  useForm,
  integration: INTEGRATION_KEY,
  name: "OPC UA",
  // The events of earlier releases hold this key.
  analyticsKey: "opcua",
  initialValues: ZERO_FORM_VALUES,
  beforeValidate: checkEmptyKeys,
  test,
});

const Connect = (props: Device.ConnectProps) => {
  const result = useConnectForm(props);
  const { form, error, connectWith } = result;
  const { update: remove } = PCertificate.useDelete();
  const trustCertificate = async (certificate: certificate.Key): Promise<boolean> =>
    await connectWith(TRUST, { type: "pinned", certificate, unconfirmed: false });
  const { update: trust, variant: trustVariant } = useTrust({
    afterSuccess: async ({ data }) => {
      if (!(await trustCertificate(data.key))) remove(data.key);
    },
  });
  const handleConfirm = () => {
    const { value } = form.get(TRUST);
    if (value.type === "pinned") void trustCertificate(value.certificate);
  };
  const handleTrust = ({ pem }: CertificateInfo) =>
    trust({ name: `${form.get(path.name).value} server certificate`.trim(), pem });
  const problem = error instanceof CertificateError ? error.problem : null;
  // The offer goes away on a click, so a second one cannot save a second certificate.
  const offer = trustVariant === "loading" ? null : (problem?.offer ?? null);
  return (
    <Device.ConnectForm<typeof formSchema>
      fullHeight={Device.CONNECT_FULL_HEIGHT}
      {...result}
      icon={<Icon.Logo.OPCUA />}
      title={DEVICE_NETWORK.title}
      namePlaceholder="Server name"
      onCancel={() => props.close()}
      onBack={props.onBack}
    >
      <Form.Section title="Connection">
        <Device.RackField integration={INTEGRATION_KEY} />
        <Form.TextField
          path={path.connection.endpoint}
          label="Endpoint"
          padHelpText={false}
        />
      </Form.Section>
      <Form.Section title="Security">
        <AuthFields />
        <Security
          offer={offer}
          onTrust={handleTrust}
          onConfirm={handleConfirm}
          rejection={problem?.rejection ?? null}
        />
      </Form.Section>
      <Form.OptionalSection
        title="Timing"
        paths={TIMING_PATHS}
        summarize={summarizeTiming}
        defaults={ZERO_FORM_VALUES}
      >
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
      </Form.OptionalSection>
    </Device.ConnectForm>
  );
};

export const NETWORK: Device.Network = { ...DEVICE_NETWORK, Connect };

/** Opens the connect form of a new typed OPC UA server, or of the one with the key. */
export const useConnectModal = Device.createConnectModal(Connect, INTEGRATION_KEY);

type AuthType = opcua.server.Auth["type"];

const AUTH_DEFAULTS: Record<AuthType, opcua.server.Auth> = {
  anonymous: { type: "anonymous" },
  username: { type: "username", username: "" },
  certificate: { type: "certificate", certificate: "" },
};

/** Picks how the Driver logs in, with the fields of that login under it. */
const AuthFields = () => {
  const name = Form.useFieldValue(path.name) || DEVICE_NETWORK.title;
  const rack = Form.useFieldValue(path.rack);
  const type = Form.useFieldValue(path.connection.auth.type);
  return (
    <>
      <Form.Field
        path={path.connection.auth}
        label="Authentication"
        padHelpText={false}
      >
        {({ value, onChange }) => (
          <Select.Buttons<AuthType>
            value={value.type}
            onChange={(type: AuthType) => onChange(AUTH_DEFAULTS[type])}
          >
            <Select.Item<AuthType> itemKey="anonymous">None</Select.Item>
            <Select.Item<AuthType> itemKey="username">Username</Select.Item>
            <Select.Item<AuthType> itemKey="certificate">Certificate</Select.Item>
          </Select.Buttons>
        )}
      </Form.Field>
      {type === "username" && (
        <Secret.LoginField
          username={USERNAME.username}
          password={USERNAME.password}
          name={name}
          rack={rack}
          allowNone
        />
      )}
      {type === "certificate" && (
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
