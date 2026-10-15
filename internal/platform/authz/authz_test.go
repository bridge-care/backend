package authz

import (
	"testing"

	"github.com/google/uuid"
)

func TestRBACPermissions(t *testing.T) {
	if !HasPermission("PATIENT", PermissionBookingCreate) {
		t.Fatal("expected PATIENT to have PermissionBookingCreate")
	}

	if HasPermission("PATIENT", PermissionProviderApprove) {
		t.Fatal("did not expect PATIENT to have PermissionProviderApprove")
	}

	if !HasPermission("ADMIN", PermissionLedgerInspect) {
		t.Fatal("expected ADMIN to have PermissionLedgerInspect")
	}

	if !HasPermission("DOCTOR", PermissionConsultationPrescribe) {
		t.Fatal("expected DOCTOR to have PermissionConsultationPrescribe")
	}

	if HasPermission("NURSE", PermissionConsultationPrescribe) {
		t.Fatal("did not expect NURSE to have PermissionConsultationPrescribe")
	}
}

func TestABACEvaluation(t *testing.T) {
	eval := NewEvaluator()
	patientID := uuid.New()
	otherPatientID := uuid.New()
	providerID := uuid.New()
	otherProviderID := uuid.New()

	bookingRes := Resource{
		Type:               "booking",
		OwnerID:            patientID,
		AssignedProviderID: &providerID,
		Status:             "CONFIRMED",
	}

	patientSub := Subject{
		UserID: patientID,
		Role:   "PATIENT",
	}

	if err := eval.Authorize(patientSub, bookingRes, ActionRead); err != nil {
		t.Fatalf("expected patient to read own booking, got error: %v", err)
	}

	otherPatientSub := Subject{
		UserID: otherPatientID,
		Role:   "PATIENT",
	}
	if err := eval.Authorize(otherPatientSub, bookingRes, ActionRead); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for IDOR attempt, got: %v", err)
	}

	unverifiedNurseSub := Subject{
		UserID:     providerID,
		Role:       "NURSE",
		IsVerified: false,
	}
	if err := eval.Authorize(unverifiedNurseSub, bookingRes, ActionMutateStatus); err != ErrUnverifiedProvider {
		t.Fatalf("expected ErrUnverifiedProvider, got: %v", err)
	}

	otherNurseSub := Subject{
		UserID:     otherProviderID,
		Role:       "NURSE",
		IsVerified: true,
	}
	if err := eval.Authorize(otherNurseSub, bookingRes, ActionMutateStatus); err != ErrUnassignedProvider {
		t.Fatalf("expected ErrUnassignedProvider, got: %v", err)
	}

	assignedNurseSub := Subject{
		UserID:     providerID,
		Role:       "NURSE",
		IsVerified: true,
	}
	if err := eval.Authorize(assignedNurseSub, bookingRes, ActionMutateStatus); err != nil {
		t.Fatalf("expected assigned verified nurse to mutate status, got: %v", err)
	}

	adminSub := Subject{
		UserID: uuid.New(),
		Role:   "ADMIN",
	}
	if err := eval.Authorize(adminSub, bookingRes, ActionMutateStatus); err != nil {
		t.Fatalf("expected admin to bypass all checks, got: %v", err)
	}
}
