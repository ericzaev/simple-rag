package httpapi

import (
	"context"

	"rag-assistant/server/internal/provider"
)

func (s *server) ListProviders(ctx context.Context, _ ListProvidersRequestObject) (ListProvidersResponseObject, error) {
	ps, err := s.providers.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := ProviderList{Items: make([]Provider, len(ps))}
	for i, p := range ps {
		out.Items[i] = toProvider(p)
	}
	return ListProviders200JSONResponse(out), nil
}

func (s *server) CreateProvider(ctx context.Context, req CreateProviderRequestObject) (CreateProviderResponseObject, error) {
	p, err := s.providers.CreateProvider(ctx, provider.ProviderInput{Name: req.Body.Name, BaseURL: req.Body.BaseUrl, APIKey: req.Body.ApiKey})
	if err != nil {
		return nil, err
	}
	return CreateProvider201JSONResponse(toProvider(p)), nil
}

func (s *server) UpdateProvider(ctx context.Context, req UpdateProviderRequestObject) (UpdateProviderResponseObject, error) {
	p, err := s.providers.UpdateProvider(ctx, req.Id, provider.ProviderInput{Name: req.Body.Name, BaseURL: req.Body.BaseUrl, APIKey: req.Body.ApiKey})
	if err != nil {
		return nil, err
	}
	return UpdateProvider200JSONResponse(toProvider(p)), nil
}

func (s *server) DeleteProvider(ctx context.Context, req DeleteProviderRequestObject) (DeleteProviderResponseObject, error) {
	if err := s.providers.DeleteProvider(ctx, req.Id); err != nil {
		return nil, err
	}
	return DeleteProvider204Response{}, nil
}

func (s *server) TestConnection(ctx context.Context, req TestConnectionRequestObject) (TestConnectionResponseObject, error) {
	var key string
	if req.Body.ApiKey != nil {
		key = *req.Body.ApiKey
	}
	return TestConnection200JSONResponse(toConnectionResult(provider.TestConnection(ctx, req.Body.BaseUrl, key))), nil
}

func (s *server) TestProviderConnection(ctx context.Context, req TestProviderConnectionRequestObject) (TestProviderConnectionResponseObject, error) {
	r, err := s.providers.TestProvider(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return TestProviderConnection200JSONResponse(toConnectionResult(r)), nil
}

func (s *server) ListModels(ctx context.Context, req ListModelsRequestObject) (ListModelsResponseObject, error) {
	ms, err := s.providers.ListModels(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	out := ModelList{Items: make([]Model, len(ms))}
	for i, m := range ms {
		out.Items[i] = toModel(m)
	}
	return ListModels200JSONResponse(out), nil
}

func (s *server) CreateModel(ctx context.Context, req CreateModelRequestObject) (CreateModelResponseObject, error) {
	b := req.Body
	m, err := s.providers.CreateModel(ctx, req.Id, provider.ModelInput{
		Name: b.Name, Type: provider.ModelType(b.Type), StructuredOutput: deref(b.StructuredOutput), StreamUsage: deref(b.StreamUsage),
		MaxInputTokens: b.MaxInputTokens, MaxFileSizeBytes: b.MaxFileSizeBytes,
	})
	if err != nil {
		return nil, err
	}
	return CreateModel201JSONResponse(toModel(m)), nil
}

func (s *server) UpdateModel(ctx context.Context, req UpdateModelRequestObject) (UpdateModelResponseObject, error) {
	b := req.Body
	m, err := s.providers.UpdateModel(ctx, req.Id, provider.ModelInput{
		Name: b.Name, StructuredOutput: deref(b.StructuredOutput), StreamUsage: deref(b.StreamUsage),
		MaxInputTokens: b.MaxInputTokens, MaxFileSizeBytes: b.MaxFileSizeBytes,
	})
	if err != nil {
		return nil, err
	}
	return UpdateModel200JSONResponse(toModel(m)), nil
}

func (s *server) DeleteModel(ctx context.Context, req DeleteModelRequestObject) (DeleteModelResponseObject, error) {
	if err := s.providers.DeleteModel(ctx, req.Id); err != nil {
		return nil, err
	}
	return DeleteModel204Response{}, nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func toProvider(p provider.Provider) Provider {
	return Provider{Id: p.ID, Name: p.Name, BaseUrl: p.BaseURL, ApiKeyMask: p.APIKeyMask, ModelCount: p.ModelCount, CreatedAt: p.CreatedAt}
}

func toModel(m provider.Model) Model {
	return Model{
		Id: m.ID, ProviderId: m.ProviderID, Name: m.Name, Type: ModelType(m.Type),
		StructuredOutput: m.StructuredOutput, StreamUsage: m.StreamUsage,
		MaxInputTokens: m.MaxInputTokens, MaxFileSizeBytes: m.MaxFileSizeBytes,
		UsedBy: toUsages(m.UsedBy), CreatedAt: m.CreatedAt,
	}
}

func toUsages(us []provider.Usage) []ModelUsage {
	out := make([]ModelUsage, len(us))
	for i, u := range us {
		out[i] = ModelUsage{Kind: u.Kind, Id: u.ID, Name: u.Name}
	}
	return out
}

func toConnectionResult(r provider.ConnectionResult) ConnectionTestResult {
	out := ConnectionTestResult{Ok: r.OK}
	if r.Status != 0 {
		out.Status = &r.Status
	}
	if r.Message != "" {
		out.Message = &r.Message
	}
	if r.OK {
		out.Models = &r.Models
	}
	return out
}
