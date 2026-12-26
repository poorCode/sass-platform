package server

import (
	"net/http"
	"strconv"

	"github.com/poorCode/sass-platform/backend/gateway/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/pathvar"
)

// Models list/pagination limits (v1-contract §2.3, docs/research/openai-compatible-api.md §1.5).
const (
	defaultModelsLimit = 10000
	maxModelsLimit     = 10000
)

// modelObject is the OpenAI Model object shape (v1-contract §2.3-§2.4).
type modelObject struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// modelsListResponse is the GET /v1/models response shape (golden
// testdata/golden/v1/models_list.json).
type modelsListResponse struct {
	Object  string        `json:"object"`
	Data    []modelObject `json:"data"`
	FirstID *string       `json:"first_id"`
	LastID  *string       `json:"last_id"`
	HasMore bool          `json:"has_more"`
}

func toModelObject(m catalog.Model) modelObject {
	return modelObject{
		ID:      m.ModelName,
		Object:  "model",
		Created: m.CreatedAt.Unix(),
		OwnedBy: m.Provider,
	}
}

// handleModels serves GET /v1/models: authenticated list of callable
// (active + deprecated) catalog models with limit/order/after pagination
// (T-CAT-01, T-GW-08).
func (s *service) handleModels(w http.ResponseWriter, r *http.Request) {
	if s.drainer.Draining() {
		writeV1Error(w, r, apperror.NewV1("service_unavailable", ""))
		return
	}
	if _, ok := s.clientRequestID(w, r); !ok {
		return
	}
	if p, ok := s.authenticate(w, r); !ok {
		return
	} else if s.maybeCanary(w, r, p.ProjectID) {
		return
	}

	q := r.URL.Query()
	limit := defaultModelsLimit
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxModelsLimit {
			writeV1Error(w, r, apperror.NewV1("invalid_request", "limit must be an integer between 1 and 10000.").WithParam("limit"))
			return
		}
		limit = n
	}
	desc := true
	switch order := q.Get("order"); order {
	case "", "desc":
		desc = true
	case "asc":
		desc = false
	default:
		writeV1Error(w, r, apperror.NewV1("invalid_request", "order must be one of desc, asc.").WithParam("order"))
		return
	}

	page, appErr := s.catalog.List(catalog.ListParams{Limit: limit, Desc: desc, After: q.Get("after")})
	if appErr != nil {
		writeV1Error(w, r, appErr)
		return
	}
	resp := modelsListResponse{
		Object:  "list",
		Data:    make([]modelObject, 0, len(page.Items)),
		HasMore: page.HasMore,
	}
	for _, m := range page.Items {
		resp.Data = append(resp.Data, toModelObject(m))
	}
	if len(resp.Data) > 0 {
		first := resp.Data[0].ID
		last := resp.Data[len(resp.Data)-1].ID
		resp.FirstID = &first
		resp.LastID = &last
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleModel serves GET /v1/models/:id: a single callable model or 404
// model_not_found (T-CAT-01).
func (s *service) handleModel(w http.ResponseWriter, r *http.Request) {
	if s.drainer.Draining() {
		writeV1Error(w, r, apperror.NewV1("service_unavailable", ""))
		return
	}
	if _, ok := s.clientRequestID(w, r); !ok {
		return
	}
	if p, ok := s.authenticate(w, r); !ok {
		return
	} else if s.maybeCanary(w, r, p.ProjectID) {
		return
	}
	id := pathvar.Vars(r)["id"]
	m, appErr := s.catalog.Get(id)
	if appErr != nil {
		writeV1Error(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, toModelObject(m))
}
