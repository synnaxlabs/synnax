// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package fake runs an in-process Sift server for tests. It keeps what Sift keeps:
// ingestion configs, assets, runs, and the last value at each timestamp of each
// channel.
package fake

import (
	"context"
	"io"
	"maps"
	"net"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	assetsv1 "github.com/sift-stack/sift/go/gen/sift/assets/v1"
	typev1 "github.com/sift-stack/sift/go/gen/sift/common/type/v1"
	ingestv1 "github.com/sift-stack/sift/go/gen/sift/ingest/v1"
	ingestionconfigsv2 "github.com/sift-stack/sift/go/gen/sift/ingestion_configs/v2"
	pingv1 "github.com/sift-stack/sift/go/gen/sift/ping/v1"
	runsv2 "github.com/sift-stack/sift/go/gen/sift/runs/v2"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Config configures a Server.
type Config struct {
	// Address is the host and port the Server listens on. An empty Address picks a free
	// local port.
	Address string
	// APIKey is the bearer token every call must carry. An empty APIKey accepts every
	// call.
	APIKey string
	// Assets are the names of assets that exist before any ingestion config creates
	// one.
	Assets []string
}

// Point is one value Sift stores for a channel.
type Point struct {
	// Time is the timestamp of the value.
	Time time.Time
	// Value is the Go value of the sample: float64, float32, bool, int32, uint32,
	// int64, uint64, string, or []byte.
	Value any
}

type ingestionConfig struct {
	*ingestionconfigsv2.IngestionConfig
	asset string
	flows map[string]*ingestionconfigsv2.FlowConfig
}

type channelKey struct{ asset, channel string }

// Server is an in-process Sift server. Its methods are safe for concurrent use.
type Server struct {
	ingestv1.UnimplementedIngestServiceServer
	ingestionconfigsv2.UnimplementedIngestionConfigServiceServer
	pingv1.UnimplementedPingServiceServer
	assetsv1.UnimplementedAssetServiceServer
	runsv2.UnimplementedRunServiceServer
	cfg      Config
	grpc     *grpc.Server
	listener net.Listener
	served   chan error
	// mu guards every field below it.
	mu        sync.Mutex
	configs   []ingestionConfig
	points    map[channelKey]map[time.Time]any
	invalid   []*ingestv1.IngestWithConfigDataStreamRequest
	confirmed int
	received  int
	streams   int
	failures  []error
	paused    chan struct{}
	pauseAt   int
	runs      []*runsv2.Run
	runsHeld  chan struct{}
	runFails  []error
	updFails  []error
	runReject error
	updReject error
	cfgFails  []error
}

var (
	_ ingestv1.IngestServiceServer                    = (*Server)(nil)
	_ ingestionconfigsv2.IngestionConfigServiceServer = (*Server)(nil)
	_ pingv1.PingServiceServer                        = (*Server)(nil)
	_ assetsv1.AssetServiceServer                     = (*Server)(nil)
	_ runsv2.RunServiceServer                         = (*Server)(nil)
)

// Open starts a Server. The caller must Close it.
func Open(cfg Config) (*Server, error) {
	address := cfg.Address
	if address == "" {
		address = "127.0.0.1:0"
	}
	lis, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:      cfg,
		listener: lis,
		points:   make(map[channelKey]map[time.Time]any),
	}
	s.grpc = grpc.NewServer(
		// A fixed window stops gRPC from growing it, so a paused stream backs up its
		// client after 64 KiB.
		grpc.InitialWindowSize(64<<10),
		grpc.ChainUnaryInterceptor(s.authorizeUnary),
		grpc.ChainStreamInterceptor(s.authorizeStream),
	)
	ingestv1.RegisterIngestServiceServer(s.grpc, s)
	ingestionconfigsv2.RegisterIngestionConfigServiceServer(s.grpc, s)
	pingv1.RegisterPingServiceServer(s.grpc, s)
	assetsv1.RegisterAssetServiceServer(s.grpc, s)
	runsv2.RegisterRunServiceServer(s.grpc, s)
	s.served = make(chan error, 1)
	go func() { s.served <- s.grpc.Serve(lis) }()
	return s, nil
}

// Address returns the host and port the Server listens on.
func (s *Server) Address() string { return s.listener.Addr().String() }

// Close stops the Server and ends every open call.
func (s *Server) Close() error {
	s.Resume()
	s.grpc.Stop()
	// Serve returns ErrServerStopped when Stop runs before it starts.
	if err := <-s.served; !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

// Points returns the values Sift stores for the channel of the asset, in time order.
func (s *Server) Points(asset, channel string) []Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := s.points[channelKey{asset: asset, channel: channel}]
	points := make([]Point, 0, len(stored))
	for t, v := range stored {
		points = append(points, Point{Time: t, Value: v})
	}
	slices.SortFunc(points, func(a, b Point) int { return a.Time.Compare(b.Time) })
	return points
}

// IngestionConfigs returns every ingestion config created on the Server.
func (s *Server) IngestionConfigs() []*ingestionconfigsv2.IngestionConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	configs := make([]*ingestionconfigsv2.IngestionConfig, len(s.configs))
	for i, c := range s.configs {
		configs[i] = c.IngestionConfig
	}
	return configs
}

// FlowNames returns the name of each flow created on asset, in rising order.
func (s *Server) FlowNames(asset string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for _, c := range s.configs {
		if c.asset == asset {
			names = slices.AppendSeq(names, maps.Keys(c.flows))
		}
	}
	slices.Sort(names)
	return names
}

// Invalid returns the requests that did not match their ingestion config. Sift sends
// these to its dead letter queue instead of storing them.
func (s *Server) Invalid() []*ingestv1.IngestWithConfigDataStreamRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.invalid)
}

// Confirmed returns how many ingest streams the Server has confirmed.
func (s *Server) Confirmed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.confirmed
}

// Received returns how many ingest requests the Server has read, confirmed or not.
func (s *Server) Received() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.received
}

// Streams returns how many ingest streams clients have opened.
func (s *Server) Streams() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams
}

// Fail makes each of the next ingest streams end with one of errs, in order. A failed
// stream stores none of its values.
func (s *Server) Fail(errs ...error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, errs...)
}

// Runs returns every run created on the Server.
func (s *Server) Runs() []*runsv2.Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.runs)
}

// FailRuns makes each of the next calls to CreateAdhocRun return one of errs, in
// order.
func (s *Server) FailRuns(errs ...error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runFails = append(s.runFails, errs...)
}

// FailRunUpdates makes each of the next calls to UpdateRun return one of errs, in
// order.
func (s *Server) FailRunUpdates(errs ...error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updFails = append(s.updFails, errs...)
}

// RejectRuns makes every call to CreateAdhocRun return err, until a call with nil. The
// errors of FailRuns return first.
func (s *Server) RejectRuns(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runReject = err
}

// RejectRunUpdates makes every call to UpdateRun return err, until a call with nil.
// The errors of FailRunUpdates return first.
func (s *Server) RejectRunUpdates(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updReject = err
}

// FailConfigs makes each of the next calls to CreateIngestionConfig return one of
// errs, in order.
func (s *Server) FailConfigs(errs ...error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfgFails = append(s.cfgFails, errs...)
}

// Pause stops ingest streams from reading requests until Resume, so clients back up.
func (s *Server) Pause() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused == nil {
		s.paused = make(chan struct{})
	}
}

// PauseAt pauses the Server, as Pause does, once it has read count ingest requests.
func (s *Server) PauseAt(count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pauseAt = count
	s.tryPauseAt()
}

// tryPauseAt must be called with mu held.
func (s *Server) tryPauseAt() {
	if s.pauseAt == 0 || s.received < s.pauseAt {
		return
	}
	s.pauseAt = 0
	if s.paused == nil {
		s.paused = make(chan struct{})
	}
}

// Resume lets ingest streams read requests again.
func (s *Server) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused != nil {
		close(s.paused)
		s.paused = nil
	}
}

// PauseRuns holds each call to CreateAdhocRun until ResumeRuns or until its client
// cancels it.
func (s *Server) PauseRuns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runsHeld == nil {
		s.runsHeld = make(chan struct{})
	}
}

// ResumeRuns lets calls to CreateAdhocRun continue.
func (s *Server) ResumeRuns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runsHeld != nil {
		close(s.runsHeld)
		s.runsHeld = nil
	}
}

// CreateIngestionConfig implements ingestionconfigsv2.IngestionConfigServiceServer.
func (s *Server) CreateIngestionConfig(
	_ context.Context,
	req *ingestionconfigsv2.CreateIngestionConfigRequest,
) (*ingestionconfigsv2.CreateIngestionConfigResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cfgFails) > 0 {
		err := s.cfgFails[0]
		s.cfgFails = s.cfgFails[1:]
		return nil, err
	}
	if req.AssetName == "" {
		return nil, status.Error(codes.InvalidArgument, "asset_name is required")
	}
	if req.ClientKey != "" {
		for _, c := range s.configs {
			if c.ClientKey == req.ClientKey {
				return nil, status.Errorf(
					codes.AlreadyExists, "client key %q already exists", req.ClientKey,
				)
			}
		}
	}
	cfg := ingestionConfig{
		IngestionConfig: &ingestionconfigsv2.IngestionConfig{
			IngestionConfigId: "ingestion-config-" + strconv.Itoa(len(s.configs)+1),
			AssetId:           "asset-" + req.AssetName,
			ClientKey:         req.ClientKey,
		},
		asset: req.AssetName,
		flows: make(map[string]*ingestionconfigsv2.FlowConfig, len(req.Flows)),
	}
	for _, f := range req.Flows {
		if _, ok := cfg.flows[f.Name]; ok {
			return nil, status.Errorf(
				codes.InvalidArgument,
				"duplicate flow %q",
				f.Name,
			)
		}
		cfg.flows[f.Name] = f
	}
	s.configs = append(s.configs, cfg)
	return &ingestionconfigsv2.CreateIngestionConfigResponse{
		IngestionConfig: cfg.IngestionConfig,
	}, nil
}

var equalsFilter = regexp.MustCompile(`^(\w+)\s*==\s*("(?:[^"\\]|\\.)*")$`)

// parseFilter returns the value that filter requires field to equal, or nil for an
// empty filter. It understands one filter of the form `<field> == "<value>"`.
func parseFilter(filter, field string) (*string, error) {
	if filter == "" {
		return nil, nil
	}
	m := equalsFilter.FindStringSubmatch(filter)
	if m == nil || m[1] != field {
		return nil, status.Errorf(codes.InvalidArgument, "bad filter %q", filter)
	}
	value, err := strconv.Unquote(m[2])
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "bad filter %q", filter)
	}
	return &value, nil
}

// ListIngestionConfigs implements ingestionconfigsv2.IngestionConfigServiceServer. It
// understands an empty filter and the filter `client_key == "<key>"`.
func (s *Server) ListIngestionConfigs(
	_ context.Context,
	req *ingestionconfigsv2.ListIngestionConfigsRequest,
) (*ingestionconfigsv2.ListIngestionConfigsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, err := parseFilter(req.Filter, "client_key")
	if err != nil {
		return nil, err
	}
	res := &ingestionconfigsv2.ListIngestionConfigsResponse{}
	for _, c := range s.configs {
		if key == nil || c.ClientKey == *key {
			res.IngestionConfigs = append(res.IngestionConfigs, c.IngestionConfig)
		}
	}
	return res, nil
}

// Ping implements pingv1.PingServiceServer.
func (s *Server) Ping(
	context.Context,
	*pingv1.PingRequest,
) (*pingv1.PingResponse, error) {
	return &pingv1.PingResponse{Response: "pong"}, nil
}

// assetNames returns the sorted names of every asset. s.mu must be held.
func (s *Server) assetNames() []string {
	names := slices.Clone(s.cfg.Assets)
	for _, c := range s.configs {
		names = append(names, c.asset)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// ListAssets implements assetsv1.AssetServiceServer. It lists the assets in
// Config.Assets and the assets of each ingestion config by name, in pages of
// PageSize.
func (s *Server) ListAssets(
	_ context.Context,
	req *assetsv1.ListAssetsRequest,
) (*assetsv1.ListAssetsResponse, error) {
	s.mu.Lock()
	names := s.assetNames()
	s.mu.Unlock()
	start := 0
	if req.PageToken != "" {
		var err error
		start, err = strconv.Atoi(req.PageToken)
		if err != nil || start < 0 || start > len(names) {
			return nil, status.Errorf(
				codes.InvalidArgument,
				"bad page token %q",
				req.PageToken,
			)
		}
	}
	size := int(req.PageSize)
	if size == 0 {
		size = 50
	}
	end := min(start+size, len(names))
	res := &assetsv1.ListAssetsResponse{}
	for _, name := range names[start:end] {
		res.Assets = append(
			res.Assets,
			&assetsv1.Asset{AssetId: "asset-" + name, Name: name},
		)
	}
	if end < len(names) {
		res.NextPageToken = strconv.Itoa(end)
	}
	return res, nil
}

// IngestWithConfigDataStream implements ingestv1.IngestServiceServer. It stores the
// values of a stream only when the client half-closes it, and then confirms it with
// an empty response.
func (s *Server) IngestWithConfigDataStream(
	stream ingestv1.IngestService_IngestWithConfigDataStreamServer,
) error {
	s.mu.Lock()
	s.streams++
	s.mu.Unlock()
	var received []*ingestv1.IngestWithConfigDataStreamRequest
	for {
		if err := s.wait(stream.Context(), &s.paused); err != nil {
			return err
		}
		req, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.received++
		s.tryPauseAt()
		s.mu.Unlock()
		received = append(received, req)
	}
	s.mu.Lock()
	if len(s.failures) > 0 {
		err := s.failures[0]
		s.failures = s.failures[1:]
		s.mu.Unlock()
		return err
	}
	for _, req := range received {
		s.store(req)
	}
	s.confirmed++
	s.mu.Unlock()
	return stream.SendAndClose(&ingestv1.IngestWithConfigDataStreamResponse{})
}

// wait returns when the channel at held is nil or closed, or when ctx is done.
func (s *Server) wait(ctx context.Context, held *chan struct{}) error {
	s.mu.Lock()
	ch := *held
	s.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// store must be called with mu held.
func (s *Server) store(req *ingestv1.IngestWithConfigDataStreamRequest) {
	idx := slices.IndexFunc(s.configs, func(c ingestionConfig) bool {
		return c.IngestionConfigId == req.IngestionConfigId
	})
	if idx < 0 {
		s.invalid = append(s.invalid, req)
		return
	}
	cfg := s.configs[idx]
	flow, ok := cfg.flows[req.Flow]
	if !ok || len(flow.Channels) != len(req.ChannelValues) || req.Timestamp == nil {
		s.invalid = append(s.invalid, req)
		return
	}
	values := make([]any, len(req.ChannelValues))
	for i, v := range req.ChannelValues {
		value, valid := decode(flow.Channels[i].DataType, v)
		if !valid {
			s.invalid = append(s.invalid, req)
			return
		}
		values[i] = value
	}
	t := req.Timestamp.AsTime()
	for i, v := range values {
		if v == nil {
			continue
		}
		key := channelKey{asset: cfg.asset, channel: flow.Channels[i].Name}
		if s.points[key] == nil {
			s.points[key] = make(map[time.Time]any)
		}
		s.points[key][t] = v
	}
}

// decode returns the Go value of v, nil for an empty value, and whether v matches dt.
func decode(
	dt typev1.ChannelDataType,
	v *ingestv1.IngestWithConfigDataChannelValue,
) (any, bool) {
	switch t := v.Type.(type) {
	case *ingestv1.IngestWithConfigDataChannelValue_Empty:
		return nil, true
	case *ingestv1.IngestWithConfigDataChannelValue_Double:
		return t.Double, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_DOUBLE
	case *ingestv1.IngestWithConfigDataChannelValue_Float:
		return t.Float, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_FLOAT
	case *ingestv1.IngestWithConfigDataChannelValue_Bool:
		return t.Bool, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_BOOL
	case *ingestv1.IngestWithConfigDataChannelValue_Int32:
		return t.Int32, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_INT_32
	case *ingestv1.IngestWithConfigDataChannelValue_Uint32:
		return t.Uint32, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_UINT_32
	case *ingestv1.IngestWithConfigDataChannelValue_Int64:
		return t.Int64, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_INT_64
	case *ingestv1.IngestWithConfigDataChannelValue_Uint64:
		return t.Uint64, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_UINT_64
	case *ingestv1.IngestWithConfigDataChannelValue_String_:
		return t.String_, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_STRING
	case *ingestv1.IngestWithConfigDataChannelValue_Bytes:
		return t.Bytes, dt == typev1.ChannelDataType_CHANNEL_DATA_TYPE_BYTES
	default:
		return nil, false
	}
}

func (s *Server) authorize(ctx context.Context) error {
	if s.cfg.APIKey == "" {
		return nil
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if slices.Contains(md.Get("authorization"), "Bearer "+s.cfg.APIKey) {
		return nil
	}
	return status.Error(codes.Unauthenticated, "invalid API key")
}

func (s *Server) authorizeUnary(
	ctx context.Context,
	req any,
	_ *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (any, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

func (s *Server) authorizeStream(
	srv any,
	ss grpc.ServerStream,
	_ *grpc.StreamServerInfo,
	handler grpc.StreamHandler,
) error {
	if err := s.authorize(ss.Context()); err != nil {
		return err
	}
	return handler(srv, ss)
}

// CreateAdhocRun implements runsv2.RunServiceServer.
func (s *Server) CreateAdhocRun(
	ctx context.Context,
	req *runsv2.CreateAdhocRunRequest,
) (*runsv2.CreateAdhocRunResponse, error) {
	if err := s.wait(ctx, &s.runsHeld); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runFails) > 0 {
		err := s.runFails[0]
		s.runFails = s.runFails[1:]
		return nil, err
	}
	if s.runReject != nil {
		return nil, s.runReject
	}
	if err := checkRun(req.Name, req.StartTime, req.StopTime); err != nil {
		return nil, err
	}
	assets := s.assetNames()
	for _, id := range req.AssetIds {
		if !slices.ContainsFunc(assets, func(name string) bool {
			return "asset-"+name == id
		}) {
			return nil, status.Errorf(codes.NotFound, "asset %q not found", id)
		}
	}
	if req.ClientKey != nil {
		for _, r := range s.runs {
			if r.ClientKey != nil && *r.ClientKey == *req.ClientKey {
				return nil, status.Errorf(
					codes.AlreadyExists,
					"client key %q already exists",
					*req.ClientKey,
				)
			}
		}
	}
	run := &runsv2.Run{
		RunId:     "run-" + strconv.Itoa(len(s.runs)+1),
		Name:      req.Name,
		StartTime: req.StartTime,
		StopTime:  req.StopTime,
		AssetIds:  req.AssetIds,
		Tags:      req.Tags,
		ClientKey: req.ClientKey,
	}
	s.runs = append(s.runs, run)
	return &runsv2.CreateAdhocRunResponse{Run: run}, nil
}

// ListRuns implements runsv2.RunServiceServer. It understands an empty filter and the
// filter `client_key == "<key>"`, and returns every match in one page.
func (s *Server) ListRuns(
	_ context.Context,
	req *runsv2.ListRunsRequest,
) (*runsv2.ListRunsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, err := parseFilter(req.Filter, "client_key")
	if err != nil {
		return nil, err
	}
	res := &runsv2.ListRunsResponse{}
	for _, r := range s.runs {
		if key == nil || (r.ClientKey != nil && *r.ClientKey == *key) {
			res.Runs = append(res.Runs, r)
		}
	}
	return res, nil
}

// UpdateRun implements runsv2.RunServiceServer. It updates the name, start_time,
// stop_time, and tags fields that the update mask names, and rejects the values that
// CreateAdhocRun rejects.
func (s *Server) UpdateRun(
	_ context.Context,
	req *runsv2.UpdateRunRequest,
) (*runsv2.UpdateRunResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.updFails) > 0 {
		err := s.updFails[0]
		s.updFails = s.updFails[1:]
		return nil, err
	}
	if s.updReject != nil {
		return nil, s.updReject
	}
	if req.Run == nil || req.UpdateMask == nil {
		return nil, status.Error(
			codes.InvalidArgument,
			"run and update_mask are required",
		)
	}
	i := slices.IndexFunc(s.runs, func(r *runsv2.Run) bool {
		return r.RunId == req.Run.RunId
	})
	if i < 0 {
		return nil, status.Errorf(codes.NotFound, "run %q not found", req.Run.RunId)
	}
	run := proto.CloneOf(s.runs[i])
	for _, path := range req.UpdateMask.Paths {
		switch path {
		case "name":
			run.Name = req.Run.Name
		case "start_time":
			run.StartTime = req.Run.StartTime
		case "stop_time":
			run.StopTime = req.Run.StopTime
		case "tags":
			run.Tags = req.Run.Tags
		default:
			return nil, status.Errorf(codes.InvalidArgument, "cannot update %q", path)
		}
	}
	if err := checkRun(run.Name, run.StartTime, run.StopTime); err != nil {
		return nil, err
	}
	s.runs[i] = run
	return &runsv2.UpdateRunResponse{Run: run}, nil
}

// checkRun returns the error Sift gives for a run with no name, or with a span that
// does not stop after it starts.
func checkRun(name string, start, stop *timestamppb.Timestamp) error {
	if name == "" {
		return status.Error(codes.InvalidArgument, "name is required")
	}
	if start == nil || stop == nil || !start.AsTime().Before(stop.AsTime()) {
		return status.Error(
			codes.InvalidArgument,
			"start_time must be before stop_time",
		)
	}
	return nil
}
