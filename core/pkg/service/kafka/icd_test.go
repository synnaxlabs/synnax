// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/x/payload"
)

// jsonField returns a JSON field of an ICD message.
func jsonField(name, pointer string, v icd.JSONFieldVariant) icd.JSONField {
	base := icd.JSONBaseField{Key: uuid.New(), Name: name, Scale: 1, Pointer: pointer}
	f := icd.JSONField{Variant: v}
	f.SetBase(base)
	return f
}

// jsonMessage returns a JSON message of an ICD, read when a record value meets match.
func jsonMessage(
	name string,
	match *icd.JSONMatch,
	fields ...icd.JSONField,
) icd.Message {
	return icd.Message{
		Key:     uuid.New(),
		Name:    name,
		Payload: icd.Payload{Variant: icd.JSONPayload{Match: match, Fields: fields}},
	}
}

// createICD creates an ICD that holds messages.
func createICD(ctx context.Context, messages ...icd.Message) icd.ICD {
	GinkgoHelper()
	ic := icd.ICD{Name: uuid.New().String(), Messages: messages}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return icdtestutil.Create(ctx, tx, icdSvc, &ic)
	})).To(Succeed())
	return ic
}

// jsonFields returns the fields of m, which must have a JSON payload.
func jsonFields(m icd.Message) []icd.JSONField {
	GinkgoHelper()
	p, ok := m.Payload.Variant.(icd.JSONPayload)
	Expect(ok).To(BeTrue())
	return p.Fields
}

// fieldKey returns the key of field i of m.
func fieldKey(m icd.Message, i int) icd.FieldKey {
	GinkgoHelper()
	return jsonFields(m)[i].Base().Key
}

// bind returns the binding that writes field i of m to ch.
func bind(m icd.Message, i int, ch channel.Channel) icd.ReadBinding {
	return icd.ReadBinding{Field: fieldKey(m, i), Channel: ch.Key()}
}

// command returns the binding that fills field i of m with the commands of ch.
func command(m icd.Message, i int, ch channel.Channel) icd.WriteBinding {
	return icd.WriteBinding{Variant: icd.ChannelWriteBinding{
		WriteBaseBinding: icd.WriteBaseBinding{Field: fieldKey(m, i)},
		Channel:          ch.Key(),
	}}
}

// writeTarget returns the target that produces m of ic to topic through bindings.
func writeTarget(
	topic string,
	ic icd.ICD,
	m icd.Message,
	bindings ...icd.WriteBinding,
) kafka.WriteTarget {
	return kafka.WriteTarget{
		Key:     "t-" + topic,
		Topic:   topic,
		ICD:     ic.Key,
		Message: icd.WriteMessage{Message: m.Key, Bindings: bindings},
	}
}

// stampedMessage returns a message that holds a unix_ns timestamp at /ts and a float at
// /v, read when a record value meets match.
func stampedMessage(name string, match *icd.JSONMatch) icd.Message {
	return jsonMessage(name, match,
		jsonField(
			"ts",
			"/ts",
			icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixNs},
		),
		jsonField("v", "/v", icd.FloatJSONField{}),
	)
}

// read returns the read of m that writes the fields of m to channels in order, but for
// the field named ts, which gives the time of the message and has no channel.
func read(m icd.Message, channels ...channel.Channel) icd.ReadMessage {
	GinkgoHelper()
	rm := icd.ReadMessage{Message: m.Key}
	for i, f := range jsonFields(m) {
		if f.Base().Name == "ts" {
			rm.Time = new(f.Base().Key)
		} else if n := len(rm.Bindings); n < len(channels) {
			rm.Bindings = append(rm.Bindings, bind(m, i, channels[n]))
		}
	}
	return rm
}

// record returns a record with recordKey that reads messages of ic.
func record(
	recordKey string,
	ic icd.ICD,
	messages ...icd.ReadMessage,
) kafka.ReadRecord {
	return kafka.ReadRecord{
		Key:       "r-" + recordKey,
		RecordKey: recordKey,
		ICD:       ic.Key,
		Messages:  messages,
	}
}

// single creates an ICD that holds m, and returns one record that reads m into channels
// as read does.
func single(
	ctx context.Context,
	m icd.Message,
	channels ...channel.Channel,
) []kafka.ReadRecord {
	GinkgoHelper()
	return []kafka.ReadRecord{record("", createICD(ctx, m), read(m, channels...))}
}

// oneTopic returns the topics of a task that reads records from the topic name.
func oneTopic(name string, records []kafka.ReadRecord) []kafka.ReadTopic {
	return []kafka.ReadTopic{{Name: name, Records: records}}
}
