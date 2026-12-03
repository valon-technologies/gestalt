package gestalt

import (
	"context"

	proto "github.com/valon-technologies/gestalt/server/rpc/protov1/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type secretsServer struct {
	proto.UnimplementedSecretsServer
	secrets SecretsProvider
}

func newSecretsProviderServer(secrets SecretsProvider) *secretsServer {
	return &secretsServer{secrets: secrets}
}

func (s *secretsServer) GetSecret(ctx context.Context, req *proto.GetSecretRequest) (*proto.GetSecretResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	value, err := s.secrets.GetSecret(ctx, req.GetName())
	if err != nil {
		return nil, providerRPCError("get secret", err)
	}
	return &proto.GetSecretResponse{Value: value}, nil
}

func (s *secretsServer) PutSecret(ctx context.Context, req *proto.PutSecretRequest) (*proto.PutSecretResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	writer, ok := s.secrets.(SecretWriter)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "secrets provider does not support put secret")
	}
	if err := writer.PutSecret(ctx, req.GetName(), req.GetCiphertext()); err != nil {
		return nil, providerRPCError("put secret", err)
	}
	return &proto.PutSecretResponse{}, nil
}
