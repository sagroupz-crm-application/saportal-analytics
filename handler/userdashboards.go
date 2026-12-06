// Package handler — userdashboards.go: CRUD for personalized user dashboards.
// A dashboard config is a validated widget list produced either by the AI
// generator (ai service) or hand-picked by the user; this handler only stores
// and serves it, enforcing owner-only access and soft delete.
package handler

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"analytics/services"
	"github.com/jackc/pgx/v5"
)

type dashboardConfig struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Widgets     []dashboardTile `json:"widgets"`
}

type dashboardTile struct {
	ID    string            `json:"id"`
	Title string            `json:"title,omitempty"`
	Size  string            `json:"size,omitempty"` // "half" | "full" (default half)
	Params map[string]string `json:"params,omitempty"`
}

const maxWidgetsPerDashboard = 12

func validDashboardConfig(cfg dashboardConfig) (dashboardConfig, error) {
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Name == "" || len([]rune(cfg.Name)) > 120 {
		return cfg, services.BadRequest("name is required (2–120 characters)")
	}
	if len(cfg.Description) > 500 {
		return cfg, services.BadRequest("description must be 500 characters or fewer")
	}
	if len(cfg.Widgets) == 0 {
		return cfg, services.BadRequest("a dashboard needs at least one widget")
	}
	if len(cfg.Widgets) > maxWidgetsPerDashboard {
		return cfg, services.BadRequest("a dashboard can have at most " + strconv.Itoa(maxWidgetsPerDashboard) + " widgets")
	}
	for i := range cfg.Widgets {
		cfg.Widgets[i].ID = strings.TrimSpace(cfg.Widgets[i].ID)
		cfg.Widgets[i].Size = strings.TrimSpace(cfg.Widgets[i].Size)
		if cfg.Widgets[i].Size != "full" {
			cfg.Widgets[i].Size = "half"
		}
		if len(cfg.Widgets[i].Title) > 120 {
			return cfg, services.BadRequest("widget title is too long")
		}
	}
	return cfg, nil
}


// ListMyDashboards returns the caller's saved dashboards, newest first.
func (h *Handler) ListMyDashboards(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	rows, err := h.DB.Query(r.Context(), `
		SELECT id::text, name, description, config, updated_at
		FROM user_dashboards
		WHERE user_id = $1 AND is_active
		ORDER BY updated_at DESC LIMIT 50`, p.UserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, description string
		var config map[string]any
		var updatedAt time.Time
		if err := rows.Scan(&id, &name, &description, &config, &updatedAt); err != nil {
			services.Error(w, r, err)
			return
		}
		out = append(out, map[string]any{"id": id, "name": name, "description": description, "config": config, "updated_at": updatedAt})
	}
	services.JSON(w, http.StatusOK, map[string]any{"data": out})
}

// SaveMyDashboard creates a new personalized dashboard for the caller.
func (h *Handler) SaveMyDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	var cfg dashboardConfig
	if err := services.Decode(r, &cfg); err != nil {
		services.Error(w, r, err)
		return
	}
	cfg, err := validDashboardConfig(cfg)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	var id string
	if err := h.DB.QueryRow(r.Context(), `
		INSERT INTO user_dashboards (org_id, user_id, name, description, config)
		VALUES ($1, $2, $3, $4, $5) RETURNING id::text`,
		p.OrgID, p.UserID, cfg.Name, cfg.Description, map[string]any{"widgets": cfg.Widgets}).Scan(&id); err != nil {
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

// UpdateMyDashboard renames or rewrites one of the caller's dashboards.
func (h *Handler) UpdateMyDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id := services.IDFromPath(r, "id")
	var cfg dashboardConfig
	if err := services.Decode(r, &cfg); err != nil {
		services.Error(w, r, err)
		return
	}
	cfg, err := validDashboardConfig(cfg)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE user_dashboards SET name = $3, description = $4, config = $5, updated_at = now()
		WHERE id = $1 AND user_id = $2 AND is_active`,
		id, p.UserID, cfg.Name, cfg.Description, map[string]any{"widgets": cfg.Widgets})
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("dashboard not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// DeleteMyDashboard soft-deletes one of the caller's dashboards.
func (h *Handler) DeleteMyDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id := services.IDFromPath(r, "id")
	tag, err := h.DB.Exec(r.Context(),
		`UPDATE user_dashboards SET is_active = false, updated_at = now() WHERE id = $1 AND user_id = $2 AND is_active`,
		id, p.UserID)
	if err != nil {
		services.Error(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		services.Error(w, r, services.NotFound("dashboard not found"))
		return
	}
	services.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// GetMyDashboard returns a single dashboard (owner only); 404 otherwise so
// ids cannot be probed across users.
func (h *Handler) GetMyDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := services.FromContext(r.Context())
	id := services.IDFromPath(r, "id")
	var name, description string
	var config map[string]any
	var updatedAt time.Time
	err := h.DB.QueryRow(r.Context(), `
		SELECT name, description, config, updated_at FROM user_dashboards
		WHERE id = $1 AND user_id = $2 AND is_active`, id, p.UserID).Scan(&name, &description, &config, &updatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			services.Error(w, r, services.NotFound("dashboard not found"))
			return
		}
		services.Error(w, r, err)
		return
	}
	services.JSON(w, http.StatusOK, map[string]any{"id": id, "name": name, "description": description, "config": config, "updated_at": updatedAt})
}
