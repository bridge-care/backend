package config

func loadConsultationServiceConfig(cfg *Config) error {
	loadTURNConfig(cfg)
	return loadOrderServiceConfig(cfg, "PAYMENT_CONSULTATION_TOKEN", &cfg.PaymentTokens.Consultation)
}
