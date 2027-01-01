package database

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

func CopyIdentityBaseline(ctx context.Context, tx pgx.Tx) error {
	for _, query := range []string{
		`INSERT INTO booking_users (id, role, is_active, full_name, email, phone_number)
		 SELECT id, role, is_active, full_name, email, phone_number FROM users ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO consultation_users (id, role, is_active, full_name, email, phone_number)
		 SELECT id, role, is_active, full_name, email, phone_number FROM users ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO ambulance_users (id, role, is_active, full_name, email, phone_number)
		 SELECT id, role, is_active, full_name, email, phone_number FROM users ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO booking_providers (id, user_id, is_verified, specialization, str_number, hourly_rate, bio, rating, total_reviews)
		 SELECT id, user_id, is_verified, specialization, str_number, hourly_rate, bio, rating, total_reviews FROM healthcare_providers ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO consultation_providers (id, user_id, is_verified, hourly_rate)
		 SELECT id, user_id, is_verified, hourly_rate FROM healthcare_providers ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO consultation_files (id, uploader_id)
		 SELECT id, uploader_id FROM uploaded_files ON CONFLICT (id) DO NOTHING`,
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			return fmt.Errorf("copy identity baseline: %w", err)
		}
	}
	return nil
}
