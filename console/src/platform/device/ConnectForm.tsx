// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { query } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";
import type { z } from "zod";

import {
  ConnectFooter,
  type ConnectFooterProps,
} from "@/platform/device/ConnectFooter";
import { ConnectFrame } from "@/platform/device/ConnectFrame";

export interface ConnectFormProps<Schema extends z.ZodType<query.Data>>
  extends
    Pick<Flux.UseFormReturn<Schema>, "form">,
    ConnectFooterProps,
    Pick<Modal.FrameProps, "fullHeight">,
    PropsWithChildren {
  icon: Icon.ReactElement;
  /** The kind of device, such as "MQTT broker". It ends the header of the modal. */
  title: string;
  /** Whether the form edits a stored device. */
  editing: boolean;
  namePlaceholder: string;
}

/**
 * The connect step of a device whose form has a `name` field. It renders the name
 * field above the sections in its children, and a footer that connects. Spread the
 * return value of the hook from `createUseConnectForm` onto it.
 */
export const ConnectForm = <Schema extends z.ZodType<query.Data>>({
  form,
  variant,
  message,
  testing,
  icon,
  title,
  editing,
  untested,
  namePlaceholder,
  reason,
  onConnect,
  onSaveAnyway,
  onCancel,
  onBack,
  fullHeight,
  children,
}: ConnectFormProps<Schema>): ReactElement => (
  <ConnectFrame fullHeight={fullHeight}>
    <Modal.Header icon={icon}>
      {["Device", editing ? "Edit connection" : "Connect", title]}
    </Modal.Header>
    <Modal.Body gap="large" justify="start">
      <Form.Form<Schema> {...form}>
        <Form.TextField
          path={NAME_PATH}
          showLabel={false}
          padHelpText={false}
          inputProps={{ ...NAME_INPUT_PROPS, placeholder: namePlaceholder }}
        />
        <Form.Sections>{children}</Form.Sections>
      </Form.Form>
    </Modal.Body>
    <ConnectFooter
      reason={reason}
      variant={variant}
      message={message}
      testing={testing}
      untested={untested}
      onConnect={onConnect}
      onSaveAnyway={onSaveAnyway}
      onCancel={onCancel}
      onBack={onBack}
    />
  </ConnectFrame>
);

const NAME_PATH = deep.path<{ name: string }>().name;

const NAME_INPUT_PROPS = {
  level: "h2",
  variant: "text",
  "aria-label": "Name",
  autoFocus: true,
} as const;
