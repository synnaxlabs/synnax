// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, status, tls } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, errors, primitive, sleep, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { Address } from "@/platform/address";
import { Core } from "@/platform/core";
import {
  connect,
  DEFAULT_PORT,
  findKnown,
  formZ,
  type LoginType,
  NO_RACK,
  retrieveReachParams,
  type Values,
  ZERO_LOGINS,
} from "@/platform/core-link/connection";
import { NameError, ROLE_HERE, ROLE_THERE } from "@/platform/core-link/pair";
import { Device } from "@/platform/device";
import { Modals } from "@/platform/modals";
import { Secret } from "@/platform/secret";
import { TLS } from "@/platform/tls";
import { Session } from "@/session";

const path = deep.path<Values>();
const passwordPath = deep.variant(path.login, "type", "password");
const apiKeyPath = deep.variant(path.login, "type", "api_key");

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  "aria-label": "Name",
  placeholder: "Core name",
  autoFocus: true,
} as const;

const NAMES_THERE = "The other Core has no name yet. It gets this one.";

const PASSWORD_INPUT_PROPS: Partial<Input.TextProps> = { type: "password" };

const ADDRESS_DEBOUNCE = TimeSpan.milliseconds(300);

const PLAINTEXT: tls.Transport = { type: "plaintext" };
const VERIFIED: tls.Transport = {
  type: "tls",
  serverTrust: { type: "system_roots" },
};

/** Whether this Console holds a login for a Core that it knows. */
const useHasSavedLogin = (known?: Session.Core.Core): boolean => {
  const [saved, setSaved] = useState<Session.Core.Core>();
  useEffect(() => {
    if (known == null) return;
    let stale = false;
    Core.retrieveSavedParams(known).then(
      (params) => {
        if (!stale) setSaved(params == null ? undefined : known);
      },
      (e: unknown) => {
        console.error("failed to read the saved login of a Core", e);
      },
    );
    return () => {
      stale = true;
    };
  }, [known]);
  return known != null && saved === known;
};

const useThereName = (): string => {
  const name = Form.useFieldValue(path.name).trim();
  return name === "" ? "the other Core" : name;
};

/** Says which user the dialog makes, by name once the person typed it. */
const describeUser = (name: string, on: string, role: string): string => {
  const who = name.trim() === "" ? "a user" : `the user ${name.trim()}`;
  return `Makes ${who} ${on} with the built-in role ${role}.`;
};

interface LoginFieldsProps {
  /** Whether this Console holds a login for the other Core. */
  isSaved: boolean;
}

const LoginFields = ({ isSaved }: LoginFieldsProps): ReactElement => {
  const { get, set } = Form.useContext();
  const type = Form.useFieldValue(path.login.type);
  const hereName = Form.useFieldValue(path.hereName);
  const thereName = useThereName();
  const [picked, setPicked] = useState(false);
  useEffect(() => {
    if (isSaved) {
      // A login that the person typed stays.
      if (!picked && deep.equal(get(path.login).value, ZERO_LOGINS.password))
        set(path.login, ZERO_LOGINS.saved);
    } else if (type === "saved") set(path.login, ZERO_LOGINS.password);
  }, [isSaved, picked, type, get, set]);
  const handleType = (next: LoginType) => {
    setPicked(true);
    if (next !== type) set(path.login, ZERO_LOGINS[next]);
  };
  return (
    <>
      <Input.Item label="Authentication" padHelpText={false}>
        <Select.Buttons<LoginType> value={type} onChange={handleType}>
          {isSaved && <Select.Item itemKey="saved">This login</Select.Item>}
          <Select.Item itemKey="password">Password</Select.Item>
          <Select.Item itemKey="api_key">API key</Select.Item>
        </Select.Buttons>
      </Input.Item>
      {type === "password" && (
        <Secret.LoginRow username={passwordPath.username}>
          <Form.TextField
            path={passwordPath.password}
            padHelpText={false}
            inputProps={PASSWORD_INPUT_PROPS}
          />
        </Secret.LoginRow>
      )}
      {type === "api_key" && (
        <Secret.Field
          path={apiKeyPath.secret}
          label="API key"
          defaultName={`${thereName} API key`}
          rack={NO_RACK}
          padHelpText={false}
          required
        />
      )}
      <Form.Aligned>
        <Text.Text level="small" color={9}>
          {type === "api_key"
            ? `This Core can do on ${thereName} what the user of the API key can.`
            : `${describeUser(hereName, `on ${thereName}`, ROLE_THERE.name)} It can change data and setup there, update and restart that Core, and read its log. It cannot change its users, roles, links, or license.`}
        </Text.Text>
      </Form.Aligned>
    </>
  );
};

interface HereSectionProps {
  /** Whether this Core has no name yet, so the person gives it one. */
  asksName: boolean;
}

const HereSection = ({ asksName }: HereSectionProps): ReactElement | null => {
  const type = Form.useFieldValue(path.login.type);
  const name = Form.useFieldValue(path.name);
  const isPaired = type !== "api_key";
  if (!asksName && !isPaired) return null;
  return (
    <Form.Section title="This Core">
      {asksName && (
        <Form.TextField path={path.hereName} label="Name" padHelpText={false} />
      )}
      {isPaired && (
        <Form.CheckboxField
          path={path.viewable}
          label="Remote viewing"
          padHelpText={false}
          helpText={describeUser(name, "here", ROLE_HERE.name)}
        />
      )}
    </Form.Section>
  );
};

/**
 * Whether the Core at the address answers that it has no name. It is false until the
 * person stops typing the address and that Core answers.
 */
const useIsThereNameless = (
  { address, transport }: Pick<Values, "address" | "transport">,
  known?: Session.Core.Core,
): boolean => {
  const client = Synnax.use();
  const target = useMemoDeepEqual(
    address.host.trim() === "" ? null : { address, transport, known },
  );
  const [reach, setReach] = useState<Session.Core.ReachParams | null>(null);
  useAsyncEffect(
    async (signal) => {
      if (signal.aborted) return;
      setReach(null);
      if (client == null || target == null) return;
      await sleep.sleep(ADDRESS_DEBOUNCE);
      if (signal.aborted) return;
      const params = await retrieveReachParams(client, target, target.known);
      if (!signal.aborted) setReach(params);
    },
    [client, target],
  );
  const checked = Synnax.useCheckConnection(reach);
  return checked?.variant === "success" && primitive.isZero(checked.details.coreName);
};

const TransportFields = (): ReactElement => {
  const name = useThereName();
  return <TLS.EncryptionField path={path.transport} rack={NO_RACK} name={name} />;
};

const Create = ({
  close,
}: Modals.ContentProps<Record<never, never>, link.Key>): ReactElement => {
  const client = Synnax.use();
  const { coreName } = Synnax.useConnectionStatus().details;
  const cores = Session.Core.useSelectMany();
  const [asksName, setAsksName] = useState(primitive.isZero(coreName));
  const form = Form.use<typeof formZ>({
    schema: formZ,
    values: {
      name: "",
      address: { host: "" },
      transport: client?.params.insecure === true ? PLAINTEXT : VERIFIED,
      login: ZERO_LOGINS.password,
      hereName: coreName ?? "",
      viewable: true,
    },
  });
  const address = Form.useFieldValue(path.address, { ctx: form });
  const transport = Form.useFieldValue(path.transport, { ctx: form });
  const known = findKnown(cores, { address, transport });
  const isSaved = useHasSavedLogin(known);
  const loginType = Form.useFieldValue(path.login.type, { ctx: form });
  const viewable = Form.useFieldValue(path.viewable, { ctx: form });
  const isThereNameless = useIsThereNameless({ address, transport }, known);
  const namesThere = isThereNameless && viewable && loginType !== "api_key";
  const [variant, setVariant] = useState<status.Variant>("success");
  const [message, setMessage] = useState<string>();

  // Somebody can have named this Core since the last check.
  useEffect(() => client?.connection.retryNow(), [client]);
  const { set, value } = form;
  useEffect(() => {
    if (coreName == null || coreName === "") return;
    // A name that the person typed stays.
    if (asksName && value().hereName !== "") return;
    set(path.hereName, coreName);
    setAsksName(false);
  }, [asksName, coreName, set, value]);

  const handleCreate = async (): Promise<void> => {
    if (variant === "loading" || !form.validate()) return;
    setVariant("loading");
    setMessage(undefined);
    try {
      const { key } = await connect({
        here: client,
        values: form.value(),
        known,
        namesThere,
      });
      close(key);
    } catch (e) {
      const error = errors.fromUnknown(e);
      if (NameError.matches(error)) {
        setVariant("success");
        form.setStatus(path.name, { variant: "error", message: error.message });
        return;
      }
      setVariant("error");
      setMessage(error.message);
    }
  };

  return (
    <Device.ConnectFrame fullHeight={Device.CONNECT_FULL_HEIGHT}>
      <Modal.Header icon={<Icon.Core />}>Link a Core</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formZ> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            helpText={namesThere ? NAMES_THERE : undefined}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <Form.Section title="Connection">
              <Address.Field path={path.address} defaultPort={DEFAULT_PORT} />
            </Form.Section>
            <Form.Section title="Security">
              <LoginFields isSaved={isSaved} />
              <TransportFields />
            </Form.Section>
            <HereSection asksName={asksName} />
          </Form.Sections>
        </Form.Form>
      </Modal.Body>
      <Device.ConnectFooter
        reason={null}
        variant={variant}
        message={message}
        label="Link"
        onConnect={() => void handleCreate()}
        onCancel={() => close()}
      />
    </Device.ConnectFrame>
  );
};

/**
 * Opens the dialog that links this Core to another one. It resolves with the key of the
 * link once the two are connected.
 */
export const useCreateModal = Modals.createPrompt<link.Key>(Create);
