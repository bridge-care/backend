package payment

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type LedgerEntryItem struct {
	ID           uuid.UUID       `json:"id"`
	PaymentID    *uuid.UUID      `json:"payment_id,omitempty"`
	OrderID      string          `json:"order_id"`
	EntryType    string          `json:"entry_type"`
	Amount       decimal.Decimal `json:"amount"`
	BalanceAfter decimal.Decimal `json:"balance_after"`
	ReasonCode   string          `json:"reason_code"`
	Description  *string         `json:"description,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}
type LedgerFilter struct {
	OrderID   string
	EntryType string
	Cursor    string
	Limit     int
}
type ProcessRefundRequest struct {
	OrderID string `json:"order_id"`
	Reason  string `json:"reason"`
}

var ErrRefundNotFound = errors.New("payment order not found")

var errAdminValidation = errors.New("validation failed")
