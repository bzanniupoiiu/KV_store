package services

import (
	"context"
	"google.golang.org/grpc/metadata"
)

func AppendBearerTokenToContext(ctx context.Context, accessToken string) context.Context { //把 access token 放进 context，这一步是鉴权相关，如果 token 不对，gRPC 请求可能会被拦截器拒绝
	md := metadata.Pairs("Authorization", "Bearer "+accessToken)
	return metadata.NewOutgoingContext(ctx, md)
}