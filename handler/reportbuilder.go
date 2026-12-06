// Package handler — reportbuilder.go: dynamic, flexible report engine.
//
// One endpoint pair powers the Reports "report builder" UI: the client picks
// a dataset, picks columns, applies filters, optionally groups by a column —
// and gets a table (JSON preview or CSV download). Every dataset is
// exportable to CSV with the same query, so "all reports exportable" holds
// by construction. SQL is assembled ONLY from the allowlists below; user
// input never reaches the query text (values are bound parameters).
package handler

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"analytics/services"
)

type rbColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Expr  string `json:"-"` // SQL expression — allowlist only
	Group bool   `json:"groupable"`
	Sum   bool   `json:"sum"` // numeric: offered as an aggregate when grouping
}

type rbFilter struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"` // date | user | org | text
}

type rbDataset struct {
	Key        string     `json:"key"`
	Label      string     `json:"label"`
	DateLabel  string     `json:"date_label"`
	From       string     `json:"-"`
	OrgExpr    string     `json:"-"` // org scoping expression
	UserExpr   string     `json:"-"` // field-staff self-scope ("" = n/a)
	DateExpr   string     `json:"-"`
	FixedWhere string     `json:"-"` // always-applied condition ("" = none)
	Columns    []rbColumn `json:"columns"`
	Filters    []rbFilter `json:"filters"`
}

var rbDatasets = []rbDataset{
	{
		Key: "opportunities", Label: "Opportunities", DateLabel: "Created date",
		From: `projects p
			LEFT JOIN organizations c  ON c.id = p.customer_org_id
			LEFT JOIN product_master seg ON seg.id = p.segment_id
			LEFT JOIN product_master ver ON ver.id = p.vertical_id
			LEFT JOIN stage_master st  ON st.id = p.stage_id
			LEFT JOIN users sp ON sp.id = p.salesperson_id`,
		OrgExpr: "p.org_id", UserExpr: "p.salesperson_id", DateExpr: "p.created_at",
		Columns: []rbColumn{
			{Key: "number", Label: "Opportunity #", Expr: "p.opportunity_number", Group: true},
			{Key: "name", Label: "Opportunity", Expr: "p.name", Group: true},
			{Key: "customer", Label: "Customer", Expr: "c.name", Group: true},
			{Key: "segment", Label: "Segment", Expr: "seg.name", Group: true},
			{Key: "vertical", Label: "Vertical", Expr: "ver.name", Group: true},
			{Key: "stage", Label: "Stage", Expr: "st.name", Group: true},
			{Key: "target_value", Label: "Target Value (₹)", Expr: "COALESCE(p.target_value,0)", Sum: true},
			{Key: "closed_amount", Label: "Closed Amount (₹)", Expr: "COALESCE(p.closed_amount,0)", Sum: true},
			{Key: "approval_status", Label: "Approval", Expr: "p.approval_status", Group: true},
			{Key: "salesperson", Label: "Salesperson", Expr: "sp.first_name || ' ' || sp.last_name", Group: true},
			{Key: "status", Label: "Status", Expr: "p.status::text", Group: true},
			{Key: "tentative_close", Label: "Tentative Close", Expr: "p.tentative_close_date::text", Group: true},
			{Key: "created_at", Label: "Created", Expr: "p.created_at::date::text", Group: true},
		},
		Filters: []rbFilter{
			{Key: "from", Label: "From date", Type: "date"},
			{Key: "to", Label: "To date", Type: "date"},
			{Key: "user_id", Label: "Salesperson", Type: "user"},
			{Key: "org_id", Label: "Customer organization", Type: "org"},
			{Key: "status", Label: "Approval status (auto/pending/approved)", Type: "text"},
			{Key: "segment_id", Label: "Segment", Type: "segment"},
			{Key: "stage_id", Label: "Stage", Type: "stage"},
		},
	},
	{
		Key: "visits", Label: "Client Visits", DateLabel: "Visit date",
		From: `visits v
			JOIN users u ON u.id = v.user_id
			LEFT JOIN clients cl ON cl.id = v.client_id`,
		OrgExpr: "v.org_id", UserExpr: "v.user_id", DateExpr: "v.created_at",
		Columns: []rbColumn{
			{Key: "user", Label: "User", Expr: "u.first_name || ' ' || u.last_name", Group: true},
			{Key: "client", Label: "Client", Expr: "cl.name", Group: true},
			{Key: "mode", Label: "Mode", Expr: "v.mode::text", Group: true},
			{Key: "purpose", Label: "Purpose", Expr: "v.purpose"},
			{Key: "km", Label: "KM", Expr: "COALESCE(v.km,0)", Sum: true},
			{Key: "status", Label: "Status", Expr: "v.status::text", Group: true},
			{Key: "date", Label: "Date", Expr: "v.created_at::date::text", Group: true},
		},
		Filters: []rbFilter{
			{Key: "from", Label: "From date", Type: "date"},
			{Key: "to", Label: "To date", Type: "date"},
			{Key: "user_id", Label: "User", Type: "user"},
			{Key: "status", Label: "Status", Type: "text"},
		},
	},
	{
		Key: "attendance", Label: "Attendance", DateLabel: "Day",
		From:    `daily_logs dl JOIN users u ON u.id = dl.user_id`,
		OrgExpr: "dl.org_id", UserExpr: "dl.user_id", DateExpr: "dl.day",
		Columns: []rbColumn{
			{Key: "day", Label: "Date", Expr: "dl.day::text", Group: true},
			{Key: "user", Label: "Employee", Expr: "u.first_name || ' ' || u.last_name", Group: true},
			{Key: "work_mode", Label: "Mode", Expr: "dl.work_mode::text", Group: true},
			{Key: "description", Label: "Description", Expr: "dl.work_description"},
			{Key: "approval", Label: "Approval", Expr: "dl.approval::text", Group: true},
			{Key: "check_in", Label: "Check-in", Expr: "COALESCE(dl.check_in_at::time::text,'')"},
			{Key: "check_out", Label: "Check-out", Expr: "COALESCE(dl.check_out_at::time::text,'')"},
			{Key: "total_km", Label: "KM", Expr: "COALESCE(dl.total_km,0)", Sum: true},
		},
		Filters: []rbFilter{
			{Key: "from", Label: "From date", Type: "date"},
			{Key: "to", Label: "To date", Type: "date"},
			{Key: "user_id", Label: "Employee", Type: "user"},
			{Key: "status", Label: "Work mode (office/wfh/site_visit/od)", Type: "text"},
		},
	},
	{
		Key: "timesheets", Label: "Timesheets", DateLabel: "Work date",
		From: `timesheets t
			JOIN users u ON u.id = t.user_id
			JOIN projects p ON p.id = t.project_id`,
		OrgExpr: "t.org_id", UserExpr: "t.user_id", DateExpr: "t.work_date",
		Columns: []rbColumn{
			{Key: "work_date", Label: "Date", Expr: "t.work_date::text", Group: true},
			{Key: "user", Label: "User", Expr: "u.first_name || ' ' || u.last_name", Group: true},
			{Key: "project", Label: "Project / Opportunity", Expr: "p.name", Group: true},
			{Key: "hours", Label: "Hours", Expr: "COALESCE(t.hours,0)", Sum: true},
			{Key: "description", Label: "Description", Expr: "t.description"},
			{Key: "status", Label: "Status", Expr: "t.status::text", Group: true},
		},
		Filters: []rbFilter{
			{Key: "from", Label: "From date", Type: "date"},
			{Key: "to", Label: "To date", Type: "date"},
			{Key: "user_id", Label: "User", Type: "user"},
			{Key: "status", Label: "Status (submitted/approved/rejected)", Type: "text"},
		},
	},
	{
		Key: "claims", Label: "Expense Claims", DateLabel: "Created date",
		From:    `claims c JOIN users u ON u.id = c.user_id`,
		OrgExpr: "c.org_id", UserExpr: "c.user_id", DateExpr: "c.created_at",
		Columns: []rbColumn{
			{Key: "user", Label: "User", Expr: "u.first_name || ' ' || u.last_name", Group: true},
			{Key: "period_start", Label: "Period Start", Expr: "c.period_start::text", Group: true},
			{Key: "period_end", Label: "Period End", Expr: "c.period_end::text", Group: true},
			{Key: "total_km", Label: "KM", Expr: "COALESCE(c.total_km,0)", Sum: true},
			{Key: "total_amount", Label: "Amount (₹)", Expr: "COALESCE(c.total_amount,0)", Sum: true},
			{Key: "status", Label: "Status", Expr: "c.status::text", Group: true},
		},
		Filters: []rbFilter{
			{Key: "from", Label: "From date", Type: "date"},
			{Key: "to", Label: "To date", Type: "date"},
			{Key: "user_id", Label: "User", Type: "user"},
			{Key: "status", Label: "Status (draft/submitted/tier1_approved/tier2_approved/rejected)", Type: "text"},
		},
	},
	{
		Key: "users", Label: "Users / Hierarchy", DateLabel: "Created date",
		From: `users u
			JOIN organizations o ON o.id = u.org_id
			LEFT JOIN users m ON m.id = u.manager_id`,
		OrgExpr: "u.org_id", UserExpr: "", DateExpr: "u.created_at",
		Columns: []rbColumn{
			{Key: "name", Label: "Name", Expr: "u.first_name || ' ' || u.last_name", Group: true},
			{Key: "employee_code", Label: "Emp Code", Expr: "u.employee_code", Group: true},
			{Key: "email", Label: "Email", Expr: "u.email"},
			{Key: "role", Label: "Role", Expr: "u.role::text", Group: true},
			{Key: "manager", Label: "Reports To", Expr: "m.first_name || ' ' || m.last_name", Group: true},
			{Key: "organization", Label: "Internal Division", Expr: "o.name", Group: true},
			{Key: "active", Label: "Active", Expr: "u.is_active::text", Group: true},
		},
		Filters: []rbFilter{
			{Key: "org_id", Label: "Internal division", Type: "org"},
			{Key: "status", Label: "Role (manager/lead/marketing_user/...)", Type: "text"},
		},
	},
	{
		Key: "items", Label: "Product Items", DateLabel: "Created date",
		From: `product_master pm
			LEFT JOIN product_master b ON b.id = pm.parent_id
			LEFT JOIN product_master v ON v.id = b.parent_id
			LEFT JOIN product_master s ON s.id = v.parent_id`,
		OrgExpr: "pm.org_id", UserExpr: "", DateExpr: "pm.created_at",
		FixedWhere: "pm.level = 4",
		Columns: []rbColumn{
			{Key: "item", Label: "Item", Expr: "pm.name", Group: true},
			{Key: "code", Label: "Item Code", Expr: "pm.item_code", Group: true},
			{Key: "brand", Label: "Brand", Expr: "b.name", Group: true},
			{Key: "vertical", Label: "Vertical", Expr: "v.name", Group: true},
			{Key: "segment", Label: "Segment", Expr: "s.name", Group: true},
			{Key: "unit_price", Label: "Unit Price (₹)", Expr: "COALESCE(pm.unit_price,0)", Sum: true},
			{Key: "price_deviation", Label: "Deviation (±%)", Expr: "COALESCE(pm.price_deviation,0)"},
			{Key: "active", Label: "Active", Expr: "pm.is_active::text", Group: true},
		},
		Filters: []rbFilter{
			{Key: "status", Label: "Active (true/false)", Type: "text"},
		},
	},
}

func init() {
	// Every people-centric dataset gains the same hierarchy dimensions and
	// filters without duplicating fragile SQL definitions across datasets.
	for i := range rbDatasets {
		ds := &rbDatasets[i]
		userExpr := ds.UserExpr
		if ds.Key == "users" {
			userExpr = "u.id"
		}
		if userExpr == "" {
			continue
		}
		// Bind the report root ($1) to the workspace without relying on a
		// dataset-specific organization alias.
		unitExpr := fmt.Sprintf(`(SELECT string_agg(ou.name, ', ' ORDER BY ou.name) FROM user_unit_memberships um JOIN organization_units ou ON ou.id=um.unit_id WHERE um.user_id=%s AND um.workspace_id=client_workspace_id($1))`, userExpr)
		levelExpr := fmt.Sprintf(`(SELECT string_agg(hl.name, ', ' ORDER BY hl.name) FROM user_unit_memberships um JOIN hierarchy_levels hl ON hl.id=um.level_id WHERE um.user_id=%s AND um.workspace_id=client_workspace_id($1))`, userExpr)
		ds.Columns = append(ds.Columns,
			rbColumn{Key: "units", Label: "Organization Units", Expr: unitExpr, Group: true},
			rbColumn{Key: "hierarchy_levels", Label: "Hierarchy Levels", Expr: levelExpr, Group: true})
		ds.Filters = append(ds.Filters,
			rbFilter{Key: "unit_id", Label: "Organization unit (includes children)", Type: "unit"},
			rbFilter{Key: "hierarchy_level_id", Label: "Hierarchy level", Type: "hierarchy_level"})
	}
}

func rbDatasetByKey(key string) *rbDataset {
	for i := range rbDatasets {
		if rbDatasets[i].Key == key {
			return &rbDatasets[i]
		}
	}
	return nil
}

// ReportBuilderMeta describes every dataset so the UI can render pickers.
func (h *Handler) ReportBuilderMeta(w http.ResponseWriter, r *http.Request) {
	services.JSON(w, http.StatusOK, map[string]any{"data": rbDatasets})
}

// ReportBuilderRun executes a builder query: dataset + columns + filters +
// optional group-by. JSON table by default; ?format=csv streams a download.
func (h *Handler) ReportBuilderRun(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	if savedID := r.URL.Query().Get("saved_id"); savedID != "" {
		if err := h.applySavedReport(r, p, savedID); err != nil {
			services.Error(w, r, services.NotFound("saved report not found or not accessible"))
			return
		}
	}
	q := r.URL.Query()
	ds := rbDatasetByKey(q.Get("dataset"))
	if ds == nil {
		services.Error(w, r, services.BadRequest("unknown dataset"))
		return
	}

	// ── SELECT list ──
	var sel []string
	var header []string
	groupCol := findCol(ds, q.Get("group"))
	if groupCol != nil {
		sel = append(sel, groupCol.Expr+` AS "`+groupCol.Label+`"`)
		header = append(header, groupCol.Label)
		sel = append(sel, `count(*) AS "Count"`)
		header = append(header, "Count")
		for _, c := range ds.Columns {
			if c.Sum {
				sel = append(sel, fmt.Sprintf(`COALESCE(sum(%s),0) AS "%s"`, c.Expr, c.Label))
				header = append(header, c.Label+" (total)")
			}
		}
	} else {
		want := map[string]bool{}
		for _, k := range strings.Split(q.Get("columns"), ",") {
			if k = strings.TrimSpace(k); k != "" {
				want[k] = true
			}
		}
		for _, c := range ds.Columns {
			if len(want) == 0 || want[c.Key] {
				sel = append(sel, c.Expr+` AS "`+c.Key+`"`)
				header = append(header, c.Label)
			}
		}
		if len(sel) == 0 {
			sel = append(sel, ds.Columns[0].Expr+` AS "`+ds.Columns[0].Key+`"`)
			header = append(header, ds.Columns[0].Label)
		}
	}

	// ── WHERE — values are bound, never interpolated ──
	where, args := rbBaseScope(ds, p)
	add := func(cond string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf(cond, "$"+strconv.Itoa(len(args))))
	}
	if v := q.Get("from"); v != "" {
		add(ds.DateExpr+"::date >= %s::date", v)
	}
	if v := q.Get("to"); v != "" {
		add(ds.DateExpr+"::date <= %s::date", v)
	}
	// Field staff scope is already restricted to their own records by rbBaseScope.
	if v := q.Get("user_id"); v != "" && ds.UserExpr != "" && !p.Role.IsFieldStaff() {
		add(ds.UserExpr+" = %s::uuid", v)
	}
	if v := q.Get("org_id"); v != "" {
		switch ds.Key {
		case "opportunities":
			add("org_in_subtree(p.customer_org_id, %s::uuid) AND (SELECT workspace_id FROM organizations WHERE id=p.customer_org_id)=client_workspace_id($1)", v)
		case "users":
			add("org_in_subtree(u.org_id, %s::uuid) AND (SELECT workspace_id FROM organizations WHERE id=u.org_id)=client_workspace_id($1)", v)
		}
	}
	if v := q.Get("status"); v != "" {
		switch ds.Key {
		case "opportunities":
			add("p.approval_status = %s", v)
		case "visits":
			add("v.status::text = %s", v)
		case "attendance":
			add("dl.work_mode::text = %s", v)
		case "timesheets":
			add("t.status::text = %s", v)
		case "claims":
			add("c.status::text = %s", v)
		case "users":
			add("u.role::text = %s", v)
		case "items":
			add("pm.is_active::text = %s", v)
		}
	}
	if v := q.Get("segment_id"); v != "" && ds.Key == "opportunities" {
		add("p.segment_id = %s::uuid", v)
	}
	if v := q.Get("stage_id"); v != "" && ds.Key == "opportunities" {
		add("p.stage_id = %s::uuid", v)
	}
	hierarchyUser := ds.UserExpr
	if ds.Key == "users" {
		hierarchyUser = "u.id"
	}
	if v := q.Get("unit_id"); v != "" && hierarchyUser != "" {
		add(`EXISTS (WITH RECURSIVE unit_tree AS (
			SELECT id FROM organization_units WHERE id=%s::uuid AND workspace_id=client_workspace_id($1)
			UNION ALL SELECT ou.id FROM organization_units ou JOIN unit_tree ut ON ou.parent_id=ut.id
		) SELECT 1 FROM user_unit_memberships um WHERE um.user_id=`+hierarchyUser+`
		  AND um.workspace_id=client_workspace_id($1) AND um.unit_id IN (SELECT id FROM unit_tree))`, v)
	}
	if v := q.Get("hierarchy_level_id"); v != "" && hierarchyUser != "" {
		add(`EXISTS (SELECT 1 FROM user_unit_memberships um LEFT JOIN organization_units ou ON ou.id=um.unit_id
			WHERE um.user_id=`+hierarchyUser+` AND um.workspace_id=client_workspace_id($1)
			  AND %s::uuid IN (um.level_id,ou.level_id))`, v)
	}
	if ds.FixedWhere != "" {
		where = append(where, ds.FixedWhere)
	}

	query := `SELECT ` + strings.Join(sel, ", ") + ` FROM ` + ds.From + ` WHERE ` + strings.Join(where, " AND ")
	if groupCol != nil {
		query += ` GROUP BY ` + groupCol.Expr + ` ORDER BY "Count" DESC`
	} else {
		query += ` ORDER BY ` + ds.DateExpr + ` DESC`
	}
	if q.Get("format") != "csv" {
		args = append(args, 500)
		query += ` LIMIT $` + strconv.Itoa(len(args))
	}

	rows, err := h.DB.Query(r.Context(), query, args...)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()

	if q.Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="saportal-%s.csv"`, ds.Key))
		cw := csv.NewWriter(w)
		_ = cw.Write(header)
		vals, ptrs := rbScanPtrs(len(header))
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				break
			}
			rec := make([]string, len(vals))
			for i, v := range vals {
				rec[i] = rbString(v)
			}
			_ = cw.Write(rec)
		}
		cw.Flush()
		return
	}

	out := []map[string]any{}
	vals, ptrs := rbScanPtrs(len(header))
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			services.Error(w, r, err)
			return
		}
		rec := map[string]any{}
		for i, h := range header {
			rec[h] = rbVal(vals[i])
		}
		out = append(out, rec)
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out, "columns": header})
}

// rbBaseScope keeps every query inside the caller's workspace. Field staff can
// report on records assigned to them even when a parent organization created
// the record; the organization-only subtree rule would incorrectly hide those.
func rbBaseScope(ds *rbDataset, p services.Principal) ([]string, []any) {
	workspace := fmt.Sprintf(`EXISTS (SELECT 1 FROM organizations scope_org WHERE scope_org.id=%s AND scope_org.workspace_id=client_workspace_id($1))`, ds.OrgExpr)
	if ds.UserExpr != "" && p.Role.IsFieldStaff() {
		return []string{workspace, fmt.Sprintf("%s = $2::uuid", ds.UserExpr)}, []any{p.OrgID, p.UserID}
	}
	return []string{fmt.Sprintf("org_in_subtree(%s, $1)", ds.OrgExpr)}, []any{p.OrgID}
}

func findCol(ds *rbDataset, key string) *rbColumn {
	if key == "" {
		return nil
	}
	for i := range ds.Columns {
		if ds.Columns[i].Key == key && ds.Columns[i].Group {
			return &ds.Columns[i]
		}
	}
	return nil
}

func rbScanPtrs(n int) ([]any, []any) {
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	return vals, ptrs
}

func rbString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func rbVal(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}
