package config

import (
	"fmt"
	"os"
	"strings"
)

func loadAmbulanceServiceConfig(cfg *Config) error {
	return loadOrderServiceConfig(cfg, "PAYMENT_AMBULANCE_TOKEN", &cfg.PaymentTokens.Ambulance)
}

func loadOrderServiceConfig(cfg *Config, tokenEnv string, callerToken *string) error {
	if err := loadReportingConfig(cfg); err != nil {
		return err
	}
	cfg.PaymentGRPCAddr = strings.TrimSpace(os.Getenv("PAYMENT_GRPC_ADDR"))
	if err := validatePaymentAddress(cfg.PaymentGRPCAddr); err != nil {
		return err
	}
	*callerToken = os.Getenv(tokenEnv)
	if err := validatePaymentCallerToken(*callerToken, cfg.IsDevOrTest()); err != nil {
		return fmt.Errorf("%s: %w", tokenEnv, err)
	}
	loadAllowedOrigins(cfg)
	return cfg.validateAllowedOrigins()
}
