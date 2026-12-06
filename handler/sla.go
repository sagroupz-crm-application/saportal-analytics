// Package handler — sla.go: approval SLA overview. Counts, per approval
// module, how many items are still pending and how many of those are older
// than the SLA window (default 48h), so dashboards can surface stale queues.
package handler

import (
	"encoding/json"
	"net/http"
	"strconv"

	"analytics/services"
)

// ApprovalSLA returns pending/overdue counts for each approval queue:
// attendance, leaves, claims, visits and beat plans.
func (h *Handler) ApprovalSLA(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	window := 48
	if v := r.URL.Query().Get("hours"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			window = n
		}
	} else {
		// Organization default wins when the caller doesn't pin a window.
		var raw *string
		if err := h.DB.QueryRow(r.Context(),
			`SELECT value::text FROM org_settings WHERE org_id = $1 AND key = 'sla_window_hours'`,
			p.OrgID).Scan(&raw); err == nil && raw != nil {
			var n int
			if json.Unmarshal([]byte(*raw), &n) == nil && n > 0 {
				window = n
			}
		}
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT module, pending, overdue, oldest_hours FROM (
		  SELECT 'attendance' AS module,
		         count(*) AS pending,
		         count(*) FILTER (WHERE dl.created_at < now() - $1::text::interval) AS overdue,
		         COALESCE(EXTRACT(EPOCH FROM (now() - min(dl.created_at)))/3600, 0) AS oldest_hours
		  FROM daily_logs dl
		  WHERE dl.approval::text IN ('pending_lead','pending_hr')
		    AND org_in_subtree(dl.org_id, $2)
		  UNION ALL
		  SELECT 'leaves',
		         count(*),
		         count(*) FILTER (WHERE lr.created_at < now() - $1::text::interval),
		         COALESCE(EXTRACT(EPOCH FROM (now() - min(lr.created_at)))/3600, 0)
		  FROM leave_requests lr
		  WHERE lr.status IN ('pending_lead','pending_hr')
		    AND org_in_subtree(lr.org_id, $2)
		  UNION ALL
		  SELECT 'claims',
		         count(*),
		         count(*) FILTER (WHERE c.created_at < now() - $1::text::interval),
		         COALESCE(EXTRACT(EPOCH FROM (now() - min(c.created_at)))/3600, 0)
		  FROM claims c
		  WHERE c.status IN ('submitted','tier1_approved')
		    AND org_in_subtree(c.org_id, $2)
		  UNION ALL
		  SELECT 'visits',
		         count(*),
		         count(*) FILTER (WHERE v.created_at < now() - $1::text::interval),
		         COALESCE(EXTRACT(EPOCH FROM (now() - min(v.created_at)))/3600, 0)
		  FROM visits v
		  WHERE v.status = 'pending_approval'
		    AND org_in_subtree(v.org_id, $2)
		  UNION ALL
		  SELECT 'beat_plans',
		         count(*),
		         count(*) FILTER (WHERE bp.created_at < now() - $1::text::interval),
		         COALESCE(EXTRACT(EPOCH FROM (now() - min(bp.created_at)))/3600, 0)
		  FROM beat_plans bp
		  WHERE bp.status = 'submitted'
		    AND org_in_subtree(bp.org_id, $2)
		) t
		WHERE pending > 0 OR overdue > 0
		ORDER BY overdue DESC, pending DESC`,
		(strconv.Itoa(window) + " hours"), p.OrgID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	totalPending, totalOverdue := 0, 0
	for rows.Next() {
		var module string
		var pending, overdue int
		var oldest float64
		if err := rows.Scan(&module, &pending, &overdue, &oldest); err != nil {
			services.Error(w, r, err)
			return
		}
		totalPending += pending
		totalOverdue += overdue
		out = append(out, map[string]any{
			"module": module, "pending": pending, "overdue": overdue,
			"oldest_hours": oldest,
		})
	}
	services.JSON(w, http.StatusOK, map[string]any{
		"data": out, "window_hours": window,
		"total_pending": totalPending, "total_overdue": totalOverdue,
	})
}
