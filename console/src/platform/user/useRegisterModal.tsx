// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, UnexpectedError, user } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Access, Synnax, User } from "@synnaxlabs/pluto";
import { type SubmitEvent, useEffect, useId, useRef, useState } from "react";

import { Core } from "@/platform/core";
import { Credential } from "@/platform/credential";
import { Modals } from "@/platform/modals";

const path = User.formPath;

const NAME_INPUT_PROPS: Partial<Input.TextProps> = {
  variant: "text",
  level: "h2",
  autoFocus: true,
  placeholder: "Full name",
  full: "x",
};

const USERNAME_INPUT_PROPS: Partial<Input.TextProps> = {
  placeholder: "None",
  name: "username",
  autoComplete: "username",
  full: "x",
};

const PASSWORD_INPUT_PROPS: Partial<Input.TextProps> = {
  placeholder: "None",
  type: "password",
  name: "password",
  // never the viewer's own saved password
  autoComplete: "new-password",
  full: "x",
};

/** How the new user gets a login. */
type LoginSource = "invite" | "password";

const Register = ({ close }: Modals.ContentProps<Record<never, never>, void>) => {
  const client = Synnax.use();
  const { password: passwordAccepted, oidc } = Core.useAcceptedMethods(client?.params);
  const [source, setSource] = useState<LoginSource>("invite");
  // A user of a Core that accepts only providers needs an invite to link an account.
  const invited = passwordAccepted ? source === "invite" : oidc;
  const passwordShown = passwordAccepted && !invited;
  const openCredentials = Credential.useModal();
  const open = useRef(true);
  useEffect(() => {
    open.current = true;
    return () => {
      open.current = false;
    };
  }, []);
  const { form, save, variant } = User.useForm({
    query: null,
    afterSave: ({ value }) => {
      if (!open.current) return;
      const { key, name } = value();
      if (key == null) throw new UnexpectedError("User key is null");
      close();
      openCredentials({
        subject: user.resourceID(key),
        title: ["Sign-in", name],
        invited,
      });
    },
  });
  Modals.useBusy(variant === "loading");
  const formID = useId();
  const handleSubmit = (e: SubmitEvent<HTMLFormElement>) => {
    e.preventDefault();
    // Hidden fields must not fail validation.
    if (!passwordShown) {
      form.set(path.username, "");
      form.set(path.password, "");
    }
    save();
  };

  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.User />}>User.Register</Modal.Header>
      <Modal.Body>
        <Form.Form<typeof User.formSchema> {...form}>
          <Flex.Box y>
            <Form.TextField
              path={path.name}
              label="Name"
              inputProps={NAME_INPUT_PROPS}
            />
            <Form.Field path={path.role} label="Role" emptiable>
              {({ value, onChange }) => (
                <Access.Role.Select value={value} onChange={onChange} />
              )}
            </Form.Field>
            {passwordAccepted && (
              <Input.Item
                label="Login"
                padHelpText
                helpText={
                  invited
                    ? "The next step gives you an invite to send to the person"
                    : undefined
                }
              >
                <Select.Buttons<LoginSource> value={source} onChange={setSource}>
                  <Select.Item<LoginSource> itemKey="invite">
                    Send an invite
                  </Select.Item>
                  <Select.Item<LoginSource> itemKey="password">
                    Set a password
                  </Select.Item>
                </Select.Buttons>
              </Input.Item>
            )}
            {/* the selects stay out, because their buttons would submit the form */}
            <form id={formID} onSubmit={handleSubmit} style={{ display: "contents" }}>
              <Form.TextField
                path={path.username}
                label="Username"
                visible={passwordShown}
                inputProps={USERNAME_INPUT_PROPS}
              />
              <Form.TextField
                path={path.password}
                label="Password"
                helpText={Credential.Password.RULE}
                visible={passwordShown}
                inputProps={PASSWORD_INPUT_PROPS}
              />
            </form>
          </Flex.Box>
        </Form.Form>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button
            type="submit"
            form={formID}
            status={status.keepVariants(variant, "loading")}
            disabled={client == null}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
            variant="filled"
          >
            Register
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useRegisterModal = Modals.create(Register);

/**
 * Reports whether the subject may register a user and give them a login. Registering
 * creates the user. An invite or a password also needs update on the user. On a Core
 * that accepts passwords, a password that fails deletes the user, which needs delete.
 */
export const useRegisterGranted = (): boolean => {
  const client = Synnax.use();
  const { password, oidc } = Core.useAcceptedMethods(client?.params);
  const create = Access.useCreateGranted(user.TYPE_RESOURCE_ID);
  const update = Access.useUpdateGranted(user.TYPE_RESOURCE_ID);
  const remove = Access.useDeleteGranted(user.TYPE_RESOURCE_ID);
  return create && (update || !(password || oidc)) && (remove || !password);
};
