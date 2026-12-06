// Package routes — routes.go: analytics service endpoint registrations.
package routes

import (
	"net/http"

	"analytics/handler"
	"analytics/services"
)

// New builds the HTTP mux with all analytics routes wired.
func New(h *handler.Handler, jwtm *services.Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", Health("analytics"))
	mux.HandleFunc("GET /openapi.yaml", OpenAPI)

	authn := Authn(jwtm)
	sales := func(next http.Handler) http.Handler { return authn(RequireFeature(h.DB, "sales")(next)) }
	reports := func(next http.Handler) http.Handler { return authn(RequireFeature(h.DB, "reports")(next)) }
	mux.Handle("GET /api/v1/dashboard/user", sales(http.HandlerFunc(h.UserDashboard)))
	mux.Handle("GET /api/v1/dashboard/lead", sales(
		RequireRole(services.RoleLead, services.RoleManager, services.RoleMD)(http.HandlerFunc(h.LeadDashboard))))
	mux.Handle("GET /api/v1/dashboard/manager", sales(
		RequireRole(services.RoleManager, services.RoleMD)(http.HandlerFunc(h.ManagerDashboard))))
	mux.Handle("GET /api/v1/dashboard/hr", sales(
		RequireRole(services.RoleHRAdmin)(http.HandlerFunc(h.HRDashboard))))
	mux.Handle("GET /api/v1/dashboard/admin", sales(
		RequireRole(services.RoleSuperAdmin)(http.HandlerFunc(h.AdminDashboard))))
	mux.Handle("GET /api/v1/analytics/sales", sales(http.HandlerFunc(h.SalesAnalytics)))
	mux.Handle("GET /api/v1/analytics/sales/details", sales(http.HandlerFunc(h.SalesDetails)))
	mux.Handle("GET /api/v1/dashboards", authn(http.HandlerFunc(h.ListMyDashboards)))
	mux.Handle("POST /api/v1/dashboards", authn(http.HandlerFunc(h.SaveMyDashboard)))
	mux.Handle("GET /api/v1/dashboards/{id}", authn(http.HandlerFunc(h.GetMyDashboard)))
	mux.Handle("PATCH /api/v1/dashboards/{id}", authn(http.HandlerFunc(h.UpdateMyDashboard)))
	mux.Handle("DELETE /api/v1/dashboards/{id}", authn(http.HandlerFunc(h.DeleteMyDashboard)))
	mux.Handle("GET /api/v1/analytics/approval-sla", reports(http.HandlerFunc(h.ApprovalSLA)))
	mux.Handle("GET /api/v1/reports/builder/meta", reports(http.HandlerFunc(h.ReportBuilderMeta)))
	mux.Handle("GET /api/v1/reports/builder/run", reports(http.HandlerFunc(h.ReportBuilderRun)))
	mux.Handle("GET /api/v1/reports/saved", reports(http.HandlerFunc(h.ListSavedReports)))
	mux.Handle("POST /api/v1/reports/saved", reports(http.HandlerFunc(h.CreateSavedReport)))
	mux.Handle("PATCH /api/v1/reports/saved/{id}", reports(http.HandlerFunc(h.UpdateSavedReport)))
	mux.Handle("DELETE /api/v1/reports/saved/{id}", reports(http.HandlerFunc(h.DeleteSavedReport)))
	mux.Handle("GET /api/v1/reports/{type}/export", reports(http.HandlerFunc(h.ExportReport)))
	mux.Handle("GET /api/v1/reports/tracker", reports(http.HandlerFunc(h.TeamTracker)))
	mux.Handle("GET /api/v1/reports/project-hours", reports(http.HandlerFunc(h.ProjectHours)))
	mux.Handle("GET /api/v1/reports/attendance", reports(http.HandlerFunc(h.AttendanceReport)))

	return Chain(mux, Logger, CORS)
}
