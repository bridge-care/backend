package notification

import (
	"context"
	"errors"
	"net"
	"net/textproto"
	"strconv"
	"strings"

	"firebase.google.com/go/v4/messaging"
	"github.com/jackc/pgx/v5"
)

var errContactNotReady = errors.New("notification contact not ready")

func deliveryFailureReason(channel string, err error) string {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var causes []string
		seen := map[string]bool{}
		for _, item := range joined.Unwrap() {
			cause := deliveryFailureReason(channel, item)
			if !seen[cause] {
				seen[cause] = true
				causes = append(causes, cause)
			}
		}
		return strings.Join(causes, ", ")
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "delivery_timeout"
	case errors.Is(err, context.Canceled):
		return "delivery_cancelled"
	case errors.Is(err, errContactNotReady):
		return "contact_not_ready"
	case errors.Is(err, pgx.ErrNoRows):
		return "order_copy_not_ready"
	}
	var smtp *textproto.Error
	if errors.As(err, &smtp) {
		return "smtp_status_" + strconv.Itoa(smtp.Code)
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return "transport_connection_failed"
	}
	if channel == "FCM" {
		switch {
		case messaging.IsUnregistered(err):
			return "fcm_unregistered"
		case messaging.IsQuotaExceeded(err):
			return "fcm_quota_exceeded"
		case messaging.IsUnavailable(err):
			return "fcm_unavailable"
		case messaging.IsInvalidArgument(err):
			return "fcm_invalid_argument"
		default:
			return "fcm_delivery_failed"
		}
	}
	return "email_delivery_failed"
}
