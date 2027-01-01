package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
)

func clampCursorLimit(limit int) int {
	if limit <= 0 {
		return 20
	}
	if limit > 100 {
		return 100
	}
	return limit
}

func (s *Service) ListLedgerEntries(ctx context.Context, f LedgerFilter) ([]LedgerEntryItem, string, bool, error) {
	cursorTime, cursorID, err := DecodeCursor(f.Cursor)
	if err != nil {
		return nil, "", false, err
	}
	limit := clampCursorLimit(f.Limit)
	items, hasMore, err := s.repo.ListLedgerEntriesCursor(ctx, strings.TrimSpace(f.OrderID), strings.ToUpper(strings.TrimSpace(f.EntryType)), cursorTime, cursorID, limit)
	if err != nil {
		return nil, "", false, err
	}
	nextCursor := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = EncodeCursor(last.CreatedAt, last.ID)
	}
	return items, nextCursor, hasMore, nil
}

func (s *Service) ProcessRefund(ctx context.Context, actor Actor, req *ProcessRefundRequest) (*ProcessRefundResponse, error) {
	orderID := strings.TrimSpace(req.OrderID)
	reason := strings.TrimSpace(req.Reason)
	if orderID == "" || reason == "" {
		return nil, fmt.Errorf("%w: order_id and reason are required", ErrValidation)
	}
	if s.refunder == nil {
		return nil, ErrRefundNotEligible
	}
	receipt, err := s.refunder.Refund(ctx, orderID, reason)
	if errors.Is(err, payment.ErrPaymentNotFound) {
		return nil, ErrRefundNotFound
	}
	if errors.Is(err, payment.ErrRefundNotEligible) {
		return nil, ErrRefundNotEligible
	}
	if err != nil {
		return nil, err
	}
	res := ProcessRefundResponse(*receipt)
	s.record(actor, "REFUND_COMPLETED", audit.FormatRefundCompleted(actor.Name, res.OrderID, res.RefundedAmount), "PAYMENT", res.OrderID, map[string]any{"refunded_amount": res.RefundedAmount, "reason": reason})
	return &res, nil
}

func (s *Service) GetMetrics(ctx context.Context) (*OperationalMetrics, error) {
	return s.repo.GetOperationalMetrics(ctx)
}

func (s *Service) ListAuditLogs(ctx context.Context, f AuditLogFilter) ([]audit.Record, string, bool, error) {
	cursorTime, cursorID, err := DecodeCursor(f.Cursor)
	if err != nil {
		return nil, "", false, err
	}
	limit := clampCursorLimit(f.Limit)
	if s.audit == nil {
		return []audit.Record{}, "", false, nil
	}
	records, hasMore, err := s.audit.ListCursor(ctx, audit.CursorFilter{
		Action:     strings.TrimSpace(f.Action),
		EntityType: strings.TrimSpace(f.EntityType),
		CursorTime: cursorTime,
		CursorID:   cursorID,
		Limit:      limit,
	})
	if err != nil {
		return nil, "", false, err
	}
	nextCursor := ""
	if hasMore && len(records) > 0 {
		last := records[len(records)-1]
		nextCursor = EncodeCursor(last.CreatedAt, last.ID)
	}
	return records, nextCursor, hasMore, nil
}
