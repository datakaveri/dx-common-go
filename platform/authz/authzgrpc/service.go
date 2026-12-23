package authzgrpc

import (
	"context"

	"google.golang.org/grpc"

	authzpb "github.com/datakaveri/dx-common-go/internal/grpc/authzpb"
	"github.com/datakaveri/dx-common-go/platform/authz/decision"
	"github.com/datakaveri/dx-common-go/platform/errors"
	dxgrpc "github.com/datakaveri/dx-common-go/platform/grpc"
)

// Evaluator is implemented by a Policy Decision Point (PDP) that serves
// AuthZEN evaluations over gRPC.
type Evaluator interface {
	// Evaluate runs a single access evaluation.
	Evaluate(ctx context.Context, req decision.EvaluationRequest) (*decision.EvaluationResponse, error)
	// EvaluateBatch runs an ordered slice of access evaluations.
	EvaluateBatch(ctx context.Context, reqs []decision.EvaluationRequest) ([]decision.EvaluationResponse, error)
}

// Register mounts an Evaluator on a gRPC server (typically inside the
// Registrar callback passed to platform/grpc/server.New).
func Register(s grpc.ServiceRegistrar, eval Evaluator) {
	authzpb.RegisterAuthorizationServiceServer(s, &serverAdapter{eval: eval})
}

type serverAdapter struct {
	authzpb.UnimplementedAuthorizationServiceServer
	eval Evaluator
}

func (s *serverAdapter) Evaluate(ctx context.Context, in *authzpb.EvaluationRequest) (*authzpb.EvaluationResponse, error) {
	resp, err := s.eval.Evaluate(ctx, requestFromProto(in))
	if err != nil {
		return nil, dxgrpc.Status(err)
	}
	return responseToProto(resp), nil
}

func (s *serverAdapter) EvaluateBatch(ctx context.Context, in *authzpb.EvaluationsRequest) (*authzpb.EvaluationsResponse, error) {
	var reqs []decision.EvaluationRequest
	if in != nil {
		reqs = make([]decision.EvaluationRequest, len(in.Evaluations))
		for i, item := range in.Evaluations {
			reqs[i] = requestFromProto(item)
		}
	}
	resps, err := s.eval.EvaluateBatch(ctx, reqs)
	if err != nil {
		return nil, dxgrpc.Status(err)
	}
	out := make([]*authzpb.EvaluationResponse, len(resps))
	for i := range resps {
		out[i] = responseToProto(&resps[i])
	}
	return &authzpb.EvaluationsResponse{Evaluations: out}, nil
}

// Client is a typed gRPC client for hot-path Policy Enforcement Point (PEP)
// calls against an AuthZEN PDP. Safe for concurrent use.
type Client struct {
	raw authzpb.AuthorizationServiceClient
}

// NewClient wraps an established gRPC connection (from platform/grpc/client.Dial).
func NewClient(cc grpc.ClientConnInterface) *Client {
	return &Client{raw: authzpb.NewAuthorizationServiceClient(cc)}
}

// Evaluate performs a single AuthZEN Access Evaluation over gRPC.
func (c *Client) Evaluate(ctx context.Context, req decision.EvaluationRequest, opts ...grpc.CallOption) (*decision.EvaluationResponse, error) {
	pbReq, err := requestToProto(req)
	if err != nil {
		return nil, errors.Validation("invalid evaluation request properties").WithCause(err)
	}
	pbResp, err := c.raw.Evaluate(ctx, pbReq, opts...)
	if err != nil {
		return nil, dxgrpc.FromStatus(err)
	}
	out := responseFromProto(pbResp)
	if out == nil {
		out = &decision.EvaluationResponse{}
	}
	return out, nil
}

// EvaluateBatch performs an ordered batch of AuthZEN evaluations over gRPC.
func (c *Client) EvaluateBatch(ctx context.Context, reqs []decision.EvaluationRequest, opts ...grpc.CallOption) ([]decision.EvaluationResponse, error) {
	pbReqs := make([]*authzpb.EvaluationRequest, len(reqs))
	for i, r := range reqs {
		pb, err := requestToProto(r)
		if err != nil {
			return nil, errors.Validation("invalid evaluation request properties").WithCause(err)
		}
		pbReqs[i] = pb
	}
	pbResp, err := c.raw.EvaluateBatch(ctx, &authzpb.EvaluationsRequest{Evaluations: pbReqs}, opts...)
	if err != nil {
		return nil, dxgrpc.FromStatus(err)
	}
	if pbResp == nil {
		return nil, nil
	}
	out := make([]decision.EvaluationResponse, len(pbResp.Evaluations))
	for i, item := range pbResp.Evaluations {
		if r := responseFromProto(item); r != nil {
			out[i] = *r
		}
	}
	return out, nil
}
