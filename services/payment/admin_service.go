package payment

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/response"
)

func (s *Service) ListLedgerEntries(ctx context.Context, f LedgerFilter) ([]LedgerEntryItem, string, bool, error) {
	cursorTime, cursorID, err := response.DecodeCursor(f.Cursor)
	if err != nil {
		return nil, "", false, err
	}
	limit := response.ClampCursorLimit(f.Limit)
	items, hasMore, err := s.repo.ListLedgerEntriesCursor(ctx, strings.TrimSpace(f.OrderID), strings.ToUpper(strings.TrimSpace(f.EntryType)), cursorTime, cursorID, limit)
	if err != nil {
		return nil, "", false, err
	}
	nextCursor := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = response.EncodeCursor(last.CreatedAt, last.ID)
	}
	return items, nextCursor, hasMore, nil
}

func (s *Service) ProcessRefund(ctx context.Context, actor audit.Actor, req *ProcessRefundRequest) (*RefundReceipt, error) {
	orderID := strings.TrimSpace(req.OrderID)
	reason := strings.TrimSpace(req.Reason)
	if orderID == "" || reason == "" {
		return nil, fmt.Errorf("%w: order_id and reason are required", errAdminValidation)
	}
	receipt, err := s.refund(ctx, orderID, reason, actor)
	if errors.Is(err, ErrPaymentNotFound) {
		return nil, ErrRefundNotFound
	}
	if err != nil {
		return nil, err
	}
	return receipt, nil
}
