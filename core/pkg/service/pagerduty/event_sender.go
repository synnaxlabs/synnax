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
	"encoding/json/v2"
	"io"
	"net/http"

	"github.com/synnaxlabs/x/errors"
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
	// URL receives the events.
	URL string
	// Client sends the requests.
	Client *http.Client
}

var _ EventSender = HTTPSender{}

// SendEvent posts event to URL. It returns an error with the status code and the
// response body when the API does not accept the event.
func (s HTTPSender) SendEvent(
	ctx context.Context,
	event Event,
) (_ *Response, err error) {
	body, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		s.URL,
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	resBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusAccepted {
		return nil, errors.Newf(
			"PagerDuty returned status %d: %s",
			res.StatusCode,
			resBody,
		)
	}
	var resp Response
	if err = json.Unmarshal(resBody, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

var defaultEventSender EventSender = HTTPSender{
	URL:    EventsURL,
	Client: http.DefaultClient,
}
