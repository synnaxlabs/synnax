// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

const (
	// fetchMaxWait is the longest that a broker holds a fetch with no new records.
	fetchMaxWait = 250 * time.Millisecond
	// rateWindow is the time over which a browse measures the rate of a topic.
	rateWindow         = time.Minute
	defaultSampleCount = 100
	maxSampleCount     = 1000
	// sampleWindows is the most windows, spread back in time, that a sample reads from
	// one partition.
	sampleWindows = 3
	// sampleByteLimit is the most bytes of record keys, values, and headers that a
	// sample holds while it reads.
	sampleByteLimit = 16 << 20
)

// formatSchemaRegistry is a Confluent Schema Registry payload: a zero byte, a 4-byte
// schema ID, and the encoded value.
const formatSchemaRegistry payload.Format = "schema_registry"

func formatOf(value []byte) payload.Format {
	if len(value) >= 5 && value[0] == 0 {
		return formatSchemaRegistry
	}
	return driver.FormatOf(value)
}

// browsedTopic is one topic of a cluster, as a browse sees it.
type browsedTopic struct {
	// Name is the name of the topic.
	Name string `json:"name"`
	// Partitions is the number of partitions of the topic.
	Partitions int `json:"partitions"`
	// Records is the number of offsets between the start and the end of each partition.
	// A compacted topic holds fewer records.
	Records int64 `json:"records"`
	// Compacted is true when the cleanup policy of the topic compacts it.
	Compacted bool `json:"compacted"`
	// Rate is the number of records per second written in the last minute.
	Rate float64 `json:"rate"`
	// Newest is the time of the newest record. Zero when the topic holds none.
	Newest telem.TimeStamp `json:"newest"`
	// Format is the format of the newest record. Empty when the topic holds none.
	Format payload.Format `json:"format,omitempty"`
	// Readable is false when the cluster does not let the client read the topic.
	Readable bool `json:"readable"`
	// Error says why the browse could not read the offsets or the newest record of a
	// partition of the topic. Empty when it read each partition.
	Error string `json:"error"`
}

// browseResult is the data that answers a browse.
type browseResult struct {
	// Topics are the topics of the cluster, other than internal topics, sorted by name.
	Topics []browsedTopic `json:"topics"`
	// Truncated is true when the topics do not all fit in the answer.
	Truncated bool `json:"truncated"`
}

// browseTopics returns the topics of the cluster of conn, other than internal topics,
// sorted by name. It fails as the connect test does when the cluster does not answer.
func browseTopics(ctx context.Context, conn probeConnection) ([]browsedTopic, error) {
	conn, err := reachCluster(ctx, conn)
	if err != nil {
		return nil, err
	}
	cl, details, err := openCluster(ctx, conn, nil)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	adm := kadm.NewClient(cl)
	topics, readable := listTopics(details)
	if len(readable) == 0 {
		return topics, nil
	}
	starts, ends, err := listOffsets(ctx, adm, readable)
	if err != nil {
		return nil, err
	}
	recent, err := adm.ListOffsetsAfterMilli(
		ctx, time.Now().Add(-rateWindow).UnixMilli(), readable...,
	)
	if err != nil {
		return nil, err
	}
	// A client that may not describe the configs of a topic cannot tell whether it is
	// compacted.
	configs, err := adm.DescribeTopicConfigs(ctx, readable...)
	if _, ok := errors.AsType[*kadm.AuthError](err); ok {
		configs = nil
	} else if err != nil {
		return nil, err
	}
	var newest []fetchRange
	for i := range topics {
		newest = append(
			newest,
			measureTopic(&topics[i], starts, ends, recent, configs)...,
		)
	}
	if err := fetchNewest(ctx, conn, topics, newest); err != nil {
		return nil, err
	}
	return topics, nil
}

// listTopics returns the topics in details other than internal topics, sorted by
// name, and the names of those that the client may read.
func listTopics(details map[string]topicDetail) ([]browsedTopic, []string) {
	var (
		topics   []browsedTopic
		readable []string
	)
	for name, d := range details {
		if d.internal {
			continue
		}
		t := browsedTopic{Name: name, Partitions: d.partitions, Readable: d.readable()}
		topics = append(topics, t)
		if t.Readable {
			readable = append(readable, name)
		}
	}
	slices.SortFunc(
		topics,
		func(a, b browsedTopic) int { return strings.Compare(a.Name, b.Name) },
	)
	return topics, readable
}

// measureTopic sets the record count, the rate, the compaction, and the error of t,
// and returns the range of the newest records of each of its partitions.
func measureTopic(
	t *browsedTopic,
	starts, ends, recent kadm.ListedOffsets,
	configs kadm.ResourceConfigs,
) []fetchRange {
	partitions, err := partitionRanges(t.Name, starts, ends)
	newest := make([]fetchRange, 0, len(partitions))
	for _, p := range partitions {
		t.Records += p.to - p.from
		after, ok := recent.Lookup(p.topic, p.partition)
		if ok && after.Err == nil {
			t.Rate += float64(p.to-after.Offset) / rateWindow.Seconds()
		} else {
			err = cmp.Or(err, after.Err)
		}
		// In a topic written in transactions, the last offset holds the control
		// record that commits the newest records.
		p.from = max(p.from, p.to-2)
		newest = append(newest, p)
	}
	if err != nil {
		t.Error = err.Error()
	}
	if rc, err := configs.On(t.Name, nil); err == nil {
		t.Compacted = compacted(rc)
	}
	return newest
}

// fetchNewest reads the records in newest and sets the newest timestamp and the
// format of each of topics.
func fetchNewest(
	ctx context.Context,
	conn probeConnection,
	topics []browsedTopic,
	newest []fetchRange,
) error {
	index := make(map[string]int, len(topics))
	for i, t := range topics {
		index[t.Name] = i
	}
	errs, err := fetch(ctx, conn, newest, func(r *kgo.Record) {
		t := &topics[index[r.Topic]]
		if ts := telem.NewTimeStamp(r.Timestamp); ts > t.Newest {
			t.Newest, t.Format = ts, formatOf(r.Value)
		}
	})
	if err != nil {
		return err
	}
	for topic, err := range errs {
		t := &topics[index[topic]]
		t.Error = cmp.Or(t.Error, err.Error())
	}
	return nil
}

// topicDetail is what the metadata of a cluster says about one topic.
type topicDetail struct {
	partitions int
	internal   bool
	// operations are the operations that the client may perform on the topic. Empty
	// when the cluster omits them.
	operations []kadm.ACLOperation
	err        error
}

// readable reports whether the client may read the topic. A cluster that omits the
// authorized operations allows each read that it does not deny.
func (d topicDetail) readable() bool {
	if d.err != nil {
		return false
	}
	return len(d.operations) == 0 ||
		slices.Contains(d.operations, kadm.OpRead) ||
		slices.Contains(d.operations, kadm.OpAll)
}

// openCluster opens a client to the cluster of conn, and returns it with
// describeTopics of topics. The cluster gets the time that the connect test gives it to
// answer, and openCluster fails as the connect test does. The caller closes the client.
func openCluster(
	ctx context.Context,
	conn probeConnection,
	topics []string,
) (*kgo.Client, map[string]topicDetail, error) {
	var auth authHook
	cl, err := conn.open(kgo.WithHooks(&auth))
	if err != nil {
		return nil, nil, err
	}
	mdCtx, cancel := context.WithTimeout(ctx, conn.stageTimeout)
	details, err := describeTopics(mdCtx, cl, topics)
	cancel()
	if err == nil {
		return cl, details, nil
	}
	cl.Close()
	if ctx.Err() != nil {
		return nil, nil, err
	}
	return nil, nil, clusterFailure(conn, &auth, err)
}

// describeTopics returns the metadata of topics, or of every topic that the client may
// describe when topics is nil. Unlike kadm, it keeps the error of each topic apart, so
// that a denied topic does not fail the others.
func describeTopics(
	ctx context.Context,
	cl *kgo.Client,
	topics []string,
) (map[string]topicDetail, error) {
	req := kmsg.NewPtrMetadataRequest()
	req.IncludeTopicAuthorizedOperations = true
	for _, name := range topics {
		t := kmsg.NewMetadataRequestTopic()
		t.Topic = new(name)
		req.Topics = append(req.Topics, t)
	}
	res, err := req.RequestWith(ctx, cl)
	if err != nil {
		return nil, err
	}
	details := make(map[string]topicDetail, len(res.Topics))
	for _, t := range res.Topics {
		if t.Topic == nil {
			continue
		}
		details[*t.Topic] = topicDetail{
			partitions: len(t.Partitions),
			internal:   t.IsInternal,
			operations: kadm.DecodeACLOperations(t.AuthorizedOperations),
			err:        kerr.ErrorForCode(t.ErrorCode),
		}
	}
	return details, nil
}

func compacted(rc kadm.ResourceConfig) bool {
	for _, c := range rc.Configs {
		if c.Key == "cleanup.policy" && c.Value != nil {
			return strings.Contains(*c.Value, "compact")
		}
	}
	return false
}

func listOffsets(
	ctx context.Context,
	adm *kadm.Client,
	topics []string,
) (starts, ends kadm.ListedOffsets, err error) {
	if starts, err = adm.ListStartOffsets(ctx, topics...); err != nil {
		return nil, nil, err
	}
	if ends, err = adm.ListEndOffsets(ctx, topics...); err != nil {
		return nil, nil, err
	}
	return starts, ends, nil
}

// partitionRanges returns the offsets from the start to the end of each partition of
// topic that holds records, sorted by partition. It leaves out a partition that is not
// in both starts and ends, or that has an error in either, and returns the first of
// those errors.
func partitionRanges(
	topic string,
	starts, ends kadm.ListedOffsets,
) ([]fetchRange, error) {
	var (
		ranges []fetchRange
		err    error
	)
	for _, end := range ends[topic] {
		start, ok := starts.Lookup(topic, end.Partition)
		if !ok {
			continue
		}
		if listed := cmp.Or(start.Err, end.Err); listed != nil {
			err = cmp.Or(err, listed)
			continue
		}
		if end.Offset <= start.Offset {
			continue
		}
		ranges = append(ranges, fetchRange{
			topic:     topic,
			partition: end.Partition,
			from:      start.Offset,
			to:        end.Offset,
		})
	}
	slices.SortFunc(ranges, func(a, b fetchRange) int {
		return cmp.Compare(a.partition, b.partition)
	})
	return ranges, err
}

// sampleOptions select the records that a sample reads.
type sampleOptions struct {
	// Topics are the topics to read.
	Topics []string `json:"topics"`
	// Count is the most records to read from each topic. Zero selects 100, and the most
	// is 1,000.
	Count int `json:"count"`
	// Newest is true to read only the newest records of each partition, and to list
	// the records of each topic newest first.
	Newest bool `json:"newest"`
}

// header is one header of a record.
type header struct {
	// Key is the key of the header.
	Key string `json:"key"`
	// Value is the value of the header, with invalid UTF-8 replaced.
	Value string `json:"value"`
}

// sampledRecord is one record that a sample read.
type sampledRecord struct {
	// Partition is the partition of the record.
	Partition int32 `json:"partition"`
	// Offset is the offset of the record in its partition.
	Offset int64 `json:"offset"`
	// Key is the record key, with invalid UTF-8 replaced.
	Key string `json:"key"`
	// Time is the time of the record.
	Time telem.TimeStamp `json:"time"`
	// Headers are the headers of the record.
	Headers []header `json:"headers"`
	// Format is the format of the whole record value.
	Format payload.Format `json:"format"`
	// Payload is the start of the record value, from at most 16 KiB: text when Format
	// is json or text, and hex digits otherwise.
	Payload string `json:"payload"`
	// Truncated is true when the Core cut the record value at the sample limit.
	Truncated bool `json:"truncated"`
}

// sampledTopic is the sample of one topic.
type sampledTopic struct {
	// Topic is the name of the topic.
	Topic string `json:"topic"`
	// Records are the records read, sorted by partition and offset, or newest first
	// when the sample reads the newest records.
	Records []sampledRecord `json:"records"`
	// Shapes are the shapes of the JSON values of the records. The source of a shape is
	// a record key.
	Shapes []xjson.Shape `json:"shapes"`
	// Error says why the sample could not read the topic, or all of the records that it
	// asked for. Empty when it read them.
	Error string `json:"error"`
	// Missing is true when the topic does not exist.
	Missing bool `json:"missing"`
}

// sampleResult is the data that answers a sample.
type sampleResult struct {
	// Topics are the samples, in the order of the topics of the request.
	Topics []sampledTopic `json:"topics"`
	// Truncated is true when the answer leaves out records to fit in 1 MiB of JSON, or
	// when the sample left out records past 16 MiB of record keys, values, and headers.
	// A newest sample also sets it when a partition holds records older than the ones
	// it reads. The shapes come from every record that the sample holds.
	Truncated bool `json:"truncated"`
}

// sampleTopics reads up to opts.Count records of each topic of opts, in windows spread
// back in time or, when opts.Newest is true, the newest records by time from one window
// of the newest records of each partition, and infers the shapes of their values. A
// topic that cannot be read carries the reason and does not stop the others. It holds
// at most sampleByteLimit bytes of records. The answer keeps the records that
// driver.Fit keeps, and the shapes come from every record held.
func sampleTopics(
	ctx context.Context,
	conn probeConnection,
	opts sampleOptions,
) (sampleResult, error) {
	if err := validateSampleTopics(opts.Topics); err != nil {
		return sampleResult{}, err
	}
	count := int64(cmp.Or(opts.Count, defaultSampleCount))
	count = min(max(count, 1), maxSampleCount)
	conn, err := reachCluster(ctx, conn)
	if err != nil {
		return sampleResult{}, err
	}
	cl, details, err := openCluster(ctx, conn, opts.Topics)
	if err != nil {
		return sampleResult{}, err
	}
	defer cl.Close()
	adm := kadm.NewClient(cl)
	res, readable := newSampleResult(opts.Topics, details)
	if len(readable) == 0 {
		return res, nil
	}
	starts, ends, err := listOffsets(ctx, adm, readable)
	if err != nil {
		return sampleResult{}, err
	}
	errs := make(map[string]error)
	partitions := make([][]fetchRange, len(readable))
	for i, topic := range readable {
		if partitions[i], err = partitionRanges(topic, starts, ends); err != nil {
			errs[topic] = err
		}
	}
	ranges, older := sampleRanges(partitions, count, opts.Newest)
	records, full, err := fetchSamples(ctx, conn, ranges, opts.Newest, errs)
	if err != nil {
		return sampleResult{}, err
	}
	sampled, left := shapeTopics(res.Topics, records, errs, count, opts.Newest)
	older = older || left
	kept, truncated, err := driver.Fit(res, sampled)
	if err != nil {
		return sampleResult{}, err
	}
	for i := range res.Topics {
		res.Topics[i].Records = kept[i]
	}
	res.Truncated = truncated || full || older
	return res, nil
}

// shapeTopics sets the error and shapes of each of topics from errs and records, and
// returns the sampled records of each: up to count of the newest when newest is true.
// It
// reports whether it left out records.
func shapeTopics(
	topics []sampledTopic,
	records map[string][]*kgo.Record,
	errs map[string]error,
	count int64,
	newest bool,
) (sampled [][]sampledRecord, left bool) {
	order := byOffset
	if newest {
		order = newestFirst
	}
	sampled = make([][]sampledRecord, len(topics))
	for i := range topics {
		t := &topics[i]
		if err := errs[t.Topic]; err != nil {
			t.Error = err.Error()
		}
		rs := records[t.Topic]
		slices.SortFunc(rs, order)
		if newest && int64(len(rs)) > count {
			// Each partition reads at least one record, so a topic can hold more.
			rs, left = rs[:count], true
		}
		sampled[i] = shapeTopic(t, rs)
	}
	return sampled, left
}

// validateSampleTopics checks that topics is not empty and has no repeats.
func validateSampleTopics(topics []string) error {
	if len(topics) == 0 {
		return errors.Wrap(validate.ErrValidation, "topics: must be non-empty")
	}
	for i, topic := range topics {
		if slices.Index(topics, topic) < i {
			return errors.Wrapf(
				validate.ErrValidation, "topics: must not repeat %q", topic,
			)
		}
	}
	return nil
}

// newSampleResult returns a result with an empty sample of each of topics, holding
// why the client cannot read a topic, and the names of the topics it can read.
func newSampleResult(
	topics []string,
	details map[string]topicDetail,
) (sampleResult, []string) {
	res := sampleResult{Topics: make([]sampledTopic, len(topics))}
	var readable []string
	for i, name := range topics {
		res.Topics[i] = sampledTopic{Topic: name, Records: []sampledRecord{}}
		switch d, ok := details[name]; {
		case !ok || errors.Is(d.err, kerr.UnknownTopicOrPartition):
			res.Topics[i].Error = "The topic does not exist."
			res.Topics[i].Missing = true
		case errors.Is(d.err, kerr.TopicAuthorizationFailed),
			d.err == nil && !d.readable():
			res.Topics[i].Error = "The cluster does not let the client read the topic."
		case d.err != nil:
			res.Topics[i].Error = d.err.Error()
		default:
			readable = append(readable, name)
		}
	}
	return res, readable
}

// fetchSamples reads the records of each batch of ranges in turn, holding at most
// sampleByteLimit bytes of records. At the limit it stops, or, when newest is true, it
// drops the oldest record of the topic that holds the most bytes. A record over the
// limit is dropped too. When newest is true, a topic drops each record older than one
// it dropped, so it holds its newest records. It sets the first error of each topic in
// errs and reports whether it left out records.
func fetchSamples(
	ctx context.Context,
	conn probeConnection,
	batches [][]fetchRange,
	newest bool,
	errs map[string]error,
) (map[string][]*kgo.Record, bool, error) {
	held := heldRecords{
		records: make(map[string][]*kgo.Record),
		sizes:   make(map[string]int),
		cuts:    make(map[string]*kgo.Record),
		newest:  newest,
	}
	for _, ranges := range batches {
		failed, err := fetch(ctx, conn, ranges, held.hold)
		if err != nil {
			return nil, false, err
		}
		for topic, err := range failed {
			if errs[topic] == nil {
				errs[topic] = err
			}
		}
		if held.full && !newest {
			break
		}
	}
	return held.records, held.full, nil
}

// heldRecords holds records of at most sampleByteLimit bytes for fetchSamples.
type heldRecords struct {
	// records and sizes hold the records of each topic and their bytes.
	records map[string][]*kgo.Record
	sizes   map[string]int
	// cuts holds the newest record that each topic dropped.
	cuts map[string]*kgo.Record
	// total is the sum of sizes.
	total int
	// newest makes a full h drop old records in place of new ones.
	newest bool
	// full reports whether h left out a record.
	full bool
}

// drop leaves out r and each held record of its topic that is not newer than r.
func (h *heldRecords) drop(r *kgo.Record) {
	h.full = true
	if h.isCut(r) {
		return
	}
	h.cuts[r.Topic] = r
	rs := h.records[r.Topic]
	kept := rs[:0]
	for _, o := range rs {
		if newestFirst(o, r) < 0 {
			kept = append(kept, o)
			continue
		}
		n := recordSize(o)
		h.sizes[r.Topic] -= n
		h.total -= n
	}
	clear(rs[len(kept):])
	h.records[r.Topic] = kept
}

// isCut reports whether the topic of r dropped a record newer than r.
func (h *heldRecords) isCut(r *kgo.Record) bool {
	cut := h.cuts[r.Topic]
	return cut != nil && newestFirst(r, cut) > 0
}

// hold adds r, and drops records to stay in the limit.
func (h *heldRecords) hold(r *kgo.Record) {
	size := recordSize(r)
	if !h.newest && (h.full || h.total+size > sampleByteLimit) {
		h.full = true
		return
	}
	if h.newest && size > sampleByteLimit {
		h.drop(r)
		return
	}
	if h.isCut(r) {
		h.full = true
		return
	}
	h.records[r.Topic] = append(h.records[r.Topic], r)
	h.sizes[r.Topic] += size
	h.total += size
	for h.total > sampleByteLimit {
		rs := h.records[largestTopic(h.sizes)]
		h.drop(rs[oldestOf(rs)])
	}
}

// largestTopic returns the topic of sizes that holds the most bytes. A tie goes to the
// first topic by name.
func largestTopic(sizes map[string]int) string {
	var (
		largest string
		most    = -1
	)
	for topic, n := range sizes {
		if n > most || n == most && topic < largest {
			largest, most = topic, n
		}
	}
	return largest
}

// oldestOf returns the index of the record of rs that newestFirst orders last.
func oldestOf(rs []*kgo.Record) int {
	oldest := 0
	for i, r := range rs {
		if newestFirst(r, rs[oldest]) > 0 {
			oldest = i
		}
	}
	return oldest
}

// byOffset orders records by partition, then by offset.
func byOffset(a, b *kgo.Record) int {
	return cmp.Or(
		cmp.Compare(a.Partition, b.Partition),
		cmp.Compare(a.Offset, b.Offset),
	)
}

// newestFirst orders records by time, newest first, then by partition, then by
// offset, newest first.
func newestFirst(a, b *kgo.Record) int {
	return cmp.Or(
		b.Timestamp.Compare(a.Timestamp),
		cmp.Compare(a.Partition, b.Partition),
		cmp.Compare(b.Offset, a.Offset),
	)
}

// shapeTopic sets the shapes of t from rs, the records sampled from it, and returns the
// sampled form of each record.
func shapeTopic(t *sampledTopic, rs []*kgo.Record) []sampledRecord {
	sampled := make([]sampledRecord, len(rs))
	docs := make([]xjson.Document, len(rs))
	for j, r := range rs {
		rec := newSampledRecord(r)
		sampled[j] = rec
		docs[j] = xjson.Document{Source: rec.Key, Data: r.Value, Time: rec.Time}
	}
	var samples []driver.Sample
	t.Shapes, samples = driver.Infer(docs, formatOf)
	for j, s := range samples {
		sampled[j].Format, sampled[j].Payload, sampled[j].Truncated = s.Format,
			s.Payload, s.Truncated
	}
	return sampled
}

// recordSize returns the bytes of the key, value, and headers of r.
func recordSize(r *kgo.Record) int {
	n := len(r.Key) + len(r.Value)
	for _, h := range r.Headers {
		n += len(h.Key) + len(h.Value)
	}
	return n
}

func newSampledRecord(r *kgo.Record) sampledRecord {
	s := sampledRecord{
		Partition: r.Partition,
		Offset:    r.Offset,
		Key:       strings.ToValidUTF8(string(r.Key), "�"),
		Time:      telem.NewTimeStamp(r.Timestamp),
		Headers:   make([]header, len(r.Headers)),
	}
	for i, h := range r.Headers {
		s.Headers[i] = header{
			Key:   h.Key,
			Value: strings.ToValidUTF8(string(h.Value), "�"),
		}
	}
	return s
}

// sampleRanges splits count records of each topic among its partitions, and the records
// of each partition among up to sampleWindows windows spread evenly from its start to
// its end. When newest is true, each partition reads one window of at least one of its
// newest records, and older is true when a window starts after its partition's start.
// Each element of topics holds the partitionRanges of one topic. A partition gives one
// range to each window it reads.
func sampleRanges(
	topics [][]fetchRange,
	count int64,
	newest bool,
) (ranges [][]fetchRange, older bool) {
	windows, least := int64(sampleWindows), int64(0)
	if newest {
		windows, least = 1, 1
	}
	ranges = make([][]fetchRange, windows)
	for _, partitions := range topics {
		n := int64(len(partitions))
		for i, p := range partitions {
			budget := count / n
			if int64(i) < count%n {
				budget++
			}
			budget = max(budget, least)
			older = older || (newest && p.to-p.from > budget)
			for w, r := range partitionWindows(p.from, p.to, budget, windows) {
				r.topic, r.partition = p.topic, p.partition
				ranges[w] = append(ranges[w], r)
			}
		}
	}
	return ranges, older
}

// partitionWindows splits budget records of the offsets from start to end into up to
// windows ranges, spread evenly, the last ending at end. Their sizes differ by at most
// one and sum to budget.
func partitionWindows(start, end, budget, windows int64) []fetchRange {
	if budget <= 0 {
		return nil
	}
	if end-start <= budget {
		return []fetchRange{{from: start, to: end}}
	}
	var (
		n      = min(windows, budget)
		gap    = end - start - budget
		ranges = make([]fetchRange, n)
		read   int64
	)
	for k := range n {
		size := budget / n
		if k < budget%n {
			size++
		}
		from := end - size
		if n > 1 {
			from = start + read + gap*k/(n-1)
		}
		ranges[k] = fetchRange{from: from, to: from + size}
		read += size
	}
	return ranges
}

// fetchRange is the offsets from `from` up to `to` of one partition.
type fetchRange struct {
	topic     string
	partition int32
	from, to  int64
}

// fetch reads the records of ranges with one consumer, with no consumer group and no
// commits, and calls visit with each record in offset order. It skips control records.
// It returns the first error of each topic, once it has read every range or the fetch
// timeout of conn passes. A topic with a range that it did not read in that time gets
// an error.
func fetch(
	ctx context.Context,
	conn probeConnection,
	ranges []fetchRange,
	visit func(*kgo.Record),
) (map[string]error, error) {
	errs := make(map[string]error)
	offsets, ends, left := fetchOffsets(ranges)
	if left == 0 {
		return errs, nil
	}
	// A range of a topic written in transactions can end on a control record, so the
	// client keeps them to see that the range is read.
	cl, err := conn.open(
		kgo.ConsumePartitions(offsets),
		kgo.FetchMaxWait(fetchMaxWait),
		kgo.KeepControlRecords(),
	)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	fetchCtx, cancel := context.WithTimeout(ctx, conn.fetchTimeout)
	defer cancel()
	pollRanges(fetchCtx, cl, ends, left, errs, visit)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for topic, partitions := range ends {
		if len(partitions) > 0 && errs[topic] == nil {
			errs[topic] = errors.Newf(
				"The cluster did not send every record within %s.",
				conn.fetchTimeout,
			)
		}
	}
	return errs, nil
}

// pollRanges polls cl until it has read the left ranges in ends or ctx ends, and
// calls visit with each record before the end of its range. It removes each read range
// from ends and sets the first error of each topic in errs.
func pollRanges(
	ctx context.Context,
	cl *kgo.Client,
	ends map[string]map[int32]int64,
	left int,
	errs map[string]error,
	visit func(*kgo.Record),
) {
	done := func(topic string, partition int32) {
		if _, ok := ends[topic][partition]; ok {
			delete(ends[topic], partition)
			left--
		}
	}
	for left > 0 && ctx.Err() == nil {
		fetches := cl.PollFetches(ctx)
		fetches.EachError(func(topic string, partition int32, err error) {
			if errors.Is(err, context.Canceled) ||
				errors.Is(err, context.DeadlineExceeded) {
				return
			}
			if errs[topic] == nil {
				errs[topic] = err
			}
			done(topic, partition)
		})
		fetches.EachRecord(func(r *kgo.Record) {
			end, ok := ends[r.Topic][r.Partition]
			if !ok {
				return
			}
			if r.Offset < end && !r.Attrs.IsControl() {
				visit(r)
			}
			if r.Offset >= end-1 {
				done(r.Topic, r.Partition)
			}
		})
	}
}

// fetchOffsets returns the first offset and the end offset of each non-empty range,
// by topic and partition, and the number of such ranges.
func fetchOffsets(ranges []fetchRange) (
	offsets map[string]map[int32]kgo.Offset,
	ends map[string]map[int32]int64,
	count int,
) {
	offsets = make(map[string]map[int32]kgo.Offset)
	ends = make(map[string]map[int32]int64)
	for _, r := range ranges {
		if r.from >= r.to {
			continue
		}
		if offsets[r.topic] == nil {
			offsets[r.topic] = make(map[int32]kgo.Offset)
			ends[r.topic] = make(map[int32]int64)
		}
		offsets[r.topic][r.partition] = kgo.NewOffset().At(r.from)
		ends[r.topic][r.partition] = r.to
		count++
	}
	return offsets, ends, count
}
