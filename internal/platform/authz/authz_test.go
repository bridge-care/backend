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
	if !HasPermission("AMBULANCE_DRIVER", PermissionAmbulanceTelemetry) || !HasPermission("AMBULANCE_DRIVER", PermissionAmbulanceMutateStatus) || !HasPermission("AMBULANCE_DRIVER", PermissionAmbulanceReadOwn) {
		t.Fatal("expected AMBULANCE_DRIVER to have ambulance permissions")
	}
	if HasPermission("AMBULANCE_DRIVER", PermissionAmbulanceDispatch) {
		t.Fatal("did not expect AMBULANCE_DRIVER to have PermissionAmbulanceDispatch")
	}
}

func TestABACPatientRead(t *testing.T) {
	eval := NewEvaluator()
	patientID := uuid.New()
	otherPatientID := uuid.New()
	providerID := uuid.New()

	bookingRes := Resource{
		Type:               "booking",
		OwnerID:            patientID,
		AssignedProviderID: &providerID,
		Status:             "CONFIRMED",
	}

	if err := eval.Authorize(Subject{UserID: patientID, Role: "PATIENT"}, bookingRes, ActionRead); err != nil {
		t.Fatalf("expected patient to read own booking, got error: %v", err)
	}
	if err := eval.Authorize(Subject{UserID: otherPatientID, Role: "PATIENT"}, bookingRes, ActionRead); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for IDOR attempt, got: %v", err)
	}
}

func TestABACProviderIDMatching(t *testing.T) {
	eval := NewEvaluator()
	patientID := uuid.New()
	providerUserID := uuid.New()
	providerID := uuid.New()
	otherProviderID := uuid.New()

	bookingRes := Resource{
		Type:               "booking",
		OwnerID:            patientID,
		AssignedProviderID: &providerID,
		Status:             "CONFIRMED",
	}

	unverifiedSub := Subject{UserID: providerUserID, ProviderID: &providerID, Role: "NURSE", IsVerified: false}
	if err := eval.Authorize(unverifiedSub, bookingRes, ActionMutateStatus); err != ErrUnverifiedProvider {
		t.Fatalf("expected ErrUnverifiedProvider, got: %v", err)
	}

	otherSub := Subject{UserID: providerUserID, ProviderID: &otherProviderID, Role: "NURSE", IsVerified: true}
	if err := eval.Authorize(otherSub, bookingRes, ActionMutateStatus); err != ErrUnassignedProvider {
		t.Fatalf("expected ErrUnassignedProvider, got: %v", err)
	}

	userIDOnlySub := Subject{UserID: providerID, ProviderID: nil, Role: "NURSE", IsVerified: true}
	if err := eval.Authorize(userIDOnlySub, bookingRes, ActionRead); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied when ProviderID is missing even if UserID matches, got: %v", err)
	}

	assignedSub := Subject{UserID: providerUserID, ProviderID: &providerID, Role: "NURSE", IsVerified: true}
	if err := eval.Authorize(assignedSub, bookingRes, ActionRead); err != nil {
		t.Fatalf("expected assigned provider to read booking, got: %v", err)
	}
	if err := eval.Authorize(assignedSub, bookingRes, ActionMutateStatus); err != nil {
		t.Fatalf("expected assigned verified nurse to mutate status, got: %v", err)
	}

	adminSub := Subject{UserID: uuid.New(), Role: "ADMIN"}
	if err := eval.Authorize(adminSub, bookingRes, ActionMutateStatus); err != nil {
		t.Fatalf("expected admin to bypass all checks, got: %v", err)
	}
}

func TestABACCancelDispatchAndRolePermissions(t *testing.T) {
	eval := NewEvaluator()
	patientID := uuid.New()
	res := Resource{Type: "booking", OwnerID: patientID, Status: "PENDING_PAYMENT"}

	if err := eval.Authorize(Subject{UserID: patientID, Role: "PATIENT"}, res, ActionCancel); err != nil {
		t.Fatalf("expected patient cancel own pending booking, got %v", err)
	}
	if err := eval.Authorize(Subject{UserID: uuid.New(), Role: "PATIENT"}, res, ActionCancel); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for other patient cancel, got %v", err)
	}
	res.Status = "IN_SERVICE"
	if err := eval.Authorize(Subject{UserID: patientID, Role: "PATIENT"}, res, ActionCancel); err != ErrInvalidStatusMutation {
		t.Fatalf("expected ErrInvalidStatusMutation when canceling IN_SERVICE, got %v", err)
	}
	if err := eval.Authorize(Subject{UserID: uuid.New(), Role: "DISPATCHER"}, res, ActionDispatch); err != nil {
		t.Fatalf("expected dispatcher to authorize dispatch, got %v", err)
	}
	if err := eval.Authorize(Subject{UserID: uuid.New(), Role: "DISPATCHER"}, res, ActionRead); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for dispatcher reading booking, got %v", err)
	}
	ambRes := Resource{Type: "ambulance", OwnerID: patientID, Status: "FLEET_ASSIGNED"}
	if err := eval.Authorize(Subject{UserID: uuid.New(), Role: "DISPATCHER"}, ambRes, ActionRead); err != nil {
		t.Fatalf("expected dispatcher to authorize ambulance read, got %v", err)
	}
	if !RoleHasAnyPermission("ADMIN", PermissionBookingCancel, PermissionProviderApprove) {
		t.Fatalf("expected RoleHasAnyPermission true for admin")
	}
	if RoleHasAnyPermission("PATIENT", PermissionProviderApprove, PermissionLedgerInspect) {
		t.Fatalf("expected RoleHasAnyPermission false for patient")
	}
	if err := eval.Authorize(Subject{UserID: patientID, Role: "PATIENT"}, res, ActionDispatch); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for patient dispatch, got %v", err)
	}
	if err := eval.Authorize(Subject{UserID: patientID, Role: "PATIENT"}, res, Action("UNKNOWN")); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for unknown action, got %v", err)
	}
	if HasPermission("UNKNOWN_ROLE", PermissionBookingCreate) {
		t.Fatalf("expected false for unknown role")
	}
	if err := eval.Authorize(Subject{UserID: uuid.New(), Role: "GUEST"}, res, ActionRead); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for guest read, got %v", err)
	}
	if err := eval.Authorize(Subject{UserID: patientID, Role: "PATIENT"}, res, ActionMutateStatus); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for patient mutate status, got %v", err)
	}
	provID := uuid.New()
	completedRes := Resource{Type: "booking", OwnerID: patientID, AssignedProviderID: &provID, Status: "COMPLETED"}
	if err := eval.Authorize(Subject{UserID: uuid.New(), ProviderID: &provID, Role: "DOCTOR", IsVerified: true}, completedRes, ActionMutateStatus); err != ErrInvalidStatusMutation {
		t.Fatalf("expected ErrInvalidStatusMutation for completed booking, got %v", err)
	}
	if err := eval.Authorize(Subject{UserID: uuid.New(), Role: "NURSE", IsVerified: true}, completedRes, ActionCancel); err != ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for non-patient cancel, got %v", err)
	}
}
