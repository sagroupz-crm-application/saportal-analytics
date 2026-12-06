// Package handler — tracker.go: org / team / user / project-wise tracker reports.
package handler

import (
	"net/http"

	"github.com/google/uuid"

	"analytics/services"
)

// TeamTracker returns per-user aggregates (visits, km, expenses, hours, target
// achievement) for a period — filterable by org (subtree) and user, so the
// same endpoint serves org-wise, team-wise and user-wise reporting.
func (h *Handler) TeamTracker(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	pg := services.ParsePage(r)
	q := r.URL.Query()
	scopeOwn := p.Role.IsFieldStaff()
	rows, err := h.DB.Query(r.Context(), `
		SELECT u.id, u.name, o.name,
		       (SELECT count(*) FROM visits v
		         WHERE v.user_id = u.id
		           AND ($3::text = '' OR v.created_at::date >= $3::date)
		           AND ($4::text = '' OR v.created_at::date <= $4::date)) AS visits,
		       (SELECT COALESCE(sum(v.km),0) FROM visits v
		         WHERE v.user_id = u.id
		           AND ($3::text = '' OR v.created_at::date >= $3::date)
		           AND ($4::text = '' OR v.created_at::date <= $4::date)) AS km,
		       (SELECT COALESCE(sum(e.amount),0) FROM expenses e
		         JOIN claim_items ci ON ci.expense_id = e.id AND ci.decision = 'approved'
		         WHERE e.user_id = u.id
		           AND ($3::text = '' OR e.created_at::date >= $3::date)
		           AND ($4::text = '' OR e.created_at::date <= $4::date)) AS expenses_approved,
		       (SELECT COALESCE(sum(t.hours),0) FROM timesheets t
		         WHERE t.user_id = u.id AND t.status = 'approved'
		           AND ($3::text = '' OR t.work_date >= $3::date)
		           AND ($4::text = '' OR t.work_date <= $4::date)) AS hours_approved,
		       (SELECT COALESCE(sum(t.target_amount),0) FROM targets t
		         WHERE t.user_id = u.id
		           AND ($3::text = '' OR t.period_end >= $3::date)
		           AND ($4::text = '' OR t.period_start <= $4::date)) AS target_total,
		       (SELECT COALESCE(sum(c.value),0) FROM closures c
		         WHERE c.user_id = u.id
		           AND ($3::text = '' OR c.closed_on >= $3::date)
		           AND ($4::text = '' OR c.closed_on <= $4::date)) AS achieved_total
		FROM users u JOIN organizations o ON o.id = u.org_id
		WHERE org_in_subtree(u.org_id, $1)
		  AND (NOT $2 OR u.id = $5)
		  AND ($6::text = '' OR org_in_subtree(u.org_id, $6::uuid))
		  AND ($7::text = '' OR u.id = $7::uuid)
		ORDER BY o.name, u.name LIMIT $8 OFFSET $9`,
		p.OrgID, scopeOwn, q.Get("from"), q.Get("to"), p.UserID,
		q.Get("org_id"), q.Get("user_id"), pg.Limit, pg.Offset)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var uid uuid.UUID
		var uname, orgName string
		var visits int64
		var km, expenses, hours, target, achieved float64
		if err := rows.Scan(&uid, &uname, &orgName, &visits, &km, &expenses,
			&hours, &target, &achieved); err != nil {
			services.Error(w, r, err)
			return
		}
		pct := 0.0
		if target > 0 {
			pct = achieved / target * 100
		}
		out = append(out, map[string]any{
			"user_id": uid, "user_name": uname, "org_name": orgName,
			"visits": visits, "km": km, "expenses_approved": expenses,
			"hours_approved": hours, "target_total": target,
			"achieved_total": achieved, "achievement_pct": pct,
		})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// ProjectHours returns hours logged per project per user for a period —
// project-wise tracker with optional org and project filters.
func (h *Handler) ProjectHours(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	pg := services.ParsePage(r)
	q := r.URL.Query()
	scopeOwn := p.Role.IsFieldStaff()
	rows, err := h.DB.Query(r.Context(), `
		SELECT pr.id, pr.name, c.name, o.name, u.id, u.name,
		       COALESCE(sum(t.hours) FILTER (WHERE t.status = 'approved'), 0) AS approved_hours,
		       COALESCE(sum(t.hours) FILTER (WHERE t.status != 'approved'), 0) AS pending_hours
		FROM timesheets t
		JOIN projects pr ON pr.id = t.project_id
		JOIN clients c ON c.id = pr.client_id
		JOIN organizations o ON o.id = pr.org_id
		JOIN users u ON u.id = t.user_id
		WHERE org_in_subtree(t.org_id, $1)
		  AND (NOT $2 OR t.user_id = $3)
		  AND ($4::text = '' OR t.work_date >= $4::date)
		  AND ($5::text = '' OR t.work_date <= $5::date)
		  AND ($6::text = '' OR org_in_subtree(pr.org_id, $6::uuid))
		  AND ($7::text = '' OR t.project_id = $7::uuid)
		GROUP BY pr.id, pr.name, c.name, o.name, u.id, u.name
		ORDER BY pr.name, u.name LIMIT $8 OFFSET $9`,
		p.OrgID, scopeOwn, p.UserID, q.Get("from"), q.Get("to"),
		q.Get("org_id"), q.Get("project_id"), pg.Limit, pg.Offset)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var prID, uid uuid.UUID
		var prName, clientName, orgName, uname string
		var approved, pending float64
		if err := rows.Scan(&prID, &prName, &clientName, &orgName, &uid, &uname,
			&approved, &pending); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, map[string]any{
			"project_id": prID, "project_name": prName, "client_name": clientName,
			"org_name": orgName, "user_id": uid, "user_name": uname,
			"approved_hours": approved, "pending_hours": pending,
		})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// AttendanceReport returns per-user attendance for a period: office days,
// WFH days, site-visit days and totals — HR-facing tracker.
func (h *Handler) AttendanceReport(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	pg := services.ParsePage(r)
	q := r.URL.Query()
	scopeOwn := p.Role.IsFieldStaff()
	rows, err := h.DB.Query(r.Context(), `
		SELECT u.id, u.name, o.name,
		       count(*) FILTER (WHERE dl.work_mode = 'office') AS office_days,
		       count(*) FILTER (WHERE dl.work_mode = 'wfh') AS wfh_days,
		       count(*) FILTER (WHERE dl.work_mode = 'site_visit') AS site_days,
		       count(*) AS total_days,
		       COALESCE(sum(dl.total_km), 0) AS total_km
		FROM daily_logs dl JOIN users u ON u.id = dl.user_id
		JOIN organizations o ON o.id = u.org_id
		WHERE org_in_subtree(dl.org_id, $1)
		  AND (NOT $2 OR dl.user_id = $3)
		  AND ($4::text = '' OR dl.day >= $4::date)
		  AND ($5::text = '' OR dl.day <= $5::date)
		GROUP BY u.id, u.name, o.name ORDER BY o.name, u.name LIMIT $6 OFFSET $7`,
		p.OrgID, scopeOwn, p.UserID, q.Get("from"), q.Get("to"), pg.Limit, pg.Offset)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var uid uuid.UUID
		var uname, orgName string
		var office, wfh, site, total int64
		var km float64
		if err := rows.Scan(&uid, &uname, &orgName, &office, &wfh, &site, &total, &km); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, map[string]any{
			"user_id": uid, "user_name": uname, "org_name": orgName,
			"office_days": office, "wfh_days": wfh, "site_days": site,
			"total_days": total, "total_km": km,
		})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}
