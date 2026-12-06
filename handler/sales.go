// Package handler — sales.go: opportunity analytics for the dashboard.
// Period-bucketed created/target/closed metrics with user / lead (team) /
// manager (hierarchy) scoping.
package handler

import (
	"fmt"
	"net/http"
	"time"

	"analytics/services"
)

var allowedPeriods = map[string]bool{"week": true, "month": true, "quarter": true, "year": true}

// scopeCTE resolves the people in scope: a single user, a lead's team
// (lead + their reports), or a manager's hierarchy (manager + leads + their
// reports). Empty filters mean "everyone in the org subtree".
const scopeCTE = `
WITH scope_users AS (
  SELECT u.id FROM users u WHERE
    (NULLIF($2,'') IS NOT NULL AND u.id = NULLIF($2,'')::uuid)
    OR (NULLIF($3,'') IS NOT NULL AND (u.id = NULLIF($3,'')::uuid OR u.manager_id = NULLIF($3,'')::uuid))
    OR (NULLIF($4,'') IS NOT NULL AND (u.id = NULLIF($4,'')::uuid OR u.manager_id = NULLIF($4,'')::uuid
        OR u.manager_id IN (SELECT id FROM users WHERE manager_id = NULLIF($4,'')::uuid)))
),
scoped AS (
  SELECT pr.*, sm.outcome AS stage_outcome
  FROM projects pr LEFT JOIN stage_master sm ON sm.id = pr.stage_id
  WHERE org_in_subtree(pr.org_id, $1)
    AND ( ($2::text = '' AND $3::text = '' AND $4::text = '')
          OR pr.lead_source_user_id IN (SELECT id FROM scope_users)
          OR pr.created_by IN (SELECT id FROM scope_users)
          OR EXISTS (SELECT 1 FROM project_members pm
                     WHERE pm.project_id = pr.id
                       AND pm.user_id IN (SELECT id FROM scope_users)) )
)
`

// resolveScope enforces role-based visibility on the dashboard:
//   - marketing_user: always their own numbers (filters ignored)
//   - lead: their team by default; may drill into a member of their team
//   - manager: their hierarchy by default; may drill into one of their
//     leads or any user inside their hierarchy
//   - super_admin / hr_admin: free scoping
//
// Returns the effective user/lead/manager filters. IDs are compared as text
// so a malformed uuid in the query string can never error or widen scope.
func (h *Handler) resolveScope(r *http.Request, p services.Principal, userID, leadID, managerID string) (string, string, string, error) {
	me := p.UserID.String()
	member := func(uid, cond string) (bool, error) {
		var ok bool
		err := h.DB.QueryRow(r.Context(),
			"SELECT EXISTS(SELECT 1 FROM users WHERE id::text = $1 AND "+cond+")", uid, me).Scan(&ok)
		return ok, err
	}
	switch p.Role {
	case services.RoleSuperAdmin, services.RoleHRAdmin, services.RoleMD:
		return userID, leadID, managerID, nil
	case services.RoleManager:
		if userID != "" {
			ok, err := member(userID, "(id::text = $2 OR manager_id::text = $2 OR manager_id IN (SELECT id FROM users WHERE manager_id::text = $2))")
			if err != nil {
				return "", "", "", err
			}
			if ok {
				return userID, "", "", nil
			}
		}
		if leadID != "" {
			ok, err := member(leadID, "manager_id::text = $2")
			if err != nil {
				return "", "", "", err
			}
			if ok {
				return "", leadID, "", nil
			}
		}
		return "", "", me, nil
	case services.RoleLead:
		if userID != "" {
			ok, err := member(userID, "(id::text = $2 OR manager_id::text = $2)")
			if err != nil {
				return "", "", "", err
			}
			if ok {
				return userID, "", "", nil
			}
		}
		return "", me, "", nil
	default:
		return me, "", "", nil
	}
}

// SalesAnalytics powers the dashboard: opportunity counts, target vs closed
// amounts bucketed by week/month/quarter/year, a stage funnel, an outcome
// split, and a per-user ranking.
func (h *Handler) SalesAnalytics(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	q := r.URL.Query()
	period := q.Get("period")
	if !allowedPeriods[period] {
		period = "month"
	}
	userID, leadID, managerID, err := h.resolveScope(r, p, q.Get("user_id"), q.Get("lead_id"), q.Get("manager_id"))
	if err != nil {
		services.Error(w, r, err)
		return
	}
	args := []any{p.OrgID, userID, leadID, managerID}

	// Cards are fixed all-time totals for the selected scope — they do not
	// change with the period filter (periods only bucket the charts).
	summary, err := h.rows(r, scopeCTE+`
		SELECT count(*)::float8 AS opportunities,
		       COALESCE(sum(target_value),0)::float8 AS target_amount,
		       COALESCE(sum(closed_amount) FILTER (WHERE stage_outcome = 'won'),0)::float8 AS closed_amount,
		       count(*) FILTER (WHERE stage_outcome = 'won')::float8 AS won_count,
		       count(*) FILTER (WHERE stage_outcome = 'lost')::float8 AS lost_count,
		       COALESCE(sum(target_value) FILTER (WHERE stage_outcome IS DISTINCT FROM 'won'
		                                          AND stage_outcome IS DISTINCT FROM 'lost'
		                                          AND status = 'active'),0)::float8 AS open_pipeline
		FROM scoped`, args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}

	// Chart windows: recent history only, with zero-filled buckets so the
	// axis is continuous even in quiet periods.
	windows := map[string]struct{ back, step string }{
		"week":    {"11 weeks", "1 week"},
		"month":   {"11 months", "1 month"},
		// PostgreSQL supports date_trunc('quarter', ...) but not quarter-based
		// interval values, so express quarter windows in months.
		"quarter": {"21 months", "3 months"},
		"year":    {"4 years", "1 year"},
	}
	win := windows[period]

	created, err := h.rows(r, scopeCTE+fmt.Sprintf(`
		SELECT g.bucket,
		       count(s.created_at)::float8 AS created,
		       COALESCE(sum(s.target_value),0)::float8 AS target
		FROM generate_series(date_trunc('%[1]s', now()) - interval '%[2]s',
		                     date_trunc('%[1]s', now()), interval '%[3]s') AS g(bucket)
		LEFT JOIN scoped s ON date_trunc('%[1]s', s.created_at) = g.bucket
		GROUP BY 1 ORDER BY 1`, period, win.back, win.step), args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}

	closed, err := h.rows(r, scopeCTE+fmt.Sprintf(`
		SELECT g.bucket,
		       COALESCE(sum(s.closed_amount),0)::float8 AS closed,
		       count(s.closed_at)::float8 AS wins
		FROM generate_series(date_trunc('%[1]s', now()) - interval '%[2]s',
		                     date_trunc('%[1]s', now()), interval '%[3]s') AS g(bucket)
		LEFT JOIN scoped s ON s.stage_outcome = 'won'
		                  AND date_trunc('%[1]s', s.closed_at) = g.bucket
		GROUP BY 1 ORDER BY 1`, period, win.back, win.step), args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}

	funnel, err := h.rows(r, scopeCTE+`
		SELECT COALESCE(sm.name, 'No stage') AS stage,
		       COALESCE(sm.percentage, 0)::float8 AS pct,
		       COALESCE(sm.sort_order, 999) AS ord,
		       count(*)::float8 AS count,
		       COALESCE(sum(s.target_value),0)::float8 AS value
		FROM scoped s LEFT JOIN stage_master sm ON sm.id = s.stage_id
		GROUP BY 1, 2, 3 ORDER BY 3`, args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}

	byUser, err := h.rows(r, scopeCTE+`
		SELECT u.name, count(*)::float8 AS opportunities,
		       COALESCE(sum(s.target_value),0)::float8 AS target,
		       COALESCE(sum(s.closed_amount) FILTER (WHERE s.stage_outcome = 'won'),0)::float8 AS closed,
		       count(*) FILTER (WHERE s.stage_outcome = 'won')::float8 AS wins
		FROM scoped s JOIN users u ON u.id = COALESCE(s.lead_source_user_id, s.created_by)
		GROUP BY u.name ORDER BY closed DESC, opportunities DESC LIMIT 10`, args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}

	s := map[string]any{}
	if len(summary) > 0 {
		s = summary[0]
	}

	// Cumulative (running total) view of the same window: one row per bucket
	// with cum_target / cum_closed / cum_created / cum_wins so the dashboard
	// can toggle between per-period and cumulative trend charts.
	closedBy := map[string]map[string]any{}
	for _, row := range closed {
		if b := bucketKey(row["bucket"]); b != "" {
			closedBy[b] = row
		}
	}
	cumulative := []map[string]any{}
	var cumTarget, cumClosed, cumCreated, cumWins float64
	for _, row := range created {
		b := bucketKey(row["bucket"])
		cumTarget += num(row["target"])
		cumCreated += num(row["created"])
		if c, ok := closedBy[b]; ok {
			cumClosed += num(c["closed"])
			cumWins += num(c["wins"])
		}
		cumulative = append(cumulative, map[string]any{
			"bucket": row["bucket"], "cum_target": cumTarget, "cum_closed": cumClosed,
			"cum_created": cumCreated, "cum_wins": cumWins,
		})
	}

	services.JSON(w, http.StatusOK, map[string]any{
		"period": period, "summary": s,
		"created_series": created, "closed_series": closed,
		"cumulative_series": cumulative,
		"funnel": funnel, "by_user": byUser,
	})
}

// num coerces a pgx numeric (float8 here, but defend against string/json
// numbers) into a float64 for running-total math.
func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int64:
		return float64(n)
	}
	return 0
}

// bucketKey normalizes a generate_series bucket (string or time.Time
// depending on the driver) into a map key; "" means unrecognizable.
func bucketKey(v any) string {
	switch b := v.(type) {
	case string:
		return b
	case time.Time:
		return b.Format(time.RFC3339)
	}
	return ""
}

// SalesDetails is the drill-down behind every dashboard chart: it returns the
// actual opportunity rows that make up an aggregate. The view parameter picks
// the slice (created / closed / stage / outcome / all-in-scope), and bucket
// (an ISO date inside the clicked period) narrows time charts to the clicked
// bar/point. Scoping is identical to SalesAnalytics, so a manager can never
// drill wider than the dashboard they were looking at.
func (h *Handler) SalesDetails(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	q := r.URL.Query()
	period := q.Get("period")
	if !allowedPeriods[period] {
		period = "month"
	}
	userID, leadID, managerID, err := h.resolveScope(r, p, q.Get("user_id"), q.Get("lead_id"), q.Get("manager_id"))
	if err != nil {
		services.Error(w, r, err)
		return
	}
	args := []any{p.OrgID, userID, leadID, managerID}
	where := "true"
	view := q.Get("view")
	bucket := q.Get("bucket")

	switch view {
	case "created":
		if bucket != "" {
			args = append(args, bucket)
			where += fmt.Sprintf(" AND date_trunc('%s', s.created_at) = date_trunc('%s', $%d::date)", period, period, len(args))
		}
	case "closed":
		where += " AND s.stage_outcome = 'won'"
		if bucket != "" {
			args = append(args, bucket)
			where += fmt.Sprintf(" AND date_trunc('%s', s.closed_at) = date_trunc('%s', $%d::date)", period, period, len(args))
		}
	case "stage":
		stage := q.Get("stage")
		if stage == "" || stage == "No stage" {
			where += " AND sm.id IS NULL"
		} else {
			args = append(args, stage)
			where += fmt.Sprintf(" AND lower(sm.name) = lower($%d)", len(args))
		}
	case "outcome":
		switch q.Get("outcome") {
		case "won":
			where += " AND s.stage_outcome = 'won'"
		case "lost":
			where += " AND s.stage_outcome = 'lost'"
		default: // open
			where += " AND s.stage_outcome IS DISTINCT FROM 'won' AND s.stage_outcome IS DISTINCT FROM 'lost' AND s.status = 'active'"
		}
	case "user":
		if uid := q.Get("person_id"); uid != "" {
			args = append(args, uid)
			where += fmt.Sprintf(" AND COALESCE(s.lead_source_user_id, s.created_by)::text = $%d", len(args))
		}
	}

	rows, err := h.rows(r, scopeCTE+`
		SELECT s.id::text AS id, COALESCE(s.opportunity_number, '') AS number,
		       s.name,
		       COALESCE(co.name, '') AS customer,
		       COALESCE(sm.name, 'No stage') AS stage,
		       COALESCE(sm.percentage, 0)::float8 AS stage_pct,
		       COALESCE(u.name, '') AS owner,
		       COALESCE(s.target_value, 0)::float8 AS target_value,
		       COALESCE(s.closed_amount, 0)::float8 AS closed_amount,
		       COALESCE(s.stage_outcome::text, '') AS outcome,
		       s.created_at, s.closed_at
		FROM scoped s
		LEFT JOIN organizations co ON co.id = s.customer_org_id
		LEFT JOIN stage_master sm ON sm.id = s.stage_id
		LEFT JOIN users u ON u.id = COALESCE(s.lead_source_user_id, s.created_by)
		WHERE `+where+`
		ORDER BY s.created_at DESC
		LIMIT 500`, args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": rows, "total": len(rows), "view": view})
}
