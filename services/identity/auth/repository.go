package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

type profileInsertData struct {
	DateOfBirth           *time.Time
	Gender                *string
	AddressLine           *string
	EmergencyContactName  *string
	EmergencyContactPhone *string
	MedicalNotes          *string
	BloodType             *string
	Allergies             *string
	ChronicConditions     *string
}

type providerInsertData struct {
	ID             uuid.UUID
	STRNumber      string
	SIPNumber      string
	STRDocumentURL *string
	SIPDocumentURL *string
	Specialization string
	HourlyRate     decimal.Decimal
	Bio            *string
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func insertUserRow(ctx context.Context, tx pgx.Tx, u *User) error {
	query := `
		INSERT INTO users (id, email, password_hash, full_name, phone_number, role, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	_, err := tx.Exec(ctx, query, u.ID, u.Email, u.PasswordHash, u.FullName, u.PhoneNumber, u.Role, u.IsActive, u.CreatedAt, u.UpdatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrUserAlreadyExists
		}
		return fmt.Errorf("insert user error: %w", err)
	}
	return nil
}

func insertProfileRow(ctx context.Context, tx pgx.Tx, userID uuid.UUID, p *profileInsertData, now time.Time) error {
	query := `
		INSERT INTO user_profiles (
			user_id, date_of_birth, gender, address_line, emergency_contact_name, emergency_contact_phone,
			medical_notes, blood_type, allergies, chronic_conditions, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
	`
	_, err := tx.Exec(
		ctx, query, userID, p.DateOfBirth, p.Gender, p.AddressLine,
		p.EmergencyContactName, p.EmergencyContactPhone, p.MedicalNotes,
		p.BloodType, p.Allergies, p.ChronicConditions, now,
	)
	if err != nil {
		return fmt.Errorf("insert user profile error: %w", err)
	}
	return nil
}

func (r *Repository) CreatePatientTx(ctx context.Context, u *User, p *profileInsertData) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin patient transaction error: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := insertUserRow(ctx, tx, u); err != nil {
		return err
	}
	if err := insertProfileRow(ctx, tx, u.ID, p, u.CreatedAt); err != nil {
		return err
	}
	if err := identitycopy.AppendUser(ctx, tx, u.ID); err != nil {
		return err
	}
	if err := audit.Append(ctx, tx, "identity", audit.Entry{UserID: &u.ID, UserRole: u.Role, Action: "USER_REGISTERED", EntityType: "USER", EntityID: u.ID.String(), Changes: map[string]any{"role": u.Role}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) CreateProviderTx(ctx context.Context, u *User, prov *providerInsertData, prof *profileInsertData) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin provider transaction error: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := insertUserRow(ctx, tx, u); err != nil {
		return err
	}
	if prof != nil {
		if err := insertProfileRow(ctx, tx, u.ID, prof, u.CreatedAt); err != nil {
			return err
		}
	}

	provQuery := `
		INSERT INTO healthcare_providers (
			id, user_id, str_number, sip_number, specialization, hourly_rate,
			str_document_url, sip_document_url, bio, is_verified, verification_status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, false, 'PENDING', $10, $10)
	`
	if _, err := tx.Exec(
		ctx, provQuery, prov.ID, u.ID, prov.STRNumber, prov.SIPNumber,
		prov.Specialization, prov.HourlyRate, prov.STRDocumentURL, prov.SIPDocumentURL, prov.Bio, u.CreatedAt,
	); err != nil {
		if isUniqueViolation(err) {
			return ErrUserAlreadyExists
		}
		return fmt.Errorf("insert healthcare_provider error: %w", err)
	}
	if err := identitycopy.AppendUser(ctx, tx, u.ID); err != nil {
		return err
	}
	if err := identitycopy.AppendProvider(ctx, tx, prov.ID); err != nil {
		return err
	}
	if err := audit.Append(ctx, tx, "identity", audit.Entry{UserID: &u.ID, UserRole: u.Role, Action: "PROVIDER_REGISTERED", EntityType: "HEALTHCARE_PROVIDER", EntityID: prov.ID.String(), Changes: map[string]any{"role": u.Role}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	query := `
		SELECT u.id, u.email, u.password_hash, u.full_name, u.phone_number, u.role::text,
		       u.is_active, hp.id, COALESCE(hp.is_verified, false), u.created_at, u.updated_at
		FROM users u
		LEFT JOIN healthcare_providers hp ON hp.user_id = u.id
		WHERE u.email = $1
	`
	return scanAuthUser(r.pool.QueryRow(ctx, query, email))
}

func (r *Repository) GetUserByID(ctx context.Context, id uuid.UUID) (*User, error) {
	query := `
		SELECT u.id, u.email, u.password_hash, u.full_name, u.phone_number, u.role::text,
		       u.is_active, hp.id, COALESCE(hp.is_verified, false), u.created_at, u.updated_at
		FROM users u
		LEFT JOIN healthcare_providers hp ON hp.user_id = u.id
		WHERE u.id = $1
	`
	return scanAuthUser(r.pool.QueryRow(ctx, query, id))
}

func scanAuthUser(row pgx.Row) (*User, error) {
	u := &User{}
	err := row.Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.PhoneNumber,
		&u.Role, &u.IsActive, &u.ProviderID, &u.IsVerified, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("scan auth user error: %w", err)
	}
	return u, nil
}

func (r *Repository) GetMe(ctx context.Context, id uuid.UUID) (*MeResponse, error) {
	user, err := r.GetUserByID(ctx, id)
	if err != nil {
		return nil, err
	}

	profile, err := r.fetchPatientProfile(ctx, id)
	if err != nil {
		return nil, err
	}
	var provider *ProviderProfile
	if user.ProviderID != nil {
		provider, err = r.fetchProviderProfile(ctx, id)
		if err != nil {
			return nil, err
		}
	}

	return &MeResponse{
		ID:          user.ID,
		Email:       user.Email,
		FullName:    user.FullName,
		PhoneNumber: user.PhoneNumber,
		Role:        user.Role,
		IsActive:    user.IsActive,
		CreatedAt:   user.CreatedAt,
		UpdatedAt:   user.UpdatedAt,
		Profile:     profile,
		Provider:    provider,
	}, nil
}

func (r *Repository) fetchPatientProfile(ctx context.Context, userID uuid.UUID) (*PatientProfile, error) {
	query := `
		SELECT TO_CHAR(date_of_birth, 'YYYY-MM-DD'), gender::text, address_line,
		       emergency_contact_name, emergency_contact_phone, medical_notes,
		       blood_type, allergies, chronic_conditions
		FROM user_profiles
		WHERE user_id = $1
	`
	p := &PatientProfile{}
	err := r.pool.QueryRow(ctx, query, userID).Scan(
		&p.DateOfBirth, &p.Gender, &p.AddressLine,
		&p.EmergencyContactName, &p.EmergencyContactPhone, &p.MedicalNotes,
		&p.BloodType, &p.Allergies, &p.ChronicConditions,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fetch user profile error: %w", err)
	}
	return p, nil
}

func (r *Repository) fetchProviderProfile(ctx context.Context, userID uuid.UUID) (*ProviderProfile, error) {
	query := `
		SELECT id, str_number, sip_number, str_document_url, sip_document_url,
		       specialization, hourly_rate, bio, rating, total_reviews,
		       is_verified, verification_status
		FROM healthcare_providers
		WHERE user_id = $1
	`
	hp := &ProviderProfile{}
	err := r.pool.QueryRow(ctx, query, userID).Scan(
		&hp.ID, &hp.STRNumber, &hp.SIPNumber, &hp.STRDocumentURL, &hp.SIPDocumentURL,
		&hp.Specialization, &hp.HourlyRate, &hp.Bio, &hp.Rating, &hp.TotalReviews,
		&hp.IsVerified, &hp.VerificationStatus,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fetch provider profile error: %w", err)
	}
	return hp, nil
}

func (r *Repository) UpdateProfileTx(ctx context.Context, userID uuid.UUID, role string, providerID *uuid.UUID, dob *time.Time, gender *string, addr *string, req *UpdateProfileRequest) (bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin profile update tx error: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := identitycopy.LockUser(ctx, tx, userID); err != nil {
		return false, fmt.Errorf("lock profile user: %w", err)
	}
	if err := updateUserContactTx(ctx, tx, userID, req); err != nil {
		return false, err
	}
	if err := upsertProfileTx(ctx, tx, userID, dob, gender, addr, req); err != nil {
		return false, err
	}
	var credentialChanged bool
	if providerID != nil {
		credentialChanged, err = updateProviderFieldsTx(ctx, tx, *providerID, req)
		if err != nil {
			return false, err
		}
		if err := protectCredentialFiles(ctx, tx, userID, req); err != nil {
			return false, err
		}
	}
	if err := identitycopy.AppendUser(ctx, tx, userID); err != nil {
		return false, err
	}
	if providerID != nil {
		if err := identitycopy.AppendProvider(ctx, tx, *providerID); err != nil {
			return false, err
		}
	}
	if err := audit.Append(ctx, tx, "identity", audit.Entry{UserID: &userID, UserRole: role, Action: "PROFILE_UPDATED", EntityType: "USER", EntityID: userID.String(), Changes: map[string]any{"provider_id": providerID, "verification_reset": credentialChanged}}); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return credentialChanged, nil
}

func updateUserContactTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, req *UpdateProfileRequest) error {
	if req.FullName == nil && req.PhoneNumber == nil {
		return nil
	}
	query := `
		UPDATE users
		SET full_name = COALESCE($1, full_name),
		    phone_number = COALESCE($2, phone_number)
		WHERE id = $3
	`
	if _, err := tx.Exec(ctx, query, req.FullName, req.PhoneNumber, userID); err != nil {
		if isUniqueViolation(err) {
			return ErrUserAlreadyExists
		}
		return fmt.Errorf("update user contact error: %w", err)
	}
	return nil
}

func upsertProfileTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, dob *time.Time, gender *string, addr *string, req *UpdateProfileRequest) error {
	query := `
		INSERT INTO user_profiles (
			user_id, date_of_birth, gender, address_line,
			emergency_contact_name, emergency_contact_phone, medical_notes,
			blood_type, allergies, chronic_conditions
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (user_id) DO UPDATE SET
			date_of_birth = COALESCE(EXCLUDED.date_of_birth, user_profiles.date_of_birth),
			gender = COALESCE(EXCLUDED.gender, user_profiles.gender),
			address_line = COALESCE(EXCLUDED.address_line, user_profiles.address_line),
			emergency_contact_name = COALESCE(EXCLUDED.emergency_contact_name, user_profiles.emergency_contact_name),
			emergency_contact_phone = COALESCE(EXCLUDED.emergency_contact_phone, user_profiles.emergency_contact_phone),
			medical_notes = COALESCE(EXCLUDED.medical_notes, user_profiles.medical_notes),
			blood_type = COALESCE(EXCLUDED.blood_type, user_profiles.blood_type),
			allergies = COALESCE(EXCLUDED.allergies, user_profiles.allergies),
			chronic_conditions = COALESCE(EXCLUDED.chronic_conditions, user_profiles.chronic_conditions)
	`
	_, err := tx.Exec(
		ctx, query, userID, dob, gender, addr,
		req.EmergencyContactName, req.EmergencyContactPhone, req.MedicalNotes,
		req.BloodType, req.Allergies, req.ChronicConditions,
	)
	if err != nil {
		return fmt.Errorf("upsert user profile error: %w", err)
	}
	return nil
}

func updateProviderFieldsTx(ctx context.Context, tx pgx.Tx, providerID uuid.UUID, req *UpdateProfileRequest) (bool, error) {
	if req.Specialization == nil && req.HourlyRate == nil && req.Bio == nil && req.STRDocumentURL == nil && req.SIPDocumentURL == nil {
		return false, nil
	}
	var currentSpec string
	var currentSTR, currentSIP *string
	var currentlyVerified bool
	if err := tx.QueryRow(
		ctx,
		"SELECT specialization, str_document_url, sip_document_url, is_verified FROM healthcare_providers WHERE id = $1 FOR NO KEY UPDATE",
		providerID,
	).Scan(&currentSpec, &currentSTR, &currentSIP, &currentlyVerified); err != nil {
		return false, fmt.Errorf("lock provider profile error: %w", err)
	}

	specChanged := req.Specialization != nil && strings.TrimSpace(*req.Specialization) != strings.TrimSpace(currentSpec)
	strChanged := ptrStringDiffers(req.STRDocumentURL, currentSTR)
	sipChanged := ptrStringDiffers(req.SIPDocumentURL, currentSIP)
	mustResetVerification := currentlyVerified && (specChanged || strChanged || sipChanged)

	query := `
		UPDATE healthcare_providers
		SET specialization = COALESCE($1, specialization),
		    hourly_rate = COALESCE($2, hourly_rate),
		    bio = COALESCE($3, bio),
		    str_document_url = COALESCE($4, str_document_url),
		    sip_document_url = COALESCE($5, sip_document_url),
		    is_verified = CASE WHEN $7 THEN FALSE ELSE is_verified END,
		    verification_status = CASE WHEN $7 THEN 'PENDING' ELSE verification_status END,
		    verified_at = CASE WHEN $7 THEN NULL ELSE verified_at END,
		    rejection_reason = CASE WHEN $7 THEN NULL ELSE rejection_reason END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $6
	`
	if _, err := tx.Exec(
		ctx, query, req.Specialization, req.HourlyRate, req.Bio, req.STRDocumentURL, req.SIPDocumentURL, providerID, mustResetVerification,
	); err != nil {
		return false, fmt.Errorf("update provider profile error: %w", err)
	}
	return mustResetVerification, nil
}

func ptrStringDiffers(next *string, current *string) bool {
	if next == nil {
		return false
	}
	if current == nil {
		return strings.TrimSpace(*next) != ""
	}
	return strings.TrimSpace(*next) != strings.TrimSpace(*current)
}
