package httpapi

import (
	"context"

	"rag-assistant/server/internal/auth"
)

func (s *server) ListUsers(ctx context.Context, req ListUsersRequestObject) (ListUsersResponseObject, error) {
	limit := 50
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	users, next, err := s.auth.ListUsers(ctx, req.Params.Cursor, limit)
	if err != nil {
		return nil, err
	}
	page := UserPage{Items: make([]User, len(users)), NextCursor: next}
	for i, u := range users {
		page.Items[i] = toUser(u)
	}
	return ListUsers200JSONResponse(page), nil
}

func (s *server) CreateUser(ctx context.Context, req CreateUserRequestObject) (CreateUserResponseObject, error) {
	u, inv, err := s.auth.CreateUser(ctx, req.Body.Email, auth.Role(req.Body.Role), req.Body.Password)
	if err != nil {
		return nil, err
	}
	out := CreatedUser{User: toUser(u)}
	if inv != nil {
		out.Invite = toInvite(*inv)
	}
	return CreateUser201JSONResponse(out), nil
}

func (s *server) UpdateUser(ctx context.Context, req UpdateUserRequestObject) (UpdateUserResponseObject, error) {
	u, err := s.auth.UpdateUser(ctx, req.Id, (*auth.Role)(req.Body.Role), (*auth.Status)(req.Body.Status))
	if err != nil {
		return nil, err
	}
	return UpdateUser200JSONResponse(toUser(u)), nil
}

func (s *server) RegenerateInvite(ctx context.Context, req RegenerateInviteRequestObject) (RegenerateInviteResponseObject, error) {
	inv, err := s.auth.RegenerateInvite(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return RegenerateInvite200JSONResponse(*toInvite(inv)), nil
}

// toInvite puts the token in the fragment, which browsers never send, so it stays out of access logs.
func toInvite(inv auth.Invite) *Invite {
	return &Invite{Path: "/invite#" + inv.Token, ExpiresAt: inv.ExpiresAt}
}
