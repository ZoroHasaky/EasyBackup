package httpapi

import (
	"context"

	"github.com/google/uuid"

	"easybackup/internal/auth"
)

func (s *Server) ListApiTokens(ctx context.Context, _ ListApiTokensRequestObject) (ListApiTokensResponseObject, error) {
	list, err := s.auth.ListAPITokens(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListApiTokens200JSONResponse, len(list))
	for i, t := range list {
		out[i] = toAPIToken(t)
	}
	return out, nil
}

func (s *Server) CreateApiToken(ctx context.Context, req CreateApiTokenRequestObject) (CreateApiTokenResponseObject, error) {
	t, token, err := s.auth.CreateAPIToken(ctx, req.Body.Name)
	if err != nil {
		return nil, err
	}
	a := toAPIToken(t)
	return CreateApiToken201JSONResponse{Id: a.Id, Name: a.Name, Prefix: a.Prefix, CreatedAt: a.CreatedAt, Token: token}, nil
}

func (s *Server) DeleteApiToken(ctx context.Context, req DeleteApiTokenRequestObject) (DeleteApiTokenResponseObject, error) {
	if err := s.auth.DeleteAPIToken(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return DeleteApiToken204Response{}, nil
}

func toAPIToken(t auth.APIToken) ApiToken {
	id, _ := uuid.Parse(t.ID)
	return ApiToken{Id: id, Name: t.Name, Prefix: t.Prefix, CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt}
}
