package main

import (
	"context"
	"log"
	"os"
	"strings"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
)

func main() {
	cfg := config.Load()
	if strings.EqualFold(strings.TrimSpace(cfg.AppEnv), "production") {
		log.Fatalf("refusing to run database seeder in production environment")
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid seeder configuration: %v", err)
	}
	defaultPwd := strings.TrimSpace(os.Getenv("USER_DEFAULT_PASSWORD"))
	if len(defaultPwd) < 8 || len(defaultPwd) > 72 {
		log.Fatalf("USER_DEFAULT_PASSWORD must be configured with length 8-72 bytes before running seeder")
	}
	ctx := context.Background()

	pool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("failed to connect to database for seeding: %v", err)
	}
	defer pool.Close()

	if err := database.RunMigrations(ctx, pool, os.DirFS("migrations")); err != nil {
		log.Fatalf("failed to run migrations before seeding: %v", err)
	}

	log.Printf("running database seeder...")
	if err := database.SeedAll(ctx, pool); err != nil {
		log.Fatalf("failed to seed database: %v", err)
	}

	log.Printf("database seeding completed successfully")
}
