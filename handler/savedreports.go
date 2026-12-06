// Package handler — savedreports.go: reusable, workspace-isolated report definitions.
package handler

import (
	"analytics/services"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"net/url"
	"strings"
)

type savedReportConfig struct {
	Columns []string          `json:"columns"`
	Group   string            `json:"group"`
	Filters map[string]string `json:"filters"`
}
type savedReportRequest struct {
	Name        string            `json:"name"`
	Description *string           `json:"description"`
	Dataset     string            `json:"dataset"`
	Config      savedReportConfig `json:"config"`
}

func validateSavedReport(req savedReportRequest) string {
	ds := rbDatasetByKey(req.Dataset)
	if ds == nil {
		return "unknown dataset"
	}
	if strings.TrimSpace(req.Name) == "" {
		return "report name is required"
	}
	allowed := map[string]bool{}
	for _, c := range ds.Columns {
		allowed[c.Key] = true
	}
	for _, c := range req.Config.Columns {
		if !allowed[c] {
			return "unknown report column: " + c
		}
	}
	if req.Config.Group != "" {
		if c := findCol(ds, req.Config.Group); c == nil {
			return "column is not groupable"
		}
	}
	filters := map[string]bool{}
	for _, f := range ds.Filters {
		filters[f.Key] = true
	}
	for k := range req.Config.Filters {
		if !filters[k] {
			return "unknown report filter: " + k
		}
	}
	return ""
}
func (h *Handler) ListSavedReports(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	rows, err := h.DB.Query(r.Context(), `SELECT id,name,description,dataset,config,created_by,created_at,updated_at
		FROM saved_reports WHERE workspace_id=client_workspace_id($1) AND (created_by=$2 OR $3) ORDER BY name`, p.OrgID, p.UserID, !p.Role.IsFieldStaff())
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, createdBy *uuid.UUID
		var name, dataset string
		var description *string
		var config json.RawMessage
		var created, updated any
		var reportID uuid.UUID
		if err := rows.Scan(&reportID, &name, &description, &dataset, &config, &createdBy, &created, &updated); err != nil {
			services.Error(w, r, err)
			return
		}
		id = &reportID
		out = append(out, map[string]any{"id": id, "name": name, "description": description, "dataset": dataset, "config": config, "created_by": createdBy, "created_at": created, "updated_at": updated})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}
func (h *Handler) CreateSavedReport(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req savedReportRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if msg := validateSavedReport(req); msg != "" {
		services.Error(w, r, services.BadRequest(msg))
		return
	}
	var id uuid.UUID
	err := h.DB.QueryRow(r.Context(), `INSERT INTO saved_reports(workspace_id,org_id,name,description,dataset,config,created_by)
		VALUES(client_workspace_id($1),$1,$2,$3,$4,$5,$6) RETURNING id`, p.OrgID, strings.TrimSpace(req.Name), req.Description, req.Dataset, req.Config, p.UserID).Scan(&id)
	if err != nil {
		services.Error(w, r, services.Conflict("a saved report with this name already exists"))
		return
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}
func (h *Handler) UpdateSavedReport(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var req savedReportRequest
	if err := services.Decode(r, &req); err != nil {
		services.Error(w, r, err)
		return
	}
	if msg := validateSavedReport(req); msg != "" {
		services.Error(w, r, services.BadRequest(msg))
		return
	}
	tag, err := h.DB.Exec(r.Context(), `UPDATE saved_reports SET name=$3,description=$4,dataset=$5,config=$6,updated_at=now()
		WHERE id=$1 AND workspace_id=client_workspace_id($2) AND (created_by=$7 OR $8)`, services.IDFromPath(r, "id"), p.OrgID, req.Name, req.Description, req.Dataset, req.Config, p.UserID, !p.Role.IsFieldStaff())
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("saved report not found or not editable"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "updated"})
}
func (h *Handler) DeleteSavedReport(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM saved_reports WHERE id=$1 AND workspace_id=client_workspace_id($2)
		AND (created_by=$3 OR $4)`, services.IDFromPath(r, "id"), p.OrgID, p.UserID, !p.Role.IsFieldStaff())
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("saved report not found or not editable"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// applySavedReport replaces only allowlisted builder parameters. The actual
// execution continues through ReportBuilderRun's SQL allowlists and user scope.
func (h *Handler) applySavedReport(r *http.Request, p services.Principal, savedID string) error {
	var dataset string
	var raw json.RawMessage
	if err := h.DB.QueryRow(r.Context(), `SELECT dataset,config FROM saved_reports WHERE id=$1 AND workspace_id=client_workspace_id($2)
		AND (created_by=$3 OR $4)`, savedID, p.OrgID, p.UserID, !p.Role.IsFieldStaff()).Scan(&dataset, &raw); err != nil {
		return err
	}
	var cfg savedReportConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("dataset", dataset)
	q.Set("columns", strings.Join(cfg.Columns, ","))
	q.Set("group", cfg.Group)
	for k, v := range cfg.Filters {
		q.Set(k, v)
	}
	q.Set("format", r.URL.Query().Get("format"))
	r.URL.RawQuery = q.Encode()
	return nil
}
