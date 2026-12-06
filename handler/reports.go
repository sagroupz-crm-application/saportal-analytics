// Package handler — reports.go: CSV report exports.
package handler

import (
	"encoding/csv"
	"fmt"
	"net/http"

	"analytics/services"
)

// ExportReport streams CSV for: daily-activity | expenses | pipeline | km.
func (h *Handler) ExportReport(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	typ := services.IDFromPath(r, "type")
	var query string
	var header []string
	switch typ {
	case "daily-activity":
		header = []string{"date", "user", "visits", "km"}
		query = `SELECT dl.day::text, u.name, count(v.id), COALESCE(sum(v.km),0)
		         FROM daily_logs dl JOIN users u ON u.id = dl.user_id
		         LEFT JOIN visits v ON v.daily_log_id = dl.id
		         WHERE dl.org_id = $1 GROUP BY dl.day, u.name ORDER BY dl.day DESC`
	case "expenses":
		header = []string{"date", "user", "type", "amount", "km"}
		query = `SELECT e.created_at::date::text, u.name, e.type::text, e.amount, COALESCE(e.km,0)
		         FROM expenses e JOIN users u ON u.id = e.user_id
		         WHERE e.org_id = $1 ORDER BY e.created_at DESC`
	case "pipeline":
		header = []string{"project", "client", "status", "progress_pct", "target_value"}
		query = `SELECT p.name, c.name, p.status::text,
		         COALESCE((SELECT max(completion_pct) FROM project_stages s
		                   WHERE s.project_id = p.id AND s.status = 'completed'),0),
		         COALESCE(p.target_value,0)
		         FROM projects p JOIN clients c ON c.id = p.client_id WHERE p.org_id = $1`
	case "km":
		header = []string{"date", "user", "visit_id", "mode", "km", "flagged"}
		query = `SELECT v.created_at::date::text, u.name, v.id::text, v.mode::text, v.km, v.km_flagged
		         FROM visits v JOIN users u ON u.id = v.user_id
		         WHERE v.org_id = $1 AND v.km > 0 ORDER BY v.created_at DESC`
	case "timesheets":
		header = []string{"date", "user", "project", "hours", "status"}
		query = `SELECT t.work_date::text, u.name, p.name, t.hours, t.status::text
		         FROM timesheets t JOIN users u ON u.id = t.user_id
		         JOIN projects p ON p.id = t.project_id
		         WHERE t.org_id = $1 ORDER BY t.work_date DESC`
	case "targets":
		header = []string{"user", "title", "period_start", "period_end", "target", "achieved"}
		query = `SELECT u.name, t.title, t.period_start::text, t.period_end::text, t.target_amount,
		         COALESCE((SELECT sum(c.value) FROM closures c
		                   WHERE c.user_id = t.user_id
		                     AND c.closed_on BETWEEN t.period_start AND t.period_end),0)
		         FROM targets t JOIN users u ON u.id = t.user_id
		         WHERE t.org_id = $1 ORDER BY t.period_start DESC`
	case "attendance":
		header = []string{"date", "user", "work_mode", "check_in", "check_out", "total_km"}
		query = `SELECT dl.day::text, u.name, dl.work_mode::text,
		         COALESCE(dl.check_in_at::text,''), COALESCE(dl.check_out_at::text,''), dl.total_km
		         FROM daily_logs dl JOIN users u ON u.id = dl.user_id
		         WHERE dl.org_id = $1 ORDER BY dl.day DESC`
	default:
		services.Error(w, r, services.BadRequest("type must be daily-activity|expenses|pipeline|km|timesheets|targets|attendance"))
		return
	}
	rows, err := h.DB.Query(r.Context(), query, p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.csv"`, typ))
	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	descs := rows.FieldDescriptions()
	vals := make([]any, len(descs))
	ptrs := make([]any, len(descs))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		rec := make([]string, len(vals))
		for i, v := range vals {
			rec[i] = fmt.Sprintf("%v", v)
		}
		_ = cw.Write(rec)
	}
	cw.Flush()
}
