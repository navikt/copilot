package store

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/navikt/copilot/apps/copilot-survey/internal/survey"
)

// Hidden returns a survey's hidden texts as HiddenKey(field, hash).
func (s *Store) Hidden(ctx context.Context, surveyID string) (map[string]bool, error) {
	rows, err := s.Pool.Query(ctx, `SELECT field, text_hash FROM survey_freetext_hidden WHERE survey_id = $1`, surveyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var f, h string
		if err := rows.Scan(&f, &h); err != nil {
			return nil, err
		}
		out[survey.HiddenKey(f, h)] = true
	}
	return out, rows.Err()
}

// Hide hides a text in a survey field, by its hash.
func (s *Store) Hide(ctx context.Context, surveyID, field, hash string) error {
	// An admin may have read the answers just before purge removed them.
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('survey_results:' || $1))`, surveyID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO survey_freetext_hidden (survey_id, field, text_hash)
			SELECT $1::text, $2, $3 WHERE EXISTS (SELECT 1 FROM survey_answers WHERE survey_id = $1)
			ON CONFLICT DO NOTHING`, surveyID, field, hash)
		return err
	})
}
