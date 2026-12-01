// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pagerduty

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// EventsURL is the endpoint of the PagerDuty Events API v2.
const EventsURL = "https://events.pagerduty.com/v2/enqueue"

// Event is an event of the PagerDuty Events API v2.
type Event struct {
	RoutingKey string   `json:"routing_key"`
	Action     string   `json:"event_action"`
	DedupKey   string   `json:"dedup_key,omitempty"`
	Client     string   `json:"client,omitempty"`
	Payload    *Payload `json:"payload,omitempty"`
}

// Payload is the alert of a trigger event.
type Payload struct {
	Summary   string `json:"summary"`
	Source    string `json:"source"`
	Severity  string `json:"severity"`
	Timestamp string `json:"timestamp,omitempty"`
	Component string `json:"component,omitempty"`
	Group     string `json:"group,omitempty"`
	Class     string `json:"class,omitempty"`
	Details   any    `json:"custom_details,omitempty"`
}

// Response is the reply of the PagerDuty Events API v2 to an event.
type Response struct {
	Status   string   `json:"status,omitempty"`
	DedupKey string   `json:"dedup_key,omitempty"`
	Message  string   `json:"message,omitempty"`
	Errors   []string `json:"errors,omitempty"`
}

// EventSender sends events to PagerDuty.
type EventSender interface {
	SendEvent(ctx context.Context, event Event) (*Response, error)
}

// HTTPSender sends events to the PagerDuty Events API v2.
type HTTPSender struct {
	url    string
	client *http.Client
}

var _ EventSender = (*HTTPSender)(nil)

// NewHTTPSender returns an HTTPSender that posts events to url, such as EventsURL,
// with client. It returns a validation error when url is empty or client is nil.
func NewHTTPSender(url string, client *http.Client) (*HTTPSender, error) {
	v := validate.New("pagerduty.http_sender")
	v.NotEmptyString("url", url)
	v.NotNil("client", client)
	if err := v.Error(); err != nil {
		return nil, err
	}
	return &HTTPSender{url: url, client: client}, nil
}

// SendEvent posts event to the URL of s. It returns an error with the status code and
// the reason
// that the API gives when it does not accept the event.
func (s *HTTPSender) SendEvent(
	ctx context.Context,
	event Event,
) (_ *Response, err error) {
	// JSON v1 replaces invalid UTF-8 in a status with U+FFFD, where v2 fails.
	body, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		s.url,
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	resBody, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize))
	if err != nil {
		return nil, err
	}
	var resp Response
	decodeErr := json.Unmarshal(resBody, &resp)
	if res.StatusCode != http.StatusAccepted {
		return nil, rejectionError(res.StatusCode, resp, resBody, decodeErr)
	}
	if decodeErr != nil {
		return nil, decodeErr
	}
	return &resp, nil
}

// maxResponseSize bounds how much of a response SendEvent reads.
const maxResponseSize = 4096

func rejectionError(code int, resp Response, body []byte, decodeErr error) error {
	reason := strings.Join(
		slices.DeleteFunc(
			[]string{resp.Status, resp.Message, strings.Join(resp.Errors, ", ")},
			func(s string) bool { return s == "" },
		),
		": ",
	)
	if decodeErr != nil || reason == "" {
		reason = string(body)
	}
	return errors.Newf("PagerDuty rejected the event with status %d: %s", code, reason)
}
