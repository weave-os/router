package ingress

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

type discoveryModel struct {
	ID          string `json:"id"`
	Object      string `json:"object,omitempty"`
	Type        string `json:"type,omitempty"`
	OwnedBy     string `json:"owned_by,omitempty"`
	Created     *int64 `json:"created,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

type discoveryList struct {
	Object  string           `json:"object,omitempty"`
	Data    []discoveryModel `json:"data"`
	HasMore *bool            `json:"has_more,omitempty"`
	FirstID *string          `json:"first_id,omitempty"`
	LastID  *string          `json:"last_id,omitempty"`
}

func WriteProductModelDiscovery(w http.ResponseWriter, r *http.Request, ids []string, anthropic bool) error {
	w.Header().Set("Content-Type", "application/json")
	if id, detail := strings.CutPrefix(r.URL.Path, "/v1/models/"); detail {
		if !slices.Contains(ids, id) {
			w.WriteHeader(http.StatusNotFound)
			body := map[string]any{"error": map[string]string{"type": "invalid_request_error", "code": "model_not_found", "message": "Model not found."}}
			if anthropic {
				body["type"] = "error"
				body["error"] = map[string]string{"type": "not_found_error", "message": "Model not found."}
			}
			return json.NewEncoder(w).Encode(body)
		}
		return json.NewEncoder(w).Encode(discoveredModel(id, anthropic))
	}
	response := discoveryList{Object: "list", Data: make([]discoveryModel, 0, len(ids))}
	for _, id := range ids {
		response.Data = append(response.Data, discoveredModel(id, anthropic))
	}
	if anthropic {
		response.Object = ""
		response.HasMore = new(bool)
		if len(ids) > 0 {
			response.FirstID, response.LastID = &ids[0], &ids[len(ids)-1]
		}
	}
	return json.NewEncoder(w).Encode(response)
}

func discoveredModel(id string, anthropic bool) discoveryModel {
	if anthropic {
		return discoveryModel{ID: id, Type: "model", DisplayName: id, CreatedAt: "1970-01-01T00:00:00Z"}
	}
	return discoveryModel{ID: id, Object: "model", OwnedBy: "weave", Created: new(int64)}
}
