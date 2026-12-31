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
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { capture } from "@synnaxlabs/site-common/analytics";
import { EMAIL, send } from "@synnaxlabs/site-common/contact";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, type SubmitEvent, useRef, useState } from "react";
import { flushSync } from "react-dom";
import * as z from "zod";

const path = deep.path<z.infer<typeof formSchema>>();

const formSchema = z.object({
  name: z.string().min(1, "Please enter your name"),
  email: z.email("Please enter a valid email"),
  phone: z.string().min(1, "Please enter a phone number"),
  message: z
    .string()
    .min(1, "Please enter a message")
    .max(50000, "Message is too long"),
});

export const ContactForm = (): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  const [success, setSuccess] = useState(false);
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);

  const methods = Form.use({
    schema: formSchema,
    values: { name: "", email: "", phone: "", message: "" },
  });

  // Renders the change, then moves focus to the first element that matches.
  const focusAfter = (
    change: () => void,
    selector: string,
    options?: FocusOptions,
  ): void => {
    flushSync(change);
    ref.current?.querySelector<HTMLElement>(selector)?.focus(options);
  };

  // The form and the thanks slide past each other, and a scroll to the one that is
  // still out of view would shift both.
  const show = (thanks: boolean): void =>
    focusAfter(
      () => setSuccess(thanks),
      thanks ? ".contact-success-title" : "form button",
      { preventScroll: true },
    );

  const handleSubmit = (e: SubmitEvent<HTMLFormElement>): void => {
    e.preventDefault();
    const post = async (): Promise<void> => {
      let valid = true;
      focusAfter(() => (valid = methods.validate()), '[aria-invalid="true"]');
      if (!valid) return;
      const value = methods.value();
      const data = new FormData();
      data.append("name", value.name);
      data.append("email", value.email);
      data.append("phone", value.phone);
      data.append("message", value.message);
      setFailed(false);
      setLoading(true);
      if (await send(data)) {
        show(true);
        capture("contact_form_submitted");
      } else setFailed(true);
      setLoading(false);
    };
    post().catch(console.error);
  };

  return (
    <div ref={ref} className={`contact-form-container${success ? " success" : ""}`}>
      <Form.Form<typeof formSchema> {...methods}>
        <Flex.Box
          el="form"
          id="contact-form"
          direction="y"
          style={{ width: "100%" }}
          gap="large"
          onSubmit={handleSubmit}
          inert={success}
        >
          <div className="contact-form-row">
            <Form.Field path={path.name} label="Name" align="stretch">
              {(p) => (
                <Input.Text
                  {...p}
                  size="medium"
                  placeholder="Gaal Dornik"
                  autoComplete="name"
                  autoCapitalize="words"
                />
              )}
            </Form.Field>
            <Form.Field path={path.email} label="Email" align="stretch">
              {(p) => (
                <Input.Text
                  {...p}
                  size="medium"
                  placeholder="gaal@streeling.edu"
                  autoComplete="email"
                  inputMode="email"
                />
              )}
            </Form.Field>
          </div>
          <Form.Field path={path.phone} label="Phone" align="stretch">
            {(p) => (
              <Input.Text
                {...p}
                size="medium"
                placeholder="555-555-5555"
                autoComplete="tel"
                inputMode="tel"
              />
            )}
          </Form.Field>
          <Form.Field
            path={path.message}
            label="What are you building, and how can we help?"
            align="stretch"
          >
            {(p) => (
              <Input.Text
                {...p}
                area
                autoCapitalize="sentences"
                className="contact-message-input"
              />
            )}
          </Form.Field>
          <Button.Button
            level="p"
            size="large"
            variant="filled"
            style={{ alignSelf: "flex-end" }}
            status={loading ? "loading" : undefined}
            disabled={loading || success}
          >
            {success && <Icon.Check />}
            Send message
          </Button.Button>
          <Text.Text
            level="p"
            status="error"
            role="alert"
            className="contact-form-error"
          >
            {failed && `Your message did not send. Try again, or email ${EMAIL}.`}
          </Text.Text>
        </Flex.Box>
        <Flex.Box
          className="contact-success-message"
          align="center"
          justify="center"
          direction="y"
          gap="large"
          inert={!success}
        >
          <Text.Text level="h3" el="p" tabIndex={-1} className="contact-success-title">
            Thanks for reaching out!
          </Text.Text>
          <Text.Text level="h5" el="p" className="contact-success-sub">
            We'll be in contact within 24 hours.
          </Text.Text>
          <Button.Button
            level="p"
            size="large"
            variant="text"
            onClick={() => show(false)}
          >
            <Icon.Arrow.Left />
            Back
          </Button.Button>
        </Flex.Box>
      </Form.Form>
    </div>
  );
};
