package httpapi

import (
	"context"
	"net/http"

	"rag-assistant/server/internal/auth"
)

func (s *server) GetSetupStatus(ctx context.Context, _ GetSetupStatusRequestObject) (GetSetupStatusResponseObject, error) {
	required, err := s.auth.SetupRequired(ctx)
	if err != nil {
		return nil, err
	}
	return GetSetupStatus200JSONResponse{SetupRequired: required}, nil
}

func (s *server) Setup(ctx context.Context, req SetupRequestObject) (SetupResponseObject, error) {
	u, token, err := s.auth.Setup(ctx, req.Body.Email, req.Body.Password)
	if err != nil {
		return nil, err
	}
	return Setup201JSONResponse{Body: toUser(u), Headers: Setup201ResponseHeaders{SetCookie: s.cookie(token, int(auth.SessionTTL.Seconds()))}}, nil
}

func (s *server) Login(ctx context.Context, req LoginRequestObject) (LoginResponseObject, error) {
	u, token, err := s.auth.Login(ctx, req.Body.Email, req.Body.Password)
	if err != nil {
		return nil, err
	}
	return Login200JSONResponse{Body: toUser(u), Headers: Login200ResponseHeaders{SetCookie: s.cookie(token, int(auth.SessionTTL.Seconds()))}}, nil
}

func (s *server) Logout(ctx context.Context, req LogoutRequestObject) (LogoutResponseObject, error) {
	if req.Params.RagSession != nil {
		if err := s.auth.Logout(ctx, *req.Params.RagSession); err != nil {
			return nil, err
		}
	}
	return Logout204Response{Headers: Logout204ResponseHeaders{SetCookie: s.cookie("", -1)}}, nil
}

func (s *server) GetMe(ctx context.Context, _ GetMeRequestObject) (GetMeResponseObject, error) {
	return GetMe200JSONResponse(toUser(currentUser(ctx))), nil
}

// cookie builds the session cookie; maxAge < 0 deletes it.
func (s *server) cookie(token string, maxAge int) *string {
	c := (&http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	}).String()
	return &c
}

func (s *server) AcceptInvite(ctx context.Context, req AcceptInviteRequestObject) (AcceptInviteResponseObject, error) {
	u, token, err := s.auth.AcceptInvite(ctx, req.Body.Token, req.Body.Password)
	if err != nil {
		return nil, err
	}
	return AcceptInvite200JSONResponse{Body: toUser(u), Headers: AcceptInvite200ResponseHeaders{SetCookie: s.cookie(token, int(auth.SessionTTL.Seconds()))}}, nil
}

func toUser(u auth.User) User {
	return User{Id: u.ID, Email: u.Email, Role: Role(u.Role), Status: UserStatus(u.Status), CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt}
}
