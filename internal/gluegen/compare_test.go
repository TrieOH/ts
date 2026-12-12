package gluegen

import "testing"

const generated = `func (h *Handlers) CreateProject(ctx context.Context, req openapi.CreateProjectRequestObject) (openapi.CreateProjectResponseObject, error) {
	res, err := h.ops.CreateProject(ctx, models.CreateProjectInput{
		Name:   req.Body.Name,
		Domain: req.Body.Domain,
	})
	if err != nil {
		return nil, err
	}
	return openapi.CreateProject201JSONResponse(*res), nil
}`

func TestCanonIgnoresNamesAndFieldOrder(t *testing.T) {
	hand := `func (x *Handlers) CreateProject(c context.Context, r openapi.CreateProjectRequestObject) (openapi.CreateProjectResponseObject, error) {
	project, err := x.ops.CreateProject(c, models.CreateProjectInput{Domain: r.Body.Domain, Name: r.Body.Name})
	if err != nil {
		return nil, err
	}
	return openapi.CreateProject201JSONResponse(*project), nil
}`
	if canonSrc(hand) != canonSrc(generated) {
		t.Fatalf("same behaviour, different canon:\n%s\n%s", canonSrc(hand), canonSrc(generated))
	}
}

func TestCanonSeesLogic(t *testing.T) {
	for name, hand := range map[string]string{
		"extra statement": `func (h *Handlers) CreateProject(ctx context.Context, req openapi.CreateProjectRequestObject) (openapi.CreateProjectResponseObject, error) {
	res, err := h.ops.CreateProject(ctx, models.CreateProjectInput{Name: req.Body.Name, Domain: req.Body.Domain})
	if err != nil {
		return nil, err
	}
	httpcache.Purge(ctx, cachetags.Projects)
	return openapi.CreateProject201JSONResponse(*res), nil
}`,
		"other field": `func (h *Handlers) CreateProject(ctx context.Context, req openapi.CreateProjectRequestObject) (openapi.CreateProjectResponseObject, error) {
	res, err := h.ops.CreateProject(ctx, models.CreateProjectInput{Name: req.Body.Domain, Domain: req.Body.Domain})
	if err != nil {
		return nil, err
	}
	return openapi.CreateProject201JSONResponse(*res), nil
}`,
		"other status": `func (h *Handlers) CreateProject(ctx context.Context, req openapi.CreateProjectRequestObject) (openapi.CreateProjectResponseObject, error) {
	res, err := h.ops.CreateProject(ctx, models.CreateProjectInput{Name: req.Body.Name, Domain: req.Body.Domain})
	if err != nil {
		return nil, err
	}
	return openapi.CreateProject200JSONResponse(*res), nil
}`,
	} {
		if canonSrc(hand) == canonSrc(generated) {
			t.Errorf("%s: a handler that behaves differently compares the same", name)
		}
	}
}

func TestNorm(t *testing.T) {
	for _, pair := range [][2]string{{"ProjectId", "projectID"}, {"OauthProviderId", "oauthProviderID"}, {"project_id", "ProjectID"}} {
		if norm(pair[0]) != norm(pair[1]) {
			t.Errorf("%s and %s should match", pair[0], pair[1])
		}
	}
	if norm("orgID") == norm("OrganizationId") {
		t.Error("abbreviations must not match")
	}
}
