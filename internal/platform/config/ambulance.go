package config

import (
	"fmt"
	"os"
	"strings"
)

func loadAmbulanceServiceConfig(cfg *Config) error {
	if err := loadReportingConfig(cfg); err != nil {
		return err
	}
	cfg.PaymentGRPCAddr = strings.TrimSpace(os.Getenv("PAYMENT_GRPC_ADDR"))
	if err := validatePaymentAddress(cfg.PaymentGRPCAddr); err != nil {
		return err
	}
	cfg.PaymentTokens.Ambulance = os.Getenv("PAYMENT_AMBULANCE_TOKEN")
	if err := validatePaymentCallerToken(cfg.PaymentTokens.Ambulance, cfg.IsDevOrTest()); err != nil {
		return fmt.Errorf("PAYMENT_AMBULANCE_TOKEN: %w", err)
	}
	loadAllowedOrigins(cfg)
	return cfg.validateAllowedOrigins()
}
