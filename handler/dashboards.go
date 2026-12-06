// Package handler — dashboards.go: role-scoped dashboard aggregates.
package handler

import (
	"net/http"

	"analytics/services"
)

// Handler bundles analytics service dependencies.
type Handler struct{ DB *services.Pool }

func (h *Handler) one(r *http.Request, q string, args ...any) map[string]any {
	row := h.DB.QueryRow(r.Context(), q, args...)
	var a, b, c, d float64
	_ = row.Scan(&a, &b, &c, &d)
	return map[string]any{"a": a, "b": b, "c": c, "d": d}
}

// rows is a small helper returning result sets as []map for JSON responses.
func (h *Handler) rows(r *http.Request, q string, args ...any) ([]map[string]any, error) {
	rows, err := h.DB.Query(r.Context(), q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := rows.FieldDescriptions()
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		m := map[string]any{}
		for i, c := range cols {
			m[string(c.Name)] = vals[i]
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UserDashboard (FR-9.1): my day/week — visits, km, expenses, pending approvals.
func (h *Handler) UserDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	stats := h.one(r, `
		SELECT
		  count(*) FILTER (WHERE v.created_at::date = CURRENT_DATE),
		  count(*) FILTER (WHERE v.created_at >= date_trunc('week', now())),
		  COALESCE(sum(v.km) FILTER (WHERE v.created_at >= date_trunc('week', now())),0),
		  count(*) FILTER (WHERE v.status = 'pending_approval')
		FROM visits v WHERE v.org_id = $1 AND v.user_id = $2`, p.OrgID, p.UserID)
	weekExp := h.one(r, `
		SELECT COALESCE(sum(e.amount),0), 0, 0, 0 FROM expenses e
		WHERE e.org_id = $1 AND e.user_id = $2 AND e.created_at >= date_trunc('week', now())`,
		p.OrgID, p.UserID)
	followUps, _ := h.rows(r, `
		SELECT v.id, c.name, v.next_plan, v.next_plan_date
		FROM visits v LEFT JOIN clients c ON c.id = v.client_id
		WHERE v.org_id = $1 AND v.user_id = $2
		  AND v.next_plan_date IS NOT NULL AND v.next_plan_date >= CURRENT_DATE
		ORDER BY v.next_plan_date LIMIT 10`, p.OrgID, p.UserID)
	services.JSON(w, http.StatusOK, map[string]any{
		"visits_today": stats["a"], "visits_this_week": stats["b"],
		"km_this_week": stats["c"], "pending_approvals": stats["d"],
		"expenses_this_week": weekExp["a"], "follow_ups": followUps,
	})
}

// LeadDashboard (FR-9.2): approval queue, project stage progress, team summary.
func (h *Handler) LeadDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	queue, _ := h.rows(r, `
		SELECT v.id, u.name, v.mode::text, v.km, v.created_at
		FROM visits v JOIN users u ON u.id = v.user_id
		WHERE v.org_id = $1 AND v.status = 'pending_approval'
		ORDER BY v.created_at LIMIT 20`, p.OrgID)
	team := h.one(r, `
		SELECT count(*), COALESCE(sum(v.km),0), COALESCE(sum(e.total),0), 0
		FROM visits v
		LEFT JOIN LATERAL (SELECT sum(amount) AS total FROM expenses e WHERE e.visit_id = v.id) e ON true
		WHERE v.org_id = $1 AND v.created_at >= date_trunc('week', now())`, p.OrgID)
	stages, _ := h.rows(r, `
		SELECT p.name, s.name, s.completion_pct, s.status::text
		FROM project_stages s JOIN projects p ON p.id = s.project_id
		WHERE s.org_id = $1 ORDER BY p.name, s.sequence LIMIT 50`, p.OrgID)
	services.JSON(w, http.StatusOK, map[string]any{
		"approval_queue": queue, "team_visits_week": team["a"],
		"team_km_week": team["b"], "team_expenses_week": team["c"], "stage_progress": stages,
	})
}

// ManagerDashboard (FR-9.3): pipeline funnel, claims pending Tier-1, performance.
func (h *Handler) ManagerDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	pipeline, _ := h.rows(r, `
		SELECT s.name, count(*) AS projects_in_stage, COALESCE(sum(p.target_value),0)
		FROM project_stages s JOIN projects p ON p.id = s.project_id
		WHERE s.org_id = $1 AND s.status <> 'completed'
		  AND NOT EXISTS (SELECT 1 FROM project_stages s2
		                  WHERE s2.project_id = s.project_id AND s2.sequence > s.sequence
		                    AND s2.status = 'completed')
		GROUP BY s.name ORDER BY 2 DESC`, p.OrgID)
	pendingClaims, _ := h.rows(r, `
		SELECT c.id, u.name, c.total_amount, c.created_at
		FROM claims c JOIN users u ON u.id = c.user_id
		WHERE c.org_id = $1 AND c.status = 'submitted'
		ORDER BY c.created_at LIMIT 20`, p.OrgID)
	performance, _ := h.rows(r, `
		SELECT u.name, count(v.id), COALESCE(sum(v.km),0)
		FROM users u LEFT JOIN visits v ON v.user_id = u.id
		  AND v.created_at >= date_trunc('month', now())
		WHERE u.org_id = $1 AND u.role = 'marketing_user' AND u.is_active
		GROUP BY u.name ORDER BY 2 DESC`, p.OrgID)
	services.JSON(w, http.StatusOK, map[string]any{
		"pipeline_funnel": pipeline, "claims_pending_tier1": pendingClaims,
		"user_performance_month": performance,
	})
}

// HRDashboard (FR-9.4): expense processing queue, payouts summary.
func (h *Handler) HRDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	queue, _ := h.rows(r, `
		SELECT c.id, u.name, c.period_start, c.period_end, c.total_amount
		FROM claims c JOIN users u ON u.id = c.user_id
		WHERE c.org_id = $1 AND c.status = 'tier1_approved'
		ORDER BY c.tier1_at LIMIT 50`, p.OrgID)
	payouts := h.one(r, `
		SELECT COALESCE(sum(total_amount) FILTER (WHERE status = 'tier2_approved'),0),
		       count(*) FILTER (WHERE status = 'tier2_approved'),
		       count(*) FILTER (WHERE status = 'rejected'), 0
		FROM claims WHERE org_id = $1
		  AND created_at >= date_trunc('month', now())`, p.OrgID)
	services.JSON(w, http.StatusOK, map[string]any{
		"processing_queue": queue, "payouts_month_total": payouts["a"],
		"payouts_month_count": payouts["b"], "rejected_month": payouts["c"],
	})
}

// AdminDashboard (FR-9.5): cross-organization overview (Super Admin).
func (h *Handler) AdminDashboard(w http.ResponseWriter, r *http.Request) {
	orgs, _ := h.rows(r, `
		SELECT t.name,
		       (SELECT count(*) FROM users u WHERE u.org_id = t.id AND u.is_active),
		       (SELECT count(*) FROM projects p WHERE p.org_id = t.id),
		       (SELECT count(*) FROM visits v WHERE v.org_id = t.id
		         AND v.created_at >= date_trunc('month', now()))
		FROM organizations t ORDER BY t.created_at`)
	services.JSON(w, http.StatusOK, map[string]any{"organizations": orgs})
}
