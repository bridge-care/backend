package auth

import (
	"context"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
)

var (
	uploadURLRegex = regexp.MustCompile(`^/api/v1/uploads/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)
	dummyHashOnce  sync.Once
	dummyHashBytes []byte
)

type FileOwnershipChecker interface {
	IsOwnedByUser(ctx context.Context, fileID uuid.UUID, userID uuid.UUID) (bool, error)
}

type Service struct {
	repo        *Repository
	config      *config.Config
	signer      *token.Signer
	verifier    token.Verifier
	redis       *goredis.Client
	audit       audit.Logger
	fileChecker FileOwnershipChecker
}

func getDummyBcryptHash() []byte {
	dummyHashOnce.Do(func() {
		h, _ := bcrypt.GenerateFromPassword([]byte("bridgecare-dummy-timing-guard"), bcrypt.DefaultCost)
		dummyHashBytes = h
	})
	return dummyHashBytes
}

func NewService(repo *Repository, cfg *config.Config, redisClient *goredis.Client, signer *token.Signer) *Service {
	return &Service{
		repo:     repo,
		config:   cfg,
		signer:   signer,
		verifier: token.NewLocalVerifier(signer.PublicKey()),
		redis:    redisClient,
	}
}

func (s *Service) SetAuditLogger(a audit.Logger) {
	s.audit = a
}

func (s *Service) SetFileOwnershipChecker(c FileOwnershipChecker) {
	s.fileChecker = c
}

func (s *Service) recordAudit(ctx context.Context, userID *uuid.UUID, role, action, entityType, entityID string, changes map[string]any) {
	if s.audit == nil {
		return
	}
	s.audit.RecordBestEffort(ctx, audit.Entry{
		UserID: userID, UserRole: role, Action: action,
		EntityType: entityType, EntityID: entityID, Changes: changes,
	})
}

func (s *Service) RegisterPatient(ctx context.Context, req *RegisterPatientRequest) (*RegisterResponse, error) {
	if err := validateAccountInputs(req.Email, req.Password, req.FullName, req.PhoneNumber); err != nil {
		return nil, err
	}
	dob, err := parseOptionalDate(req.DateOfBirth)
	if err != nil {
		return nil, err
	}
	gender, err := normalizeOptionalGender(req.Gender)
	if err != nil {
		return nil, err
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	user := newUserEntity(req.Email, hash, req.FullName, req.PhoneNumber, "PATIENT", now)
	profile := &profileInsertData{
		DateOfBirth:           dob,
		Gender:                gender,
		AddressLine:           pickNonEmpty(req.AddressLine, req.Address),
		EmergencyContactName:  req.EmergencyContactName,
		EmergencyContactPhone: req.EmergencyContactPhone,
		MedicalNotes:          req.MedicalNotes,
		BloodType:             req.BloodType,
		Allergies:             req.Allergies,
		ChronicConditions:     req.ChronicConditions,
	}
	if err := s.repo.CreatePatientTx(ctx, user, profile); err != nil {
		return nil, err
	}
	return &RegisterResponse{UserID: user.ID, Email: user.Email, FullName: user.FullName, Role: user.Role, CreatedAt: user.CreatedAt}, nil
}

func (s *Service) RegisterProvider(ctx context.Context, req *RegisterProviderRequest) (*RegisterResponse, error) {
	if err := validateProviderRole(req.Role); err != nil {
		return nil, err
	}
	if err := validateAccountInputs(req.Email, req.Password, req.FullName, req.PhoneNumber); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.STRNumber) == "" || strings.TrimSpace(req.SIPNumber) == "" || strings.TrimSpace(req.Specialization) == "" {
		return nil, fmt.Errorf("%w: str_number, sip_number, and specialization are required", ErrValidation)
	}
	if !req.HourlyRate.IsPositive() || !req.HourlyRate.Equal(req.HourlyRate.Round(0)) {
		return nil, fmt.Errorf("%w: hourly_rate must be a positive whole number of rupiah", ErrValidation)
	}
	if hasNonEmptyString(req.STRDocumentURL) || hasNonEmptyString(req.SIPDocumentURL) {
		return nil, fmt.Errorf("%w: credential document URLs must be uploaded after authentication", ErrValidation)
	}
	prov, prof, err := buildProviderPayloads(req)
	if err != nil {
		return nil, err
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	user := newUserEntity(req.Email, hash, req.FullName, req.PhoneNumber, strings.ToUpper(strings.TrimSpace(req.Role)), now)
	if err := s.repo.CreateProviderTx(ctx, user, prov, prof); err != nil {
		return nil, err
	}
	return &RegisterResponse{
		UserID: user.ID, ProviderID: &prov.ID, Email: user.Email, FullName: user.FullName, Role: user.Role, CreatedAt: user.CreatedAt,
	}, nil
}

func (s *Service) Login(ctx context.Context, req *LoginRequest) (*LoginResponse, string, error) {
	user, err := s.repo.GetUserByEmail(ctx, strings.ToLower(strings.TrimSpace(req.Email)))
	if err != nil {
		_ = bcrypt.CompareHashAndPassword(getDummyBcryptHash(), []byte(req.Password))
		s.recordAudit(ctx, nil, "ANONYMOUS", "LOGIN_FAILED", "USER", "", nil)
		return nil, "", ErrInvalidCredentials
	}
	pwdErr := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password))
	if pwdErr != nil || !user.IsActive {
		s.recordAudit(ctx, nil, "ANONYMOUS", "LOGIN_FAILED", "USER", "", nil)
		return nil, "", ErrInvalidCredentials
	}

	sessionID := uuid.NewString()
	accessToken, expiresIn, err := s.generateAccessToken(user, sessionID)
	if err != nil {
		return nil, "", err
	}
	refreshToken, err := s.generateRefreshToken(user, sessionID)
	if err != nil {
		return nil, "", err
	}

	resp := &LoginResponse{
		AccessToken: accessToken,
		TokenType:   "Bearer",
		ExpiresIn:   expiresIn,
		User: UserSummary{
			ID:         user.ID,
			ProviderID: user.ProviderID,
			Email:      user.Email,
			FullName:   user.FullName,
			Role:       user.Role,
			IsVerified: user.IsVerified,
		},
	}
	return resp, refreshToken, nil
}

func (s *Service) RefreshToken(ctx context.Context, refreshToken string) (*RefreshResponse, string, error) {
	claims, err := s.verifier.Verify(ctx, refreshToken, token.Refresh)
	if err != nil {
		return nil, "", ErrInvalidToken
	}
	session := sessionstate.FromClaims(claims)
	if revoked, checkErr := s.IsSessionRevoked(ctx, session); checkErr != nil || revoked {
		return nil, "", ErrInvalidToken
	}
	consumed, err := s.ConsumeRefreshJTI(ctx, claims.ID, claims.ExpiresAt)
	if err != nil || !consumed {
		return nil, "", ErrInvalidToken
	}

	userUUID, err := uuid.Parse(claims.UserID)
	if err != nil {
		return nil, "", ErrInvalidToken
	}
	user, err := s.repo.GetUserByID(ctx, userUUID)
	if err != nil || !user.IsActive {
		return nil, "", ErrInvalidToken
	}

	accessToken, expiresIn, err := s.generateAccessToken(user, session.SessionID)
	if err != nil {
		return nil, "", err
	}
	newRefreshToken, err := s.generateRefreshToken(user, session.SessionID)
	if err != nil {
		return nil, "", err
	}
	session.TokenID = ""
	if revoked, checkErr := s.IsSessionRevoked(ctx, session); checkErr != nil || revoked {
		return nil, "", ErrInvalidToken
	}
	return &RefreshResponse{AccessToken: accessToken, TokenType: "Bearer", ExpiresIn: expiresIn}, newRefreshToken, nil
}

func (s *Service) Logout(ctx context.Context, accessToken string, refreshToken string) error {
	access, _ := s.verifier.Verify(ctx, accessToken, token.Access)
	refresh, _ := s.verifier.Verify(ctx, refreshToken, token.Refresh)
	if access != nil && refresh != nil && (access.UserID != refresh.UserID || (access.SessionID != "" && access.SessionID != refresh.SessionID)) {
		refresh = nil
	}
	checker := sessionstate.New(s.redis)
	var revokedSessionID string
	for _, claims := range []*token.Claims{access, refresh} {
		if claims == nil {
			continue
		}
		sessionID := sessionstate.FromClaims(claims).SessionID
		if sessionID != revokedSessionID {
			if err := checker.RevokeSession(ctx, sessionID, s.refreshTokenTTL()); err != nil {
				return err
			}
			revokedSessionID = sessionID
		}
		if err := s.revokeTokenJTI(ctx, claims.ID, claims.ExpiresAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) GetMe(ctx context.Context, userID uuid.UUID) (*MeResponse, error) {
	return s.repo.GetMe(ctx, userID)
}

func (s *Service) UpdateProfile(ctx context.Context, claims *middleware.UserClaims, req *UpdateProfileRequest) (*MeResponse, error) {
	userID, err := uuid.Parse(claims.UserID)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid user_id", ErrValidation)
	}
	dob, err := parseOptionalDate(req.DateOfBirth)
	if err != nil {
		return nil, err
	}
	gender, err := normalizeOptionalGender(req.Gender)
	if err != nil {
		return nil, err
	}
	if req.HourlyRate != nil && (!req.HourlyRate.IsPositive() || !req.HourlyRate.Equal(req.HourlyRate.Round(0))) {
		return nil, fmt.Errorf("%w: hourly_rate must be a positive whole number of rupiah", ErrValidation)
	}
	var errVal error
	req.STRDocumentURL, errVal = s.validateOwnedDocumentURL(ctx, userID, req.STRDocumentURL)
	if errVal != nil {
		return nil, errVal
	}
	req.SIPDocumentURL, errVal = s.validateOwnedDocumentURL(ctx, userID, req.SIPDocumentURL)
	if errVal != nil {
		return nil, errVal
	}
	if req.Specialization != nil {
		trimmed := strings.TrimSpace(*req.Specialization)
		if trimmed == "" {
			req.Specialization = nil
		} else {
			req.Specialization = &trimmed
		}
	}

	var providerID *uuid.UUID
	if claims.ProviderID != nil {
		parsed, parseErr := uuid.Parse(*claims.ProviderID)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: invalid provider_id", ErrValidation)
		}
		providerID = &parsed
	}
	addr := pickNonEmpty(req.AddressLine, req.Address)
	credentialChanged, err := s.repo.UpdateProfileTx(ctx, userID, claims.Role, providerID, dob, gender, addr, req)
	if err != nil {
		return nil, err
	}
	if credentialChanged {
		ttl := time.Duration(s.config.RefreshTokenExpiryDays) * 24 * time.Hour
		if ttl <= 0 {
			ttl = 7 * 24 * time.Hour
		}
		if err := s.RevokeUserTokensBefore(ctx, userID.String(), ttl); err != nil {
			return nil, err
		}
	}
	return s.repo.GetMe(ctx, userID)
}

func (s *Service) validateOwnedDocumentURL(ctx context.Context, userID uuid.UUID, raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil, nil
	}
	matches := uploadURLRegex.FindStringSubmatch(trimmed)
	if len(matches) != 2 {
		return nil, fmt.Errorf("%w: invalid document URL format", ErrValidation)
	}
	fileID, err := uuid.Parse(matches[1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid document identifier", ErrValidation)
	}
	if s.fileChecker == nil {
		return nil, fmt.Errorf("%w: file ownership verification is unavailable", ErrValidation)
	}
	owned, err := s.fileChecker.IsOwnedByUser(ctx, fileID, userID)
	if err != nil || !owned {
		return nil, fmt.Errorf("%w: document does not belong to current user", ErrValidation)
	}
	return &trimmed, nil
}

func hasNonEmptyString(raw *string) bool {
	return raw != nil && strings.TrimSpace(*raw) != ""
}

func validateAccountInputs(email string, password string, fullName string, phone string) error {
	cleanEmail := strings.TrimSpace(email)
	parsed, err := mail.ParseAddress(cleanEmail)
	if err != nil || parsed.Address != cleanEmail || !strings.Contains(cleanEmail, ".") {
		return fmt.Errorf("%w: invalid email address", ErrValidation)
	}
	if len(password) < 8 || len(password) > 72 || strings.TrimSpace(fullName) == "" || strings.TrimSpace(phone) == "" {
		return fmt.Errorf("%w: password must be 8-72 bytes, full_name, and phone_number are required", ErrValidation)
	}
	return nil
}

func validateProviderRole(role string) error {
	upper := strings.ToUpper(strings.TrimSpace(role))
	if upper == "ADMIN" {
		return ErrAdminRegistrationForbidden
	}
	switch upper {
	case "DOCTOR", "NURSE", "PHYSIOTHERAPIST":
		return nil
	default:
		return ErrInvalidProviderRole
	}
}

func buildProviderPayloads(req *RegisterProviderRequest) (*providerInsertData, *profileInsertData, error) {
	dob, err := parseOptionalDate(req.DateOfBirth)
	if err != nil {
		return nil, nil, err
	}
	gender, err := normalizeOptionalGender(req.Gender)
	if err != nil {
		return nil, nil, err
	}
	prov := &providerInsertData{
		ID:             uuid.New(),
		STRNumber:      strings.TrimSpace(req.STRNumber),
		SIPNumber:      strings.TrimSpace(req.SIPNumber),
		Specialization: strings.TrimSpace(req.Specialization),
		HourlyRate:     req.HourlyRate,
		Bio:            req.Bio,
	}
	var prof *profileInsertData
	if dob != nil || gender != nil {
		prof = &profileInsertData{DateOfBirth: dob, Gender: gender}
	}
	return prov, prof, nil
}

func parseOptionalDate(raw *string) (*time.Time, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", strings.TrimSpace(*raw))
	if err != nil {
		return nil, fmt.Errorf("%w: date_of_birth must be YYYY-MM-DD", ErrValidation)
	}
	return &t, nil
}

func normalizeOptionalGender(raw *string) (*string, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	upper := strings.ToUpper(strings.TrimSpace(*raw))
	if upper != "MALE" && upper != "FEMALE" {
		return nil, fmt.Errorf("%w: gender must be MALE or FEMALE", ErrValidation)
	}
	return &upper, nil
}

func pickNonEmpty(primary *string, fallback *string) *string {
	if primary != nil && strings.TrimSpace(*primary) != "" {
		return primary
	}
	if fallback != nil && strings.TrimSpace(*fallback) != "" {
		return fallback
	}
	return nil
}

func hashPassword(password string) (string, error) {
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password error: %w", err)
	}
	return string(hashed), nil
}

func newUserEntity(email string, hash string, fullName string, phone string, role string, now time.Time) *User {
	return &User{
		ID:           uuid.New(),
		Email:        strings.ToLower(strings.TrimSpace(email)),
		PasswordHash: hash,
		FullName:     strings.TrimSpace(fullName),
		PhoneNumber:  strings.TrimSpace(phone),
		Role:         role,
		IsActive:     true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}
