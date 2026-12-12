package store

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/moroz/reverse-ats/internal/model"
)

var ErrSourceNotFound = errors.New("source not found")

func (s *Store) ListSources() ([]model.Source, error) {
	rows, err := s.DB.Query(`SELECT id, type, board, company, eu, follow_links, max_links, company_domain,
	  enabled, last_scraped_at, last_count, last_error FROM sources ORDER BY type, lower(board)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Source{}
	for rows.Next() {
		var src model.Source
		if err := rows.Scan(&src.ID, &src.Type, &src.Board, &src.Company, &src.EU, &src.FollowLinks, &src.MaxLinks,
			&src.CompanyDomain, &src.Enabled, &src.LastScrapedAt, &src.LastCount, &src.LastError); err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// SaveSources updates the sources that have an ID and inserts the others.
func (s *Store) SaveSources(sources []model.Source) error {
	return s.WithTx(func(tx *sql.Tx) error {
		for _, src := range sources {
			var err error
			if src.ID == 0 {
				_, err = tx.Exec(`INSERT INTO sources (type, board, company, eu, follow_links, max_links, company_domain, enabled, created_at)
				  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					src.Type, src.Board, src.Company, src.EU, src.FollowLinks, src.MaxLinks, src.CompanyDomain, src.Enabled, NowISO())
			} else {
				_, err = tx.Exec(`UPDATE sources SET board = ?, company = ?, eu = ?, follow_links = ?, max_links = ?, company_domain = ?, enabled = ?
				  WHERE id = ?`,
					src.Board, src.Company, src.EU, src.FollowLinks, src.MaxLinks, src.CompanyDomain, src.Enabled, src.ID)
			}
			if err != nil {
				return fmt.Errorf("%s/%s: %w", src.Type, src.Board, err)
			}
		}
		return nil
	})
}

func (s *Store) SetSourceEnabled(id int64, enabled bool) error {
	return s.changeSource(id, "UPDATE sources SET enabled = ? WHERE id = ?", enabled, id)
}

func (s *Store) DeleteSource(id int64) error {
	return s.changeSource(id, "DELETE FROM sources WHERE id = ?", id)
}

// RecordScrape stores the outcome of a scrape. When it failed without finding anything,
// the last known count is kept.
func (s *Store) RecordScrape(id int64, count int, scrapeErr error) error {
	var message *string
	if scrapeErr != nil {
		m := scrapeErr.Error()
		message = &m
	}
	return s.changeSource(id, `UPDATE sources SET last_scraped_at = ?, last_error = ?,
	  last_count = CASE WHEN ? THEN last_count ELSE ? END WHERE id = ?`,
		NowISO(), message, scrapeErr != nil && count == 0, count, id)
}

func (s *Store) changeSource(id int64, query string, args ...any) error {
	return s.WithTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(query, args...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return fmt.Errorf("%w: #%d", ErrSourceNotFound, id)
		}
		return nil
	})
}
