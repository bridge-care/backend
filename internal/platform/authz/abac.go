package authz

import (
	"errors"

	"github.com/google/uuid"
)

var (
	ErrAccessDenied          = errors.New("access denied: unauthorized resource access")
	ErrUnverifiedProvider    = errors.New("access denied: healthcare provider is not yet verified")
	ErrUnassignedProvider    = errors.New("access denied: provider is not assigned to this resource")
	ErrInvalidStatusMutation = errors.New("access denied: resource status cannot be mutated in its current state")
)

type Action string

const (
	ActionRead         Action = "READ"
	ActionMutateStatus Action = "MUTATE_STATUS"
	ActionCancel       Action = "CANCEL"
	ActionDispatch     Action = "DISPATCH"
)

type Subject struct {
	UserID     uuid.UUID
	ProviderID *uuid.UUID
	Role       string
	IsVerified bool
}

type Resource struct {
	Type               string
	OwnerID            uuid.UUID
	AssignedProviderID *uuid.UUID
	Status             string
}

type Evaluator struct{}

func NewEvaluator() *Evaluator {
	return &Evaluator{}
}

func (e *Evaluator) Authorize(sub Subject, res Resource, act Action) error {
	if sub.Role == "ADMIN" {
		return nil
	}

	switch act {
	case ActionRead:
		return e.authorizeRead(sub, res)
	case ActionMutateStatus:
		return e.authorizeMutateStatus(sub, res)
	case ActionCancel:
		return e.authorizeCancel(sub, res)
	case ActionDispatch:
		return e.authorizeDispatch(sub)
	default:
		return ErrAccessDenied
	}
}

func (e *Evaluator) authorizeRead(sub Subject, res Resource) error {
	if sub.Role == "PATIENT" {
		if res.OwnerID == sub.UserID {
			return nil
		}
		return ErrAccessDenied
	}

	if isMedicalRole(sub.Role) {
		if matchesAssignedProvider(sub, res) {
			return nil
		}
		return ErrAccessDenied
	}

	if sub.Role == "DISPATCHER" {
		if res.Type == "ambulance" {
			return nil
		}
		return ErrAccessDenied
	}

	return ErrAccessDenied
}

func (e *Evaluator) authorizeMutateStatus(sub Subject, res Resource) error {
	if !isMedicalRole(sub.Role) {
		return ErrAccessDenied
	}

	if !sub.IsVerified {
		return ErrUnverifiedProvider
	}

	if !matchesAssignedProvider(sub, res) {
		return ErrUnassignedProvider
	}

	if isTerminalStatus(res.Status) {
		return ErrInvalidStatusMutation
	}

	return nil
}

func (e *Evaluator) authorizeCancel(sub Subject, res Resource) error {
	if sub.Role == "PATIENT" {
		if res.OwnerID != sub.UserID {
			return ErrAccessDenied
		}
		if res.Status == "IN_SERVICE" || isTerminalStatus(res.Status) {
			return ErrInvalidStatusMutation
		}
		return nil
	}
	return ErrAccessDenied
}

func (e *Evaluator) authorizeDispatch(sub Subject) error {
	if sub.Role == "DISPATCHER" {
		return nil
	}
	return ErrAccessDenied
}

func isTerminalStatus(status string) bool {
	return status == "COMPLETED" || status == "CANCELLED" || status == "EXPIRED" || status == "REQUIRES_REFUND" || status == "REFUNDED"
}

func isMedicalRole(role string) bool {
	return role == "NURSE" || role == "PHYSIOTHERAPIST" || role == "DOCTOR"
}

func matchesAssignedProvider(sub Subject, res Resource) bool {
	return sub.ProviderID != nil && res.AssignedProviderID != nil && *res.AssignedProviderID == *sub.ProviderID
}
