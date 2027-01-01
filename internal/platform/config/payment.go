package config

import (
	"errors"
	"net"
	"os"
	"strconv"
)

type PaymentTokens struct {
	Booking      string
	Consultation string
	Ambulance    string
}

func readPaymentTokens() PaymentTokens {
	return PaymentTokens{
		Booking:      os.Getenv("PAYMENT_BOOKING_TOKEN"),
		Consultation: os.Getenv("PAYMENT_CONSULTATION_TOKEN"),
		Ambulance:    os.Getenv("PAYMENT_AMBULANCE_TOKEN"),
	}
}

func (tokens PaymentTokens) validate(allowEmpty bool) error {
	seen := map[string]bool{}
	for _, token := range []string{tokens.Booking, tokens.Consultation, tokens.Ambulance} {
		if allowEmpty && token == "" {
			continue
		}
		if token == "" || len(token) > 256 || seen[token] {
			return errors.New("payment caller tokens must be non-empty, distinct and at most 256 bytes")
		}
		for _, char := range token {
			if char < '!' || char > '~' {
				return errors.New("payment caller tokens must contain visible ASCII only")
			}
		}
		seen[token] = true
	}
	return nil
}

func loadPaymentServiceConfig(cfg *Config) error {
	cfg.MidtransServerKey = os.Getenv("MIDTRANS_SERVER_KEY")
	cfg.MidtransIsProduction = os.Getenv("MIDTRANS_IS_PRODUCTION") == "true"
	cfg.PaymentTokens = readPaymentTokens()
	port := envOrDefault("PAYMENT_GRPC_PORT", "28492")
	if !validPaymentPort(port) {
		return errors.New("PAYMENT_GRPC_PORT must be an integer between 1 and 65535")
	}
	cfg.PaymentGRPCAddr = net.JoinHostPort(envOrDefault("PAYMENT_GRPC_HOST", "127.0.0.1"), port)
	return cfg.PaymentTokens.validate(cfg.IsDevOrTest())
}

func validPaymentPort(port string) bool {
	number, err := strconv.Atoi(port)
	return err == nil && number >= 1 && number <= 65535
}
