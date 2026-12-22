// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/rtsp/camera/Connect.css";

import { DisconnectedError, rack, type rtsp } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type Flux, Synnax } from "@synnaxlabs/pluto";
import { deep, strings } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import {
  formPath,
  type formSchema,
  type RetrieveQuery,
  useForm,
  ZERO_FORM_VALUES,
} from "@/feature/rtsp/camera/queries";
import { SCANNER } from "@/feature/rtsp/camera/scan";
import { Address } from "@/platform/address";
import { Analytics } from "@/platform/analytics";
import { CSS } from "@/platform/css";
import { Device as PlatformDevice } from "@/platform/device";
import { Modals } from "@/platform/modals";
import { Rack } from "@/platform/rack";
import { Secret } from "@/platform/secret";
import { Task } from "@/platform/task";
import { TLS } from "@/platform/tls";

/** The name a rack lists in its integrations when it reads RTSP cameras. */
const INTEGRATION_KEY = rack.integrationZ.enum.rtsp;

const TITLE = "RTSP camera";

const PLAINTEXT_PORT = 554;

const TLS_PORT = 322;

const credentials = deep.variant(formPath.auth, "type", "username");

const AUTH_ITEMS = (
  <>
    <Select.Item itemKey="none">None</Select.Item>
    <Select.Item itemKey="username">Username</Select.Item>
  </>
);

const READ_TASKS = { where: { type: { eq: `${INTEGRATION_KEY}_read` } } } as const;

/**
 * Returns a function that asks before a stream that tasks read is removed. Resolves
 * with false when the user keeps the stream.
 */
const useConfirmRemove = (): ((path: string) => Promise<boolean>) => {
  const client = Synnax.use();
  const confirm = Modals.useConfirm();
  const { get } = Form.useContext();
  return async (path) => {
    if (client == null) throw new DisconnectedError();
    const device = get(formPath.key).value;
    const tasks = await client.tasks.retrieve(READ_TASKS);
    const names = tasks
      .filter(({ config }) => config.device === device && config.path === path)
      .map(({ name }) => name);
    if (names.length === 0) return true;
    const [reads, verb] =
      names.length === 1 ? ["reads", "it gets"] : ["read", "they get"];
    const confirmed = await confirm({
      title: "RTSP camera.Remove stream",
      message: `Remove the stream ${path}?`,
      description: `${strings.naturalLanguageJoin(names)} ${reads} this stream. At the next deploy, ${verb} a new channel, and plots and views of the old channel get no more data.`,
      confirm: { label: "Remove" },
    });
    return confirmed === true;
  };
};

const Streams = (): ReactElement | null => {
  const reads = Form.useFieldValue(formPath.reads);
  const { get, set } = Form.useContext();
  const removed = Form.useFieldValue(formPath.removedReads);
  const confirmRemove = useConfirmRemove();
  const handleError = Status.useErrorHandler();
  const buttons = useRef<Record<string, HTMLButtonElement | null>>({});
  const kept = reads.filter(({ key }) => !removed.includes(key));
  if (kept.length === 0) return null;
  const handleRemove = ({ key, path }: rtsp.camera.Read, n: number) =>
    handleError(async () => {
      if (!(await confirmRemove(path))) return;
      const next = kept[n + 1] ?? kept[n - 1];
      // With no stream left, the dialog takes the focus.
      const target =
        next == null
          ? buttons.current[key]?.closest("dialog")
          : buttons.current[next.key];
      set(formPath.removedReads, [...get(formPath.removedReads).value, key]);
      target?.focus();
    }, "Failed to remove stream");
  return (
    <Form.Section title="Streams">
      {kept.map((read, n) => (
        <Flex.Box
          key={read.key}
          x
          align="center"
          className={CSS.B("rtsp-camera-stream")}
        >
          <Text.Text level="small" overflow="fade" grow>
            {read.path}
          </Text.Text>
          <Task.ChannelName channel={read.channel} />
          <Button.Button
            ref={(el) => {
              buttons.current[read.key] = el;
            }}
            variant="text"
            size="small"
            textColor={9}
            tooltip={`Remove stream ${read.path}`}
            onClick={() => handleRemove(read, n)}
          >
            <Icon.Close />
          </Button.Button>
        </Flex.Box>
      ))}
    </Form.Section>
  );
};

const ConnectionFields = (): ReactElement => {
  const { set } = Form.useContext();
  const name = Form.useFieldValue(formPath.name) || TITLE;
  const rack = Form.useFieldValue(formPath.rack);
  const transport = Form.useFieldValue(formPath.transport.type);
  const auth = Form.useFieldValue(formPath.auth.type);
  const handleAuth = (type: rtsp.camera.AuthType) =>
    set(
      formPath.auth,
      type === "none" ? { type } : { type, username: "", password: "" },
    );
  return (
    <>
      <Form.Section title="Connection">
        <Address.Field
          path={formPath.address}
          defaultPort={transport === "tls" ? TLS_PORT : PLAINTEXT_PORT}
        />
        <PlatformDevice.RackField integration={INTEGRATION_KEY} />
      </Form.Section>
      <Form.Section title="Security">
        <TLS.TransportField path={formPath.transport} rack={rack} name={name} />
        <Input.Item label="Authentication" padHelpText={false}>
          <Select.Simple<rtsp.camera.AuthType>
            value={auth}
            onChange={handleAuth}
            resourceName="authentication"
          >
            {AUTH_ITEMS}
          </Select.Simple>
        </Input.Item>
        {auth === "username" && (
          <Secret.LoginField
            username={credentials.username}
            password={credentials.password}
            name={name}
            rack={rack}
            allowNone
          />
        )}
      </Form.Section>
    </>
  );
};

const beforeValidate = ({
  get,
  set,
}: Flux.BeforeValidateParams<RetrieveQuery, typeof formSchema>) => {
  set(formPath.address.host, get(formPath.address.host).value.trim());
};

/** The connect form of an RTSP camera. Closes with the key of the camera. */
const Connect = ({
  deviceKey,
  rack: defaultRack,
  close,
  onBack,
}: PlatformDevice.ConnectProps): ReactElement => {
  const { capture } = Analytics.use();
  const { form, save, status, variant } = useForm({
    query: deviceKey == null ? null : { key: deviceKey },
    initialValues: { ...ZERO_FORM_VALUES, rack: defaultRack ?? 0 },
    beforeValidate,
    afterSave: ({ get }) => {
      if (deviceKey == null)
        capture("device_connected", { integration: INTEGRATION_KEY });
      close(get(formPath.key).value);
    },
  });
  const rack = Form.useFieldValue(formPath.rack, { ctx: form });
  const reason = Rack.useBlockedReason({
    integration: INTEGRATION_KEY,
    name: "RTSP",
    rack,
  });
  return (
    <PlatformDevice.ConnectFrame>
      <Modal.Header icon={<Icon.Video />}>{HEADER}</Modal.Header>
      <Modal.Body gap="large" justify="start">
        <Form.Form<typeof formSchema> {...form}>
          <Form.TextField
            path={formPath.name}
            showLabel={false}
            padHelpText={false}
            inputProps={NAME_INPUT_PROPS}
          />
          <Form.Sections>
            <ConnectionFields />
            <Streams />
          </Form.Sections>
        </Form.Form>
      </Modal.Body>
      <PlatformDevice.ConnectFooter
        reason={reason}
        variant={variant}
        message={status.description}
        onConnect={() => save()}
        onCancel={() => close()}
        onBack={onBack}
      />
    </PlatformDevice.ConnectFrame>
  );
};

const HEADER = ["Device", "Connect", TITLE];

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  autoFocus: true,
  placeholder: "Camera name",
  "aria-label": "Name",
} as const;

export const useConnectModal = PlatformDevice.createConnectModal(
  Connect,
  INTEGRATION_KEY,
);

export const NETWORK: PlatformDevice.Network = {
  key: INTEGRATION_KEY,
  name: "RTSP",
  title: TITLE,
  description: "Watch live video from an IP camera.",
  icon: <Icon.Video />,
  make: "rtsp",
  scanType: SCANNER.scanType,
  location: { shape: "address", hiddenSchemes: ["rtsp://", "rtsps://"] },
  Connect,
};
