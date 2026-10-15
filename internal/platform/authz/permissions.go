package authz

const (
	PermissionBookingCreate       = "booking:create"
	PermissionBookingReadOwn      = "booking:read:own"
	PermissionBookingReadAll      = "booking:read:all"
	PermissionBookingMutateStatus = "booking:mutate_status"
	PermissionBookingCancel       = "booking:cancel"

	PermissionConsultationStart     = "consultation:start"
	PermissionConsultationPrescribe = "consultation:prescribe"
	PermissionConsultationReadOwn   = "consultation:read:own"

	PermissionAmbulanceRequest   = "ambulance:request"
	PermissionAmbulanceDispatch  = "ambulance:dispatch"
	PermissionAmbulanceTelemetry = "ambulance:telemetry"

	PermissionProviderApprove = "provider:approve"
	PermissionLedgerInspect   = "ledger:inspect"
	PermissionAuditView       = "audit:view"
	PermissionDocumentUpload  = "document:upload"
)

var RolePermissions = map[string][]string{
	"ADMIN": {
		PermissionBookingCreate,
		PermissionBookingReadOwn,
		PermissionBookingReadAll,
		PermissionBookingMutateStatus,
		PermissionBookingCancel,
		PermissionConsultationStart,
		PermissionConsultationPrescribe,
		PermissionConsultationReadOwn,
		PermissionAmbulanceRequest,
		PermissionAmbulanceDispatch,
		PermissionAmbulanceTelemetry,
		PermissionProviderApprove,
		PermissionLedgerInspect,
		PermissionAuditView,
		PermissionDocumentUpload,
	},
	"PATIENT": {
		PermissionBookingCreate,
		PermissionBookingReadOwn,
		PermissionBookingCancel,
		PermissionConsultationStart,
		PermissionConsultationReadOwn,
		PermissionAmbulanceRequest,
		PermissionDocumentUpload,
	},
	"NURSE": {
		PermissionBookingReadOwn,
		PermissionBookingMutateStatus,
		PermissionDocumentUpload,
	},
	"PHYSIOTHERAPIST": {
		PermissionBookingReadOwn,
		PermissionBookingMutateStatus,
		PermissionDocumentUpload,
	},
	"DOCTOR": {
		PermissionConsultationStart,
		PermissionConsultationPrescribe,
		PermissionConsultationReadOwn,
		PermissionDocumentUpload,
	},
	"DISPATCHER": {
		PermissionAmbulanceDispatch,
		PermissionAmbulanceTelemetry,
		PermissionBookingReadAll,
	},
}

func HasPermission(role, permission string) bool {
	perms, ok := RolePermissions[role]
	if !ok {
		return false
	}
	for _, p := range perms {
		if p == permission {
			return true
		}
	}
	return false
}

func RoleHasAnyPermission(role string, permissions ...string) bool {
	for _, p := range permissions {
		if HasPermission(role, p) {
			return true
		}
	}
	return false
}
