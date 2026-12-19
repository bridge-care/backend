package response

import (
	"encoding/json"
	"net/http"
	"time"
)

type Meta struct {
	Timestamp string `json:"timestamp"`
	RequestID string `json:"request_id"`
}

type PaginationMeta struct {
	Page         int    `json:"page"`
	Limit        int    `json:"limit"`
	TotalRecords int64  `json:"total_records"`
	TotalPages   int    `json:"total_pages"`
	Timestamp    string `json:"timestamp"`
	RequestID    string `json:"request_id"`
}

type CursorMeta struct {
	Limit      int    `json:"limit"`
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
	Timestamp  string `json:"timestamp"`
	RequestID  string `json:"request_id"`
}

type SuccessEnvelope struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    any    `json:"data"`
	Meta    any    `json:"meta"`
}

type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

type ErrorEnvelope struct {
	Success bool        `json:"success"`
	Error   ErrorDetail `json:"error"`
	Meta    Meta        `json:"meta"`
}

func buildMeta(w http.ResponseWriter) Meta {
	return Meta{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		RequestID: w.Header().Get("X-Request-ID"),
	}
}

func JSON(w http.ResponseWriter, statusCode int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(payload)
}

func Success(w http.ResponseWriter, statusCode int, message string, data any) {
	JSON(w, statusCode, SuccessEnvelope{
		Success: true,
		Message: message,
		Data:    data,
		Meta:    buildMeta(w),
	})
}

func SuccessWithMeta(w http.ResponseWriter, statusCode int, message string, data any, meta any) {
	if meta == nil {
		meta = buildMeta(w)
	}
	JSON(w, statusCode, SuccessEnvelope{
		Success: true,
		Message: message,
		Data:    data,
		Meta:    meta,
	})
}

func SuccessPaginated(w http.ResponseWriter, statusCode int, message string, data any, page, limit int, totalRecords int64) {
	if limit <= 0 {
		limit = 20
	}
	totalPages := int((totalRecords + int64(limit) - 1) / int64(limit))
	if totalPages == 0 && totalRecords == 0 {
		totalPages = 0
	}
	base := buildMeta(w)
	JSON(w, statusCode, SuccessEnvelope{
		Success: true,
		Message: message,
		Data:    data,
		Meta: PaginationMeta{
			Page:         page,
			Limit:        limit,
			TotalRecords: totalRecords,
			TotalPages:   totalPages,
			Timestamp:    base.Timestamp,
			RequestID:    base.RequestID,
		},
	})
}

func SuccessCursor(w http.ResponseWriter, statusCode int, message string, data any, limit int, nextCursor string, hasMore bool) {
	if limit <= 0 {
		limit = 20
	}
	base := buildMeta(w)
	JSON(w, statusCode, SuccessEnvelope{
		Success: true,
		Message: message,
		Data:    data,
		Meta: CursorMeta{
			Limit:      limit,
			NextCursor: nextCursor,
			HasMore:    hasMore,
			Timestamp:  base.Timestamp,
			RequestID:  base.RequestID,
		},
	})
}

func Error(w http.ResponseWriter, statusCode int, errorCode string, message string, details any) {
	JSON(w, statusCode, ErrorEnvelope{
		Success: false,
		Error: ErrorDetail{
			Code:    errorCode,
			Message: message,
			Details: details,
		},
		Meta: buildMeta(w),
	})
}
