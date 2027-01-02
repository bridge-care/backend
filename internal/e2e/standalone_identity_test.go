package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/identity/auth"
)

func (f standaloneFixture) verifyProvider(t *testing.T) {
	identityURL := f.urls["identity"]
	request := auth.RegisterProviderRequest{Email: "standalone-provider@example.net", Password: standalonePassword,
		FullName: "Standalone Nurse", PhoneNumber: "+6281100980002", Role: "NURSE", STRNumber: "STANDALONE-STR", SIPNumber: "STANDALONE-SIP", Specialization: "Home Care", HourlyRate: decimal.NewFromInt(150000)}
	created := decodeResponseData[auth.RegisterResponse](t, expectResponse(t, http.MethodPost, identityURL+"/api/v1/auth/register/provider", "", "", request, http.StatusCreated))
	if created.ProviderID == nil || created.UserID != f.login(t, request.Email).User.ID {
		t.Fatalf("wrong user or provider after registration: %+v", created)
	}
	path := identityURL + "/api/v1/admin/providers/" + created.ProviderID.String() + "/verify"
	response := expectResponse(t, http.MethodPatch, path, f.admin.AccessToken, "", auth.VerifyProviderRequest{Status: "VERIFIED"}, http.StatusOK)
	rate := decodeResponseData[map[string]json.RawMessage](t, response)["hourly_rate"]
	if string(rate) != request.HourlyRate.String() {
		t.Fatalf("hourly_rate = %s, want JSON number %s", rate, request.HourlyRate)
	}
	verified := decodeResponseData[auth.ProviderItem](t, response)
	if verified.ID != *created.ProviderID || verified.UserID != created.UserID || !verified.IsVerified || !f.login(t, request.Email).User.IsVerified {
		t.Fatalf("verification did not preserve actor identity: %+v", verified)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var exists bool
		err := f.dbs["booking"].QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM booking_providers WHERE id=$1 AND user_id=$2 AND is_verified)`, verified.ID, verified.UserID).Scan(&exists)
		return exists, err
	})
	f.waitForAudit(t, "PROVIDER_VERIFIED", verified.ID.String())
}

func (f standaloneFixture) waitForAudit(t *testing.T, action, id string) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var exists bool
		err := f.dbs["reporting"].QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_logs WHERE action=$1 AND entity_id=$2 AND event_id IS NOT NULL)`, action, id).Scan(&exists)
		return exists, err
	})
}
