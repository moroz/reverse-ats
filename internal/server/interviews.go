package server

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/moroz/reverse-ats/internal/store"
)

func (s *Server) calendar(c *echo.Context) error {
	events, err := s.store.Interviews()
	if err != nil {
		return echo.NewHTTPError(500, "Could not load interviews")
	}
	roles, err := s.store.InterviewRoles()
	if err != nil {
		return echo.NewHTTPError(500, "Could not load applications")
	}
	return c.JSON(200, map[string]any{"events": events, "roles": roles})
}

func (s *Server) changeInterview(c *echo.Context) error {
	var body struct {
		JobID  int64     `json:"jobId"`
		Start  time.Time `json:"start"`
		End    time.Time `json:"end"`
		Hidden bool      `json:"hidden"`
	}
	id := c.Param("id")
	if err := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 4096)).Decode(&body); err != nil {
		return echo.NewHTTPError(400, "Invalid interview details")
	}
	if !body.Hidden {
		var exists int
		if err := s.store.DB.QueryRow(`SELECT 1 FROM jobs WHERE id=? AND (status IN ('applied','interviewing','offer') OR id IN (SELECT job_id FROM interviews WHERE id=?))`, body.JobID, id).Scan(&exists); err != nil {
			return echo.NewHTTPError(400, "Choose an application")
		}
	}
	if id == "" {
		if body.Hidden || body.Start.IsZero() || (!body.End.IsZero() && !body.End.After(body.Start)) {
			return echo.NewHTTPError(400, "Choose a start and a later end time")
		}
		end := ""
		if !body.End.IsZero() {
			end = store.InterviewTime(body.End)
		}
		_, err := s.store.DB.Exec(`INSERT INTO interviews(id,job_id,starts_at,ends_at,source,stamp) VALUES(?,?,?,?,'manual',?)`, rand.Text(), body.JobID, store.InterviewTime(body.Start), end, store.NowISO())
		if err != nil {
			return echo.NewHTTPError(500, "Could not save interview")
		}
		s.store.NotifyWrite()
	} else if err := s.store.ChangeInterview(id, body.JobID, body.Hidden); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return echo.NewHTTPError(404, "Interview no longer available")
		}
		return echo.NewHTTPError(500, "Could not update interview")
	}
	return c.NoContent(http.StatusNoContent)
}
