package admin

import (
	"encoding/json"
	"net/http"

	"github.com/bridge-care/backend/internal/platform/response"
)

func (h *Handler) ListLedgerEntries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := clampCursorLimit(parsePositiveInt(q.Get("limit"), 20))
	items, nextCursor, hasMore, err := h.service.ListLedgerEntries(r.Context(), LedgerFilter{
		OrderID:   q.Get("order_id"),
		EntryType: q.Get("entry_type"),
		Cursor:    q.Get("cursor"),
		Limit:     limit,
	})
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.SuccessCursor(w, http.StatusOK, "Financial ledger entries retrieved", items, limit, nextCursor, hasMore)
}

func (h *Handler) ProcessRefund(w http.ResponseWriter, r *http.Request) {
	var req ProcessRefundRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	res, err := h.service.ProcessRefund(r.Context(), actorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Manual refund completed", res)
}

func (h *Handler) GetMetrics(w http.ResponseWriter, r *http.Request) {
	metrics, err := h.service.GetMetrics(r.Context())
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Operational metrics retrieved", metrics)
}

func (h *Handler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := clampCursorLimit(parsePositiveInt(q.Get("limit"), 20))
	records, nextCursor, hasMore, err := h.service.ListAuditLogs(r.Context(), AuditLogFilter{
		Action:     q.Get("action"),
		EntityType: q.Get("entity_type"),
		Cursor:     q.Get("cursor"),
		Limit:      limit,
	})
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.SuccessCursor(w, http.StatusOK, "Audit logs retrieved", records, limit, nextCursor, hasMore)
}
